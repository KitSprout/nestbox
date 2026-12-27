package selfupdate

import (
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
)

// The last step of the start check of an update: one service that was online
// when the switch began starts first, and the others follow once it is online.
// The warden says to the keeper how it did. An install has no such step: a
// service that does not come online is no failure there.

// onlineWait is how long the first service on a new version has to come online.
const onlineWait = 3 * time.Minute

// Why the first service is not online, when its verdict names no reason.
const (
	reasonNotOnline = "not_online_after_start"
	reasonDidNotRun = "did_not_run"
)

// firstService is the service that is judged for the new version.
type firstService struct {
	folder string
	by     time.Time // when it has to be online
	ran    bool      // it was seen running, and by counts from then
	timer  *core.Timer
}

// inStart is the update whose new version is being started, nil when there is
// none.
func (m *Module) inStart() *switchlog.Journal {
	j := m.c.Facts().Switching()
	if j == nil || j.Stage != switchlog.StageStart || j.Caller == switchlog.CallerInstall {
		return nil
	}
	return j
}

// candidate is a folder whose service was online when the switch began.
type candidate struct {
	name                 string
	entry, session, held bool
}

// pickFirst chooses the service to start first: an ordinary folder before the
// entry and, of those, one with an open session first; never the folder that
// asked for the update, unless it is the only one; and one that is held, which
// cannot start, only when every one is. "" when there is none.
func pickFirst(from []candidate, asked string) string {
	if len(from) > 1 {
		from = slices.DeleteFunc(slices.Clone(from), func(c candidate) bool { return c.name == asked })
	}
	rank := func(c candidate) int {
		n := 0
		if c.held {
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

// chooseFirst has one service start before the others, or says at once that
// there is none to wait for. It runs once every module has started and before
// the keeper is told which services to run.
func (m *Module) chooseFirst() {
	j := m.inStart()
	if j == nil {
		return
	}
	f := m.c.Facts()
	var from []candidate
	for _, folder := range core.WereOnline(m.c) {
		if en, _ := f.Enabled(folder); en && f.PathPresent(folder) {
			from = append(from, candidate{name: folder, entry: folder == core.EntryFolder,
				session: len(f.Sessions(folder)) > 0, held: len(m.c.Services().Holds(folder)) > 0})
		}
	}
	asked := ""
	if j.AskedBy != nil {
		asked = j.AskedBy.Folder
	}
	folder := pickFirst(from, asked)
	if folder == "" {
		m.firstDone("", true, "")
		return
	}
	m.c.Log().Info("selfupdate.first", "one service starts first on the new version", "folder", folder, "were_online", len(from))
	m.first = &firstService{folder: folder, by: m.c.Now().Add(m.scaled(onlineWait))}
	m.c.Services().StartFirst(folder)
	m.lookAtFirst()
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

// lookAtFirst judges the first service by what is known now.
func (m *Module) lookAtFirst() {
	s := m.first
	if s == nil {
		return
	}
	f := m.c.Facts()
	if m.inStart() == nil { // the keeper has decided without it
		m.endFirst()
		return
	}
	if en, _ := f.Enabled(s.folder); !en { // turned off meanwhile: another one
		m.endFirst()
		m.chooseFirst()
		return
	}
	now := m.c.Now()
	p, _ := f.Service(s.folder)
	running := p.State == ipc.StateRunning
	if running && !s.ran {
		s.ran, s.by = true, now.Add(m.scaled(onlineWait))
	}
	reachable, known := f.Network()
	done, ok, reason := firstLook{verdict: f.Online(s.folder), running: running, network: reachable || !known, waited: !now.Before(s.by)}.judge()
	if done {
		m.endFirst()
		m.firstDone(s.folder, ok, reason)
		return
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = m.c.At(s.by, core.Act, "selfupdate.first", m.lookAtFirst)
}

func (m *Module) endFirst() {
	if m.first.timer != nil {
		m.first.timer.Stop()
	}
	m.first = nil
}

// firstDone tells the keeper how the first service did, and lets the others
// start when the version has passed; otherwise the keeper goes back. A Claude
// Code version that comes with the switch would be judged here too (ClaudeOK).
func (m *Module) firstDone(folder string, ok bool, reason string) {
	m.c.Log().Info("selfupdate.first", "the first service on the new version is judged", "folder", folder, "ok", ok, "reason", reason)
	if ok {
		m.c.Services().StartRest()
	}
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeSwitchCanary, Canary: &ipc.SwitchCanary{Folder: folder, OK: ok, Reason: reason}},
		func(r ipc.Message) {
			if r.Error != "" {
				m.c.Log().Warn("selfupdate.first", "keeper_refused", "the keeper did not take how the first service did", "error", r.Error)
			}
		})
}

// scaled is d at the module's timer scale (WithTimerScale).
func (m *Module) scaled(d time.Duration) time.Duration {
	if m.scale > 0 {
		return time.Duration(float64(d) * m.scale)
	}
	return d
}
