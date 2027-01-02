package nestbox

import (
	"maps"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
)

// The last step of the start check of an update: a service that was online when the
// switch began comes online on the new version, and the warden says to the keeper how
// it did. An install has no such step: a service that does not come online is no failure
// there.
//
//   - In an update that the user asked for and that converts nothing, one service is
//     restarted onto the new version while the others run on (stage `services`), and
//     once it is online the keepers change. Then every service starts together, and the
//     first one online is enough.
//   - In one by itself that converts nothing, the same first service is an idle one. It is
//     started once more where it does not come online, and nothing but being online passes
//     it, since nobody waits. The others come over after it, each once it is idle.
//   - In any other, one service starts first after the keepers have changed, and the
//     others follow once it is online.
//
// The service of the folder that asked is started last, once the switch has ended.

// Why the first service is not online, when its verdict names no reason.
const (
	reasonNotOnline = "not_online_after_start"
	reasonDidNotRun = "did_not_run"
)

// firstService is what is judged for the new version: one service, or several of which
// one is enough.
type firstService struct {
	of    []*judged
	timer *core.Timer
}

type judged struct {
	folder string
	pid    int       // its process on the version before, which is being replaced; 0 for none
	by     time.Time // when it has to be online
	ran    bool      // it was seen running, and by counts from then
	came   bool      // it was seen online, and its sessions' hooks have until by (judgeForGood)
	again  bool      // it was started once more on the new version (startOnceMore)
	atOnce bool      // that start was ordered anew, without waiting for its folder to be idle
	// claude says that it tries a new Claude Code too, failed why it did not come online
	// with that and was started once more with the one before, claudeOK how that one did.
	claude   bool
	failed   string
	claudeOK *bool
}

// inStart is the update whose new version is being started, nil when there is
// none.
func (m *Part) inStart() *switchlog.Journal {
	j := m.c.Facts().Switching()
	if j == nil || j.Stage != switchlog.StageStart || j.Caller == switchlog.CallerInstall {
		return nil
	}
	return j
}

// bringsFirst is the update in whose stage `services` this warden, of the new version,
// judges the first service; nil when there is none.
func (m *Part) bringsFirst() *switchlog.Journal {
	j := m.c.Facts().Switching()
	switch {
	case j == nil || j.Stage != switchlog.StageServices || j.To != m.c.Version():
		return nil
	case j.Caller == switchlog.CallerUpdate:
		return j
	case j.Canary == nil && m.toldFirst != j.ID:
		return j
	}
	return nil
}

// askedFrom is the folder that asked for the switch j, "" for none.
func askedFrom(j *switchlog.Journal) string {
	if j.AskedBy == nil || j.Caller == switchlog.CallerAutomatic {
		return ""
	}
	return j.AskedBy.Folder
}

// candidate is a folder whose service was online when the switch began. down: it is no
// longer, still on the version before; untried: it has start options yet to be tried.
type candidate struct {
	name                 string
	entry, session, held bool
	down, untried        bool
}

// pickFirst chooses the service to start first: an ordinary folder before the
// entry and, of those, one with an open session first; never the folder that
// asked for the update, unless it is the only one; and one that is held, which
// cannot start, only when every one is. One with options yet to be tried, or that went
// down meanwhile, comes after the others. "" when there is none.
func pickFirst(from []candidate, asked string) string {
	if len(from) > 1 {
		from = slices.DeleteFunc(slices.Clone(from), func(c candidate) bool { return c.name == asked })
	}
	rank := func(c candidate) int {
		n := 0
		if c.down {
			n += 16
		}
		if c.held {
			n += 8
		}
		if c.untried {
			n += 4
		}
		if c.entry {
			n += 2
		} else if !c.session {
			n++
		}
		return n
	}
	best := -1
	for i, c := range from {
		if best < 0 || rank(c) < rank(from[best]) {
			best = i
		}
	}
	if best < 0 {
		return ""
	}
	return from[best].name
}

// wereOnline are the services that can be judged for the new version: those online when
// the switch began (noteOnline) whose server the keeper holds. The switch does nothing to another
// one, so that says nothing of the new version.
func (m *Part) wereOnline() (out []candidate) {
	f := m.c.Facts()
	for _, folder := range slices.Sorted(maps.Keys(m.online)) {
		if en, _ := f.Enabled(folder); en && f.PathPresent(folder) && m.c.Servers().OfKeeper(folder) {
			out = append(out, candidate{name: folder, entry: folder == core.EntryFolder,
				session: len(f.ServiceSessions(folder)) > 0, held: m.heldFirst(folder),
				down: m.wentDown(folder), untried: m.untried(folder)})
		}
	}
	return out
}

// chooseFirst has a service judged on the new version, or says at once that there is
// none to wait for. In the stage `start` it runs once every module has started and
// before the keeper is told which services to run.
func (m *Part) chooseFirst() {
	if m.first != nil {
		return
	}
	m.noteOnline()
	if j := m.bringsFirst(); j != nil {
		m.chooseBrought(j)
		return
	}
	j := m.inStart()
	if j == nil {
		return
	}
	from, asked := m.wereOnline(), askedFrom(j)
	folder := pickFirst(from, asked)
	if folder == "" {
		m.firstDone("", true, "", nil)
		return
	}
	by := m.c.Now().Add(m.scaled(api.OnlineWait))
	if j.Kind == switchlog.KindRolling && j.Canary != nil && j.Canary.OK && len(from) > 1 {
		m.c.Log().Info("nestbox.first", "every service starts on the new version, on which one has been online", "were_online", len(from))
		m.first = &firstService{}
		for _, c := range from {
			if c.name != asked {
				m.first.of = append(m.first.of, &judged{folder: c.name, by: by})
			}
		}
		m.startAllBut(asked)
		m.lookAtFirst()
		return
	}
	s := &judged{folder: folder, by: by}
	if m.triedBefore() != "" { // a warden before this one had it started
		s = m.takeUp()
		folder = s.folder
	} else {
		s.claude = m.claude.Lend(folder)
	}
	m.c.Log().Info("nestbox.first", "one service starts first on the new version", "folder", folder, "were_online", len(from), "claude", s.claude)
	m.first = &firstService{of: []*judged{s}}
	m.c.Services().StartFirst(ipc.Folder(folder))
	m.lookAtFirst()
}

// chooseBrought restarts one service onto the new version while the others run on, and onto
// a new Claude Code with it where one comes along. One that is held is left alone, since it
// would not start again; in an update by itself it is one that no turn runs in, and while
// the host reaches nothing there is none yet.
func (m *Part) chooseBrought(j *switchlog.Journal) {
	if j.Canary != nil {
		if j.Canary.OK {
			m.goOnWith(j)
		}
		return // else the keeper goes back
	}
	patient := m.hasTime()
	if m.toldFirst == j.ID || m.c.Facts().Keeper().State != facts.KeeperRunning || patient && m.away() {
		return
	}
	if m.triedBefore() != "" { // a warden before this one had it restarted
		m.first = &firstService{of: []*judged{m.takeUp()}}
		m.lookAtFirst()
		return
	}
	now, asker := m.atOnce(), m.askerOf(j)
	folder := ""
	if j.Caller == switchlog.CallerUpdate {
		folder = m.moved(asker)
	} else if patient && !m.claude.Tries() {
		folder = m.moved("")
	}
	if folder == "" {
		from := preferred(slices.DeleteFunc(m.wereOnline(), func(c candidate) bool { return c.held || m.gaveWay[c.name] }))
		if patient && !m.claude.Tries() && !m.starting() {
			from = m.cannotStart(from)
		}
		if !now {
			if idle := m.idleOnes(from); len(idle) > 0 || len(from) == 0 {
				from = idle
			} else {
				return // it looks again once one of them is idle
			}
		}
		folder = pickFirst(from, asker)
	}
	if folder == "" {
		m.toldFirst = j.ID
		m.firstDone("", true, "", nil)
		return
	}
	// Lent first: without that no launch spec can be built where the Claude Code before is
	// too old for this nestbox.
	pid, lent := m.tryWithClaude(folder)
	if !lent {
		pid = m.staleService(folder)
	}
	if pid != 0 && !m.newSpecReady(folder) {
		if lent {
			m.claude.TakeBack()
		}
		if m.starting() {
			return // it looks again soon
		}
		pid, lent = 0, false // it cannot be moved: how it does as it is says something too
	}
	m.c.Log().Info("nestbox.first", "one service is restarted onto the new version first", "folder", folder, "claude", lent)
	s := &judged{folder: folder, pid: pid, claude: lent, by: m.c.Now().Add(m.scaled(api.OnlineWait))}
	if pid == 0 && m.beingReplaced(folder) { // a warden before this one had it restarted, and the process before still ends
		p, _ := m.c.Servers().State(folder)
		s.pid = p.PID
	}
	m.first = &firstService{of: []*judged{s}}
	if pid != 0 {
		m.restartFirst(folder, pid, now)
	}
	m.lookAtFirst()
}

// moved is a folder whose service was online when the switch began and is to run this
// version already, "" for none: the one that a warden before this one had restarted, whether or not it has come online since. That of
// the folder that asked counts only where no other has.
func (m *Part) moved(asked string) string {
	last := ""
	for _, folder := range m.c.Facts().Folders() {
		if en, _ := m.c.Facts().Enabled(folder); !en || !m.online[folder] || m.gaveWay[folder] || !m.c.Facts().PathPresent(folder) ||
			!m.c.Servers().OfKeeper(folder) || m.heldFirst(folder) {
			continue
		}
		if sp, ok := m.c.Servers().Spec(folder); ok && pluginVersion(m.c.Layout().NestboxVersions(), sp.Env) == m.c.Version() {
			if folder != asked {
				return folder
			}
			last = folder
		}
	}
	return last
}

// firstLook is what the warden sees of the first service at one moment.
type firstLook struct {
	verdict facts.Verdict
	running bool
	network bool // the host reaches the backend, or it is not known yet
	waited  bool // its time to come online is over
}

// judge says whether the first service is judged by now, whether the new
// version has passed, and why a service that is not online says nothing against
// it or what is wrong with it. A cause that a person has to remove, a folder
// that Claude Code still counts as served and a host without a network are none
// of the version's.
func (l firstLook) judge() (done, ok bool, reason string) {
	v := l.verdict
	switch {
	case v.State == "online":
		return true, true, ""
	case v.State == "needs_action", v.Reason == facts.ReasonAlreadyServed:
		return true, true, v.Reason
	case !l.network:
		return true, true, "unreachable"
	case !l.waited:
		return false, false, ""
	case v.Reason != "":
		return true, false, v.Reason
	case l.running:
		return true, false, reasonNotOnline
	}
	return true, false, reasonDidNotRun
}

// lookAtFirst judges by what is known now: the new version has passed with the first
// service that is, and has failed once every one of them has.
func (m *Part) lookAtFirst() {
	if m.first == nil {
		m.chooseBroughtNow()
		return
	}
	f := m.c.Facts()
	if m.inStart() == nil && m.bringsFirst() == nil { // the keeper has decided without it
		m.endFirst()
		return
	}
	m.first.of = slices.DeleteFunc(m.first.of, func(s *judged) bool { en, _ := f.Enabled(s.folder); return !en })
	if len(m.first.of) == 0 { // turned off meanwhile: another one
		if m.triedBefore() != "" {
			m.claude.TakeBack()
		}
		m.endFirst()
		m.chooseFirst()
		return
	}
	now, next, patient := m.c.Now(), time.Time{}, m.hasTime()
	failed, passed, why := "", "", "" // passed: one that says nothing against the version, by why
	for _, s := range m.first.of {
		p, _ := m.c.Servers().State(s.folder)
		running := p.State == ipc.StateRunning && p.PID != s.pid
		if m.waitsIdle(s, p) && s.again && m.atOnce() && !s.atOnce { // the user asked to finish it meanwhile
			s.atOnce = true
			m.c.Services().CancelWait(ipc.Folder(s.folder), whenidle.Restart, "")
			m.restartFirst(s.folder, p.PID, true)
			p, _ = m.c.Servers().State(s.folder)
		}
		if m.waitsIdle(s, p) {
			if m.cannotWait(s) {
				m.c.Services().CancelWait(ipc.Folder(s.folder), whenidle.Restart, "")
				if m.claude.Lent() != "" {
					m.claude.TakeBack()
				}
				m.endFirst()
				m.chooseFirst()
				return
			}
			s.by = now.Add(m.scaled(api.OnlineWait))
		}
		if running && !s.ran {
			s.ran, s.by = true, now.Add(m.scaled(api.OnlineWait))
		}
		v := f.Online(ipc.Folder(s.folder))
		switch {
		case s.pid != 0 && !s.ran: // on the version before
			v = facts.Verdict{}
		case v.State == "needs_action": // a cause read from the process before holds the next one too
		case s.pid != 0 && v.Run.PID == s.pid, v.State == "online" && v.Run.PID != 0 && v.Run.PID != p.PID:
			v = facts.Verdict{} // on a process that is over, though the next one is known to run already
		}
		if patient && v.State != "online" && m.cannotTell(s.folder, v) { // another one can
			if m.triedBefore() != "" {
				m.claude.TakeBack()
			}
			if m.gaveWay == nil {
				m.gaveWay = map[string]bool{}
			}
			m.gaveWay[s.folder] = true
			m.endFirst()
			m.chooseFirst()
			return
		}
		unheard := patient && v.State != "online" && (m.away() || servedElsewhere(v)) // it says nothing for now
		if unheard {
			s.by = now.Add(m.scaled(api.OnlineWait))
		}
		done, ok, reason := firstLook{verdict: v, running: running, network: !m.away(), waited: !now.Before(s.by)}.judge()
		if unheard {
			done = false
		}
		if done && ok && reason == "" && m.forGood() {
			done, ok, reason = m.judgeForGood(s)
		} else if s.claude || s.failed != "" {
			done, ok, reason = m.judgeClaude(s, p, done, ok, reason)
		} else if done && !ok && patient && !s.again {
			m.startOnceMore(s, p)
			done = false
		}
		switch {
		case done && ok && reason != "":
			passed, why = s.folder, reason
		case done && ok:
			m.endFirst()
			m.firstDone(s.folder, true, reason, s.claudeOK)
			return
		case done:
			failed = reason
		case next.IsZero() || s.by.Before(next):
			next = s.by
		}
	}
	if next.IsZero() && passed != "" {
		m.endFirst()
		m.firstDone(passed, true, why, nil)
		return
	}
	if next.IsZero() {
		last := m.first.of[len(m.first.of)-1]
		folder, claudeOK := last.folder, last.claudeOK
		m.endFirst()
		m.firstDone(folder, false, failed, claudeOK)
		return
	}
	if m.first.timer != nil {
		m.first.timer.Stop()
	}
	m.first.timer = m.c.At(next, core.Act, "nestbox.first", m.lookAtFirst)
}

// chooseBroughtNow has the first service of the stage `services` chosen once that has
// begun.
func (m *Part) chooseBroughtNow() {
	if m.bringsFirst() != nil {
		m.chooseFirst()
	}
}

// startAllBut has every service start but that of the folder last; "" holds none back.
func (m *Part) startAllBut(last string) {
	if last == "" {
		m.c.Services().StartRest()
		return
	}
	m.c.Services().StartAllBut(ipc.Folder(last))
}

func (m *Part) endFirst() {
	if m.first.timer != nil {
		m.first.timer.Stop()
	}
	m.first = nil
}

// firstDone tells the keeper how the first service did, and in the stage `start` lets
// the others start when the version has passed, but the one of the folder that asked;
// otherwise the keeper goes back. claudeOK is how a new Claude Code did there, nil where
// none came or nothing was found out of it.
func (m *Part) firstDone(folder string, ok bool, reason string, claudeOK *bool) {
	m.c.Log().Info("nestbox.first", "the first service on the new version is judged", "folder", folder, "ok", ok, "reason", reason)
	if ok && !m.claude.WayBack() { // whatever was found out: nothing goes back any more
		if m.inStart() != nil {
			m.claude.Online(folder, true)
		} else {
			m.claude.Passed(folder)
		}
	}
	if j := m.inStart(); ok && j != nil {
		if asked := askedFrom(j); asked != folder {
			m.startAllBut(asked)
		} else {
			m.c.Services().StartRest()
		}
	}
	if j := m.c.Facts().Switching(); j != nil && j.Stage == switchlog.StageServices {
		m.toldFirst = j.ID
	}
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeSwitchCanary, Canary: &ipc.SwitchCanary{Folder: folder, OK: ok, ClaudeOK: claudeOK, Reason: reason}},
		func(r ipc.Message) {
			if r.Refused() {
				m.toldFirst = ""
				m.c.Log().Warn("nestbox.first", "keeper_refused", "the keeper did not take how the first service did", "code", r.Code, "error", r.Error)
			}
		})
}

// scaled is d at the module's timer scale (WithTimerScale).
func (m *Part) scaled(d time.Duration) time.Duration {
	if m.scale > 0 {
		return time.Duration(float64(d) * m.scale)
	}
	return d
}
