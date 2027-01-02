// Package sessions is the sessions of each folder's service as nestbox
// knows them from the hook signals: their registry with ids, addresses and
// titles, busy and idle with the busy fact's sessions source, turn tracking
// of reads of other sessions' text, the list with its tools and command,
// what happens to sessions when a folder is removed, and the reader of
// the hook spool, which hands the signals written while no warden answered
// to the core and drops duplicates across a warden restart.
package sessions

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/sessions/activity"
	"nestbox/internal/sessions/files"
	"nestbox/internal/sessions/history"
	"nestbox/internal/sessions/scan"
	"nestbox/internal/store"
)

// Option changes the module, for tests.
type Option func(*Module)

// WithProc replaces the process table the session processes are read
// from.
func WithProc(p proc.Proc) Option { return func(m *Module) { m.proc = p } }

// Module is the sessions module.
type Module struct {
	proc proc.Proc
	c    core.Core

	sessions map[string]*session // active sessions by id
	// spoolRead and checked are false after a start until the spool was
	// read and the session processes looked at: every folder is busy
	// until then.
	spoolRead, checked bool
	// spoolFails counts the reads of the spool that failed in a row.
	spoolFails int
	// unregistered marks folders with a session process older than
	// unregisteredProcessAge that never sent a signal.
	unregistered map[string]bool
	// running marks folders with a session process under their service,
	// as the last process scan saw them.
	running map[string]bool
	// dead is, by the active session, since when a look at the processes finds none of it.
	dead      map[string]time.Time
	spoolBusy bool // a spool read is under way
	procBusy  bool // a process scan is under way
	rescan    bool // another scan was asked for while one ran
	// handPIDs are the processes of the sessions opened by hand that still
	// run, by session, a removed folder's included; a scan looks only at
	// these.
	handPIDs map[string]handProcess
	recheck  *core.Timer
	// quietScan is a process scan armed for the moment a turn or wait has
	// gone idleDetectBound without a signal, when its copy may show an
	// interrupted turn's end.
	quietScan   *core.Timer
	quietScanAt time.Time
	// logs follow each running service's debug log; seen holds the
	// registered sessions' processes as last seen.
	logs map[string]*files.ServiceLog
	seen map[string]scan.Known
	// noRecord is since when Claude Code keeps no record of a session that runs.
	noRecord map[string]time.Time
	// arcChecked holds, for registered sessions never seen running,
	// the newest signal at the last read of their files; copies what was
	// read of the transcript copies; started is the module's start.
	arcChecked map[string]time.Time
	// askGone are the sessions of services that do not run whose logs are to be read, each
	// from when on.
	askGone map[string]time.Time
	// ending holds the sessions a SessionEnd ended whose process may
	// still run: an archive from the app runs that hook before the process
	// ends, so the archive line is read once the process is gone.
	ending map[string]*session
	copies files.Copies
	// spoolAt is when the last read of the spool that worked began; quiet what was read of
	// the transcripts of sessions without a signal.
	spoolAt time.Time
	// lookedAt is the same of a read whose signals could not be taken yet, and spooled the
	// sessions that they are of.
	lookedAt  time.Time
	spooled   map[string]bool
	lookAgain *core.Timer
	quiet     scan.QuietReads
	started   time.Time
	// notices are the session processes last notified, by folder.
	notices map[string]ProcessesNotice
	// gone, held and deaths judge the process exits of the service log.
	gone   map[string][]goneSession
	held   map[string][]files.OpenLine
	deaths map[string][]time.Time
	// openedAt is when a session of each folder last registered.
	openedAt map[string]time.Time
	// owners is the reading of whose the recorded sessions are.
	owners ownersRead
	// hist keeps the sessions history and the token count of the report.
	hist *history.History
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{proc: proc.System()}
	m.hist = history.New(m.historyConfig())
	for _, o := range opts {
		o(m)
	}
	return m
}

// Name is the module's name.
func (*Module) Name() string { return Name }

// hookEvents are the hook events the module reads.
var hookEvents = []string{decl.HookSessionStart, decl.HookUserPromptSubmit, decl.HookStop, decl.HookStopFailure,
	decl.HookInterrupt, decl.HookSubagentStart, decl.HookSubagentStop, decl.HookNotification, decl.HookPreToolUse,
	decl.HookPostToolUse, decl.HookSessionEnd, decl.HookConfigChange}

// Start loads the active sessions and registers the module's handlers.
func (m *Module) Start(c core.Core) error {
	m.c = c
	m.spoolRead, m.checked, m.spoolFails, m.spoolBusy, m.procBusy, m.recheck = false, false, 0, false, false, nil
	m.quietScan, m.quietScanAt = nil, time.Time{}
	m.sessions = map[string]*session{}
	m.handPIDs = map[string]handProcess{}
	m.unregistered = map[string]bool{}
	m.running, m.dead = map[string]bool{}, map[string]time.Time{}
	m.rescan, m.logs, m.seen, m.notices = false, map[string]*files.ServiceLog{}, map[string]scan.Known{}, map[string]ProcessesNotice{}
	m.noRecord = map[string]time.Time{}
	m.gone, m.held, m.deaths = map[string][]goneSession{}, map[string][]files.OpenLine{}, map[string][]time.Time{}
	m.openedAt = map[string]time.Time{}
	m.arcChecked, m.copies, m.started = map[string]time.Time{}, files.Copies{}, c.Now()
	m.quiet, m.spoolAt, m.lookedAt, m.spooled, m.lookAgain = scan.QuietReads{}, time.Time{}, time.Time{}, nil, nil
	m.ending, m.askGone = map[string]*session{}, map[string]time.Time{}
	err := c.Tx(func(tx *store.Tx) error {
		cs, err := loadSessions(tx, stateActive)
		var removed map[string]bool
		if len(cs) > 0 {
			removed = m.removedFolders(tx)
		}
		for _, cv := range cs {
			if removed[cv.folder] { // as an earlier version left it
				if err := markFolderRemoved(tx, cv.folder, c.Now()); err != nil {
					return err
				}
				continue
			}
			if cv.kind == kindHand {
				// A session opened by hand is never live: only its
				// record is kept, as when it is registered while the warden
				// runs; the process check keeps its process.
				if cv.tr.HandPID != 0 {
					m.handPIDs[cv.id] = handProcess{cv.tr.HandPID, cv.tr.HandRun}
				}
				continue
			}
			m.sessions[cv.id] = cv
			if cv.created.After(m.openedAt[cv.folder]) {
				m.openedAt[cv.folder] = cv.created
			}
		}
		if err != nil {
			return err
		}
		// A session whose folder was removed goes on running.
		cs, err = loadSessions(tx, stateFolderRemoved)
		for _, cv := range cs {
			if hand := (handProcess{cv.tr.HandPID, cv.tr.HandRun}); cv.kind == kindHand && hand.pid != 0 && !hand.gone(m.proc) {
				m.handPIDs[cv.id] = hand
			}
		}
		return err
	})
	if err != nil {
		return err
	}
	for _, ev := range hookEvents {
		c.On(core.OnSignal(ev, core.Observe, m.onSignal))
		c.On(core.OnHandSignal(ev, core.Observe, m.onHandSignal))
	}
	c.On(core.OnFact(facts.FactEnabled, core.Judge, func(facts.Change) { m.judge() }))
	c.On(core.OnService(facts.FactService, decl.HoldsSessions, core.Observe, m.onService))
	c.On(core.OnService(facts.FactPluginHealthy, decl.HoldsSessions, core.Judge, func(facts.Change) { m.judge() }))
	c.On(core.OnFact(facts.FactKeeper, core.Observe, func(facts.Change) { m.readSpool() }))
	c.On(core.OnFact(facts.FactSwitch, core.Observe, func(facts.Change) { m.readSpool() })) // not read before a new version has passed
	c.On(core.OnNotify(core.NotifyFolderRemoved, core.Observe, m.onFolderRemoved))
	c.Contribute(core.SessionReader(m.readRecords))
	c.Contribute(core.TalkReader(readTalks))
	c.Contribute(core.HandReader(m.handSession))
	c.Contribute(core.SessionBook(book{m}))
	c.On(core.OnNotify(core.NotifySessionOpened, core.Observe, func(any) { m.readSpool(); m.judge() }))
	c.On(core.OnNotify(core.NotifySessionGone, core.Observe, m.onSessionGone))
	c.On(core.OnNotify(core.NotifyOthersGiven, core.Observe, m.onOthersGiven))
	c.On(core.OnNotify(core.NotifySessionOpening, core.Observe, func(any) { m.judge() }))
	c.At(c.Now(), core.Observe, "sessions_background", m.endUnknown)
	c.Handle(OpList, m.list)
	c.Handle(OpOpened, m.listOpened)
	c.Handle(OpWhoami, m.whoami)
	c.Handle(OpHistory, m.hist.Answer)
	c.Contribute(core.StatusPart(m.status))
	c.Contribute(core.TokenCounter(m.hist.CountTokens))
	c.Contribute(core.ImpactPart(m.impact))
	for _, cv := range m.sessions {
		m.publish(cv, "")
	}
	m.judge()
	m.readSpool()
	m.scanProcesses()
	c.At(c.Now().Add(spoolScanInterval), core.Observe, "sessions_spool", m.spoolTick)
	c.At(c.Now().Add(processScanInterval), core.Observe, "sessions_processes", m.processTick)
	m.hist.Start(c)
	m.startOwners()
	return nil
}

func (m *Module) spoolTick() {
	m.readSpool()
	m.c.At(m.c.Now().Add(spoolScanInterval), core.Observe, "sessions_spool", m.spoolTick)
}

func (m *Module) processTick() {
	m.scanProcesses()
	m.c.At(m.c.Now().Add(processScanInterval), core.Observe, "sessions_processes", m.processTick)
}

// onSignal takes one hook signal of a session: the first signal of
// any kind registers it.
func (m *Module) onSignal(s core.Signal) {
	if s.Session == "" || s.Folder == "" {
		return
	}
	now := m.c.Now()
	sig := activity.ReadSignal(s.Event, s.At, s.Payload)
	var hookTitle string
	err := m.c.Tx(func(tx *store.Tx) error {
		if s.ID != "" {
			if err := rememberSignal(tx, s.ID, s.At); err != nil {
				return err
			}
		}
		cv, err := m.session(tx, s.Session, s.Folder, now)
		if err != nil {
			return err
		}
		if cv == nil || cv.state == stateFolderRemoved {
			return nil // it is about to be stopped, or has been: its last hooks come after the removal
		}
		late := lateSignal(cv, s.Event, activity.SignalTime(sig, now))
		users := hooktext.FromUserAfter(sig.Prompt, cv.tr.Box == activity.BoxAnswered || cv.tr.Box == activity.BoxShown)
		cv.tr = activity.Apply(cv.tr, sig, now)
		runEnded := cv.tr.RunEndedAt
		signalledAfterRun(cv, activity.SignalTime(sig, now))
		if activity.SignalTime(sig, now).After(m.dead[cv.id]) { // of a process since
			delete(m.dead, cv.id)
		}
		if sig.SessionID != "" {
			cv.localID = sig.SessionID
		}
		if sig.Transcript != "" {
			cv.transcript = sig.Transcript
		}
		if cv.tr.BackendGone = cv.tr.BackendGone && late; late {
			cv.tr = activity.Gone(cv.tr, now)
		}
		switch {
		case late:
		case s.Event == "SessionEnd" && sig.Reason != "clear" && sig.Reason != "resume":
			cv.state = stateEnded
			cv.endedAt = activity.SignalTime(sig, now)
			cv.tr.AtStop = runEnded.IsZero() || endsWithRun(cv, runEnded)
			m.stopFollows(cv.folder)
			m.ending[cv.id] = cv
		case cv.state != stateActive:
			cv.state = stateActive // a resumed session
			delete(m.ending, cv.id)
		}
		var read int64 // where the transcript ends that the title is read from
		if s.Event == "SessionStart" || s.Event == "UserPromptSubmit" {
			read = files.End(cv.transcript)
		}
		m.followTitle(cv, s.Event)
		if titleEvents[s.Event] {
			followOwner(cv)
		}
		if s.Event == "Stop" || s.Event == "StopFailure" {
			m.stopContext(cv)
		}
		if hookTitle = m.titles(cv, s.Event, sig, users); hookTitle != "" {
			n := &cv.tr.Named
			n.Gave, n.In, n.From = hookTitle, cv.transcript, read
		}
		m.settle(cv)
		switch s.Event {
		case "UserPromptSubmit":
			switch {
			case users:
				m.said(cv, sig.Prompt, activity.SignalTime(sig, now))
			case hooktext.FromSession(sig.Prompt):
				m.c.Publish(facts.SetReadOthers(cv.id, true))
			}
		case "Stop", "StopFailure", "Interrupt":
			cv.spoken = nil
		case "PreToolUse":
			if readsOthers(sig.ToolName) {
				m.c.Publish(facts.SetReadOthers(cv.id, true))
			}
		}
		if err := saveSession(tx, cv, now); err != nil {
			return err
		}
		if cv.state == stateActive {
			m.sessions[cv.id] = cv
		} else {
			delete(m.sessions, cv.id)
		}
		tx.AfterCommit(func() { m.publish(cv, hookTitle) })
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("sessions.signal", logx.Code(err, "session_save_failed"), "a hook signal could not be recorded",
			"event", s.Event)
	}
	m.judge()
	if s.Event == "Stop" || s.Event == "StopFailure" {
		// The transcript copy decides when the turn ended.
		m.scanProcesses()
	}
}

// stopContext keeps the context of the reply a Stop follows, so the list
// shows it at once; the read when the turn's end is judged keeps the
// figure then. Only the transcript the hooks named is read, at most its
// last mebibyte, from its end.
func (m *Module) stopContext(cv *session) {
	if cv.transcript == "" {
		return
	}
	cv.ctxRead = true
	if fig, err := files.LastContext(cv.transcript); err == nil && fig.Model != "" {
		cv.tr.Context = recordOf(fig, cv.tr.Context)
	}
}

// saidPrompt is a prompt that counts as the user's until its transcript
// record says otherwise.
type saidPrompt struct {
	text string
	at   time.Time
	path string // the transcript
	// mark is where in it the record is looked for from, next where the next
	// look begins.
	mark, next int64
	// judged: the record was found, or is not looked for any more.
	judged bool
	// marked: the session had read other sessions' text before the prompt.
	marked bool
}

// spoken are the prompts of the turn under way that count as the user's, with
// what the session had counted before them.
type spoken struct {
	turns   int
	first   time.Time
	said    time.Time
	prompts []saidPrompt
}

// said counts a prompt as the user's. Most of the prompts Claude Code sends by
// itself are told by how they begin; one that is not, such as one scheduled
// inside the session, reaches the hook exactly as a typed one, and only its
// transcript record is marked, which is written after the hook. So the prompt
// counts now and is judged by its record at the next signals.
func (m *Module) said(cv *session, prompt string, at time.Time) {
	if cv.spoken == nil {
		cv.spoken = &spoken{turns: cv.tr.Turns, first: cv.tr.FirstTurnAt, said: cv.tr.SaidAt}
	}
	p := saidPrompt{text: prompt, at: at, path: cv.transcript, marked: m.c.Facts().ReadOthers(cv.id)}
	if p.judged = prompt == "" || p.path == ""; !p.judged {
		p.mark = files.PromptMark(p.path)
		p.next = p.mark
	}
	cv.spoken.prompts = append(cv.spoken.prompts, p)
	cv.recount()
	m.c.Publish(facts.SetReadOthers(cv.id, false))
	m.settle(cv)
}

// settle judges the prompts of the turn under way by their records, and takes
// back the count of those that Claude Code sent by itself.
func (m *Module) settle(cv *session) {
	if cv.spoken == nil {
		return
	}
	ps := cv.spoken.prompts
	for i := 0; i < len(ps); {
		p := &ps[i]
		if !p.judged {
			system, found, next := files.PromptSince(p.path, p.next, p.text)
			p.next, p.judged = next, found || next-p.mark >= files.PromptAhead
			if system {
				switch {
				case p.marked && i+1 < len(ps):
					ps[i+1].marked = true
				case p.marked:
					m.c.Publish(facts.SetReadOthers(cv.id, true))
				}
				ps = slices.Delete(ps, i, i+1)
				continue
			}
		}
		i++
	}
	cv.spoken.prompts = ps
	cv.recount()
}

// recount sets the count of the user's turns, the first one's time and the
// time of the last from the prompts of the turn under way.
func (cv *session) recount() {
	s := cv.spoken
	cv.tr.Turns, cv.tr.FirstTurnAt, cv.tr.SaidAt = s.turns+len(s.prompts), s.first, s.said
	for _, p := range s.prompts {
		if p.at.After(cv.tr.SaidAt) {
			cv.tr.SaidAt = p.at
		}
	}
	if s.first.IsZero() && len(s.prompts) > 0 {
		cv.tr.FirstTurnAt = s.prompts[0].at
	}
}

// fromUser reports whether a prompt in a session opened by hand is the user
// speaking. Nothing is kept of such a session between its signals, so one that
// only a later record would tell stays counted.
func fromUser(sig activity.HookSignal, transcript string) bool {
	if !hooktext.FromUser(sig.Prompt) || transcript == "" || sig.Prompt == "" {
		return hooktext.FromUser(sig.Prompt)
	}
	system, _, _ := files.PromptSince(transcript, files.PromptMark(transcript), sig.Prompt)
	return !system
}

// session finds the session, registering it when it is new; nil for one of a folder that
// was removed.
func (m *Module) session(tx *store.Tx, id, folder string, now time.Time) (*session, error) {
	if cv := m.sessions[id]; cv != nil {
		return cv, nil
	}
	if m.removedFolders(tx)[folder] {
		return nil, nil
	}
	cv, err := loadSession(tx, id)
	if err != nil || cv != nil {
		return cv, err
	}
	seq, err := nextSeq(tx, folder)
	if err != nil {
		return nil, err
	}
	cv = &session{id: id, folder: folder, seq: seq, kind: kindService, state: stateActive, created: now,
		address: m.c.Host() + "/" + folder + "/" + strconv.Itoa(seq), tr: activity.Track{Activity: activity.Idle}}
	m.opened(folder)
	m.c.Log().Info("sessions.register", "a session registered", "session", id, "folder", folder,
		"address", cv.address)
	return cv, nil
}

// titles gives the title for the hook now handled: the short address at
// session start, the short address and the first words of the message on the
// user's first prompt; users tells whether the prompt is the user's. A title of the
// user's that one of these was written over is given back at each of the two until it
// stands.
func (m *Module) titles(cv *session, event string, sig activity.HookSignal, users bool) string {
	short := cv.folder + "/" + strconv.Itoa(cv.seq)
	switch {
	case cv.kind == kindBackground: // it was given its title when it was opened
		cv.titled = true
		return ""
	case cv.tr.Named.Back != "" && (event == "SessionStart" || event == "UserPromptSubmit"):
		return cv.tr.Named.Back
	case event == "SessionStart" && !cv.titled:
		cv.title = short
		return short
	case event == "UserPromptSubmit" && !cv.titled && users:
		cv.titled = true
		if w := firstWords(sig.Prompt, titleFirstWords); w != "" {
			short += " " + w
		}
		cv.tr.Named.Ours = short
		cv.title = short
		return short
	}
	return ""
}

// titleEvents are the signals at which a session's title is read from its
// transcript: its start, each prompt, each turn's end and its end, so a
// title changed in the app is taken by the end of the turn it was
// changed in, or at the next prompt.
var titleEvents = map[string]bool{"SessionStart": true, "UserPromptSubmit": true, "Stop": true,
	"StopFailure": true, "SessionEnd": true}

// followTitle takes the newest title of the session's transcript when it is
// not one nestbox gave it: the user's or Claude Code's. The session then
// counts as titled, so nestbox sends no title of its own over it, at a
// prompt or at a start again after a restart or a resume. Only the
// transcript's end is read.
func (m *Module) followTitle(cv *session, event string) {
	if cv.transcript == "" || !titleEvents[event] {
		return
	}
	m.settleTitle(cv)
	m.keepTitle(cv, files.LatestTitle(cv.transcript))
}

// settleTitle finds out whether the title that a hook's answer gave last was written over
// one that the user gave while the hook ran. That one is the session's title then, and
// goes back into the session with the next hook that can name it.
func (m *Module) settleTitle(cv *session) {
	n := &cv.tr.Named
	if n.Gave == "" {
		return
	}
	own := func(t string) bool { return t == n.Ours || t == n.Over || m.startTitle(cv, t) }
	users, over := files.GivenBefore(n.In, n.From, n.Gave, own)
	switch {
	case !over:
	case users == "":
		*n = activity.Named{Ours: n.Ours}
	default:
		cv.title, cv.titled = users, true
		*n = activity.Named{Ours: n.Ours, Back: users, Over: n.Gave}
	}
}

// keepTitle takes the newest title of a transcript unless it is nestbox's, and reports
// whether it was taken.
func (m *Module) keepTitle(cv *session, t string) bool {
	n := &cv.tr.Named
	if t != "" && t == n.Back && n.Gave == "" { // the user gave it again
		n.Back, n.Over = "", ""
	}
	if t == "" || m.ownTitle(cv, t) {
		return false
	}
	cv.title, cv.titled = t, true
	n.Back, n.Over = "", ""
	return true
}

// takeTitle takes a title read from a live session's transcript outside a
// hook signal by the rule followTitle keeps, saves and publishes it, and
// reports whether it was taken.
func (m *Module) takeTitle(cv *session, t string) bool {
	if !m.keepTitle(cv, t) {
		return false
	}
	m.save(cv)
	m.publish(cv, "")
	return true
}

// ownTitle reports whether a transcript's title is the session's stored one or one that
// nestbox gave it.
func (m *Module) ownTitle(cv *session, t string) bool {
	n := cv.tr.Named
	return t == cv.title || t == n.Ours || t == n.Gave || t == n.Over || m.startTitle(cv, t)
}

// startTitle reports whether a title is what the session starts with: its short address, or
// the service's name or name prefix, which a session the service creates may carry.
func (m *Module) startTitle(cv *session, t string) bool {
	host := m.c.Host()
	return t == cv.folder+"/"+strconv.Itoa(cv.seq) || t == core.ServiceName(host, cv.folder) || strings.HasPrefix(t, host+"-"+cv.folder)
}

// firstWords is the message's first words within max characters, cut at a
// word's end where it can be.
func firstWords(msg string, max int) string {
	msg = strings.Join(strings.Fields(msg), " ")
	if utf8.RuneCountInString(msg) <= max {
		return msg
	}
	r := []rune(msg)[:max]
	cut := string(r)
	if i := strings.LastIndexByte(cut, ' '); i > 0 && r[max-1] != ' ' && []rune(msg)[max] != ' ' {
		cut = cut[:i]
	}
	return strings.TrimSpace(cut)
}

// onOthersGiven marks the turn of a session into which nestbox brought others' messages,
// as one in which the session reads them itself.
func (m *Module) onOthersGiven(session any) {
	if id, _ := session.(string); m.sessions[id] != nil {
		m.c.Publish(facts.SetReadOthers(id, true))
	}
}

// readerTools are the tools whose answer carries other sessions' text:
// nestbox's own by name, and Remote Control's reads of other sessions. The status is
// none: of a session it has at most the title of one that waits for the user.
var readerTools = map[string]bool{"sessions_list": true, "sessions_history": true, "events_list": true,
	"inbox_list": true, "inbox_read": true, "inbox_claim": true, "blocked_read": true}

// nestboxToolPrefix is the full name's prefix of nestbox's tools.
const nestboxToolPrefix = "mcp__plugin_nestbox_nestbox__"

func readsOthers(tool string) bool {
	if name, ok := strings.CutPrefix(tool, nestboxToolPrefix); ok {
		return readerTools[name]
	}
	return strings.HasPrefix(tool, "mcp__") && (strings.HasSuffix(tool, "__list_events") ||
		strings.HasSuffix(tool, "__get_event"))
}

// publish writes the session fact.
func (m *Module) publish(cv *session, hookTitle string) {
	if cv.state != stateActive {
		m.c.Publish(facts.SetSession(cv.id, nil))
		return
	}
	m.c.Publish(facts.SetSession(cv.id, &facts.Session{ID: cv.id, Folder: cv.folder, Address: cv.address,
		Title: cv.title, HookTitle: hookTitle, Background: cv.kind == kindBackground}))
}

// sessionBusy reports whether a session is busy at now, and when that
// may change without a signal (zero for never).
func (m *Module) sessionBusy(cv *session, now time.Time) (bool, time.Time) {
	t := cv.tr
	if !m.noProcess(cv.id).IsZero() {
		return false, time.Time{} // nothing runs in it, and nobody looks at its transcript copy any more
	}
	if activity.BusyActivity(t.Activity) {
		if t.BoxStands() && len(t.Running()) == 0 {
			return false, time.Time{} // nestbox's own question holds nothing up
		}
		if t.Activity == activity.Waiting {
			return true, time.Time{}
		}
		end := t.LastSignalAt
		if t.Since.After(end) {
			end = t.Since
		}
		return true, end.Add(keyTurnTimeout.Get(m.c.Settings()))
	}
	if t.Activity == activity.Unknown {
		return true, time.Time{}
	}
	if stopped(t) {
		// The transcript copy decides once a look after the Stop read it:
		// idle when it shows the turn's end, busy while it does not. When
		// it cannot be read, idle a while after the last signal. A copy
		// that never shows the end holds the turn only up to the turn
		// timeout, counted like a turn's from the newest signal.
		if cv.copyKnown && !cv.copyAt.Before(t.ActivityAt) {
			if cv.copyOver {
				return false, time.Time{}
			}
			end := t.LastSignalAt
			if t.ActivityAt.After(end) {
				end = t.ActivityAt
			}
			if end = end.Add(keyTurnTimeout.Get(m.c.Settings())); now.Before(end) {
				return true, end
			}
			return false, time.Time{}
		}
		if end := t.LastSignalAt.Add(idleFallbackAfter); now.Before(end) {
			return true, end
		}
	}
	return false, time.Time{}
}

// stopped says that the session's hooks have said that its turn is over.
func stopped(t activity.Track) bool { return t.ActivityBy == "Stop" || t.ActivityBy == "StopFailure" }

// judge applies the turn timeout, writes every folder's busy source and
// arms the next check.
func (m *Module) judge() {
	now := m.c.Now()
	busy, unshown, opened := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var next time.Time
	timeout := keyTurnTimeout.Get(m.c.Settings())
	for _, a := range core.Opened(m.c).BeingOpened() {
		if parts := strings.Split(a, "/"); len(parts) == 3 {
			opened[parts[1]] = true
		}
	}
	for _, cv := range m.sessions {
		// Until the spool is read a resume may wait there unseen.
		if m.spoolRead {
			gone, again := m.goneWithoutService(cv, now)
			if gone {
				continue
			}
			ended, due := m.pastWindow(cv, now)
			if ended {
				continue
			}
			if !again.IsZero() && (next.IsZero() || again.Before(next)) {
				next = again
			}
			if !due.IsZero() && (next.IsZero() || due.Before(next)) {
				next = due
			}
		}
		if m.spoolRead && activity.TimedOut(cv.tr, now, timeout) {
			cv.tr = activity.Expire(cv.tr, now)
			m.save(cv)
			m.c.Notify(core.NotifyTurnEnded, cv.id)
		}
		if m.spoolRead {
			tr, due, ended := activity.Unfinished(cv.tr, now, timeout)
			if ended {
				cv.tr = tr
				m.save(cv)
				m.c.Notify(core.NotifyTurnEnded, cv.id)
			}
			if !due.IsZero() && (next.IsZero() || due.Before(next)) {
				next = due
			}
		}
		b, at := m.sessionBusy(cv, now)
		switch {
		case cv.kind == kindBackground: // which no restart of the service touches
			first := cv.created.Add(coredecl.DeliveryAckWait) // it was opened for a turn, which begins until then
			if fresh := cv.tr.Prompted().IsZero() && first.After(now); b || fresh {
				opened[cv.folder] = true
				if fresh && (next.IsZero() || first.Before(next)) {
					next = first
				}
			}
		case b:
			busy[cv.folder] = true
			unshown[cv.folder] = unshown[cv.folder] || !m.shown(cv)
		}
		// A time already past is not armed: it would fire again at once.
		if at.After(now) && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	ready := m.spoolRead && m.checked
	for _, f := range m.c.Facts().Folders() {
		// Without a running hook program a session sends no signals, so
		// one that is there may be in a turn: the folder counts as busy.
		blind := m.running[f] && !m.c.Facts().PluginHealthy(ipc.Folder(f))
		m.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), !ready || busy[f] || m.unregistered[f] || blind))
		m.c.Publish(facts.SetBusyUnshown(f, unshown[f]))
		m.c.Publish(facts.SetBusyOpened(f, opened[f]))
	}
	if m.recheck != nil {
		m.recheck.Stop()
		m.recheck = nil
	}
	if !next.IsZero() {
		m.recheck = m.c.At(next, core.Judge, "sessions_judge", m.judge)
	}
	m.armQuietScan(now)
}

// armQuietScan arms one process scan at the earliest time a session
// in a turn or a wait reaches idleDetectBound without a signal, so that an
// interrupted turn is idle within that bound rather than at the next
// periodic scan.
func (m *Module) armQuietScan(now time.Time) {
	var at time.Time
	for _, cv := range m.sessions {
		if cv.tr.Activity != activity.Working && cv.tr.Activity != activity.Waiting {
			continue
		}
		q := cv.tr.LastSignalAt.Add(idleDetectBound)
		if q.After(now) && (at.IsZero() || q.Before(at)) {
			at = q
		}
	}
	if at.Equal(m.quietScanAt) {
		return
	}
	if m.quietScan != nil {
		m.quietScan.Stop()
		m.quietScan = nil
	}
	m.quietScanAt = at
	if !at.IsZero() {
		m.quietScan = m.c.At(at, core.Observe, "sessions_quiet_scan", func() {
			m.quietScan, m.quietScanAt = nil, time.Time{}
			m.scanProcesses()
		})
	}
}

// save writes a session's row outside a signal.
func (m *Module) save(cv *session) {
	err := m.c.Tx(func(tx *store.Tx) error { return saveSession(tx, cv, m.c.Now()) })
	if err != nil {
		m.c.Log().WarnErr("sessions.save", logx.Code(err, "session_save_failed"), "a session could not be recorded",
			"session", cv.id)
	}
}

// onService makes the sessions of a folder whose service is not running
// idle: their processes ended with it.
func (m *Module) onService(fc facts.Change) {
	m.serviceChanged(fc, m.c.Now())
	if at := serviceEnds(fc, m.c.Now()); !at.IsZero() {
		m.noteAtStop(fc.Service.Name, at)
	}
	s, ok := fc.New.(ipc.ServiceProc)
	if ok && s.State == ipc.StateRunning {
		// A hook of the new service's session that came before the
		// warden held the service was asked to come back and spooled; it
		// is placed now rather than at the next scan. Until the spool's
		// first read the reads at the start and their retries cover it.
		if old, _ := fc.Old.(ipc.ServiceProc); m.spoolRead && (old.PID != s.PID || old.State != ipc.StateRunning) {
			m.readSpool()
		}
		return
	}
	now, folder := m.c.Now(), fc.Service.Name
	for _, cv := range m.sessions {
		if cv.folder == folder && cv.kind != kindBackground && cv.tr.Activity != activity.Idle {
			cv.tr = activity.Gone(cv.tr, now)
			m.save(cv)
		}
	}
	m.askWithoutService(folder)
	m.endOfDisabled(folder, now)
	delete(m.unregistered, folder)
	delete(m.running, folder)
	delete(m.logs, folder)
	m.processesGone(folder)
	m.judge()
}

// removedFolders are the folders that were removed, by the record of that; none where it
// cannot be read.
func (m *Module) removedFolders(tx *store.Tx) map[string]bool {
	recs, err := records.Folders(m.c, tx)
	if err != nil && !errors.Is(err, records.ErrNoReader) {
		m.c.Log().WarnErr("sessions.folder_removed", logx.Code(err, "db_read"), "the removed folders could not be read")
	}
	out := map[string]bool{}
	for _, k := range recs.Known {
		out[k.Short] = k.Retired
	}
	return out
}

// onFolderRemoved marks the removed folder's sessions.
func (m *Module) onFolderRemoved(data any) {
	r, ok := data.(core.FolderRemoved)
	if !ok {
		return
	}
	err := m.c.Tx(func(tx *store.Tx) error { return markFolderRemoved(tx, r.Short, m.c.Now()) })
	if err != nil {
		m.c.Log().WarnErr("sessions.folder_removed", logx.Code(err, "session_save_failed"),
			"the removed folder's sessions could not be marked", "folder", r.Short) // the next start marks them
	}
	for id, cv := range m.sessions {
		if cv.folder == r.Short {
			delete(m.sessions, id)
			m.c.Publish(facts.SetSession(id, nil))
			m.c.Publish(facts.SetReadOthers(id, false))
		}
	}
	delete(m.unregistered, r.Short)
	delete(m.running, r.Short)
	delete(m.logs, r.Short)
	delete(m.gone, r.Short)
	delete(m.held, r.Short)
	delete(m.openedAt, r.Short)
	m.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(r.Short), false))
	m.judge()
}

// endOfDisabled ends the sessions of a disabled folder whose service has
// stopped: nothing runs them any more and nothing starts them again until the
// folder is enabled, so they no longer count as active. A session
// opened by hand has its own process and is left to its own signals.
func (m *Module) endOfDisabled(folder string, now time.Time) {
	if enabled, known := m.c.Facts().Enabled(folder); !known || enabled {
		return
	}
	for id, cv := range m.sessions {
		if cv.folder != folder || cv.kind != kindService {
			continue
		}
		cv.state, cv.endedAt, cv.tr.AtStop = stateEnded, now, true
		m.save(cv)
		delete(m.sessions, id)
		m.c.Publish(facts.SetSession(id, nil))
		m.c.Publish(facts.SetReadOthers(id, false))
	}
}
