// Package sessions is the sessions of each folder's service as nestbox
// knows them from the hook signals: their registry with ids, addresses and
// titles, busy and idle with the busy fact's sessions source, turn tracking
// of reads of other sessions' text, the list with its tools and command,
// what happens to sessions when a folder is removed, and the reader of
// the hook spool, which hands the signals written while no warden answered
// to the core and drops duplicates across a warden restart.
package sessions

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/sessions/files"
	"nestbox/internal/sessions/tokens"
	"nestbox/internal/store"
)

// Option changes the module, for tests.
type Option func(*Module)

// WithProc replaces the process table the session processes are read
// from.
func WithProc(p proc.Proc) Option { return func(m *Module) { m.proc = p } }

// Statuses asks Claude Code, the program exe run with env, what the sessions on
// this computer do, by the ids of their processes.
type Statuses func(ctx context.Context, exe string, env []string) (map[int]string, error)

// WithStatuses replaces the question to Claude Code (tests).
func WithStatuses(f Statuses) Option { return func(m *Module) { m.statuses = f } }

// Module is the sessions module.
type Module struct {
	proc     proc.Proc
	statuses Statuses
	// statusFailed: the last question to Claude Code had no answer, and the
	// log says so.
	statusFailed bool
	// askPause holds the questions back after one had no answer; mute is what
	// was said of the processes that send no signals; oddStatus are the words
	// the log named as not known.
	askPause  asking
	mute      map[string]asking
	oddStatus map[string]bool
	c         core.Core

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
	running   map[string]bool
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
	seen map[string]known
	// arcChecked holds, for registered sessions never seen running,
	// the newest signal at the last read of their files; copies what was
	// read of the transcript copies; started is the module's start.
	arcChecked map[string]time.Time
	// ending holds the sessions a SessionEnd ended whose process may
	// still run: an archive from the app runs that hook before the process
	// ends, so the archive line is read once the process is gone.
	ending  map[string]*session
	copies  files.Copies
	started time.Time
	// notices are the session processes last notified, by folder.
	notices map[string]ProcessesNotice
	// gone, held and deaths judge the process exits of the service log.
	gone   map[string][]goneSession
	held   map[string][]files.OpenLine
	deaths map[string][]time.Time
	// openedAt is when a session of each folder last registered.
	openedAt map[string]time.Time
	// histLast holds each session's last row of the history while it is
	// of an active session; histTimer is the next look, histBase the time
	// the interval counts from and histPrev the last look's time.
	histLast           map[string]histMark
	histTimer          *core.Timer
	histBase, histPrev time.Time
	// tokens counts for the report of the host; it locks itself, for workers.
	tokens tokens.Reader
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{proc: proc.System()}
	for _, o := range opts {
		o(m)
	}
	if m.statuses == nil {
		m.statuses = func(ctx context.Context, exe string, env []string) (map[int]string, error) {
			c, err := claudecli.New(exe, append(env[:len(env):len(env)], "DISABLE_TELEMETRY=1"), m.c.Clock(), m.c.Log())
			if err != nil {
				return nil, err
			}
			return c.Sessions(ctx)
		}
	}
	return m
}

// Name is the module's name.
func (*Module) Name() string { return Name }

// hookEvents are the hook events the module reads.
var hookEvents = []string{"SessionStart", "UserPromptSubmit", "Stop", "StopFailure", "Interrupt", "SubagentStart",
	"SubagentStop", "Notification", "PreToolUse", "PostToolUse", "SessionEnd", "ConfigChange"}

// Start loads the active sessions and registers the module's handlers.
func (m *Module) Start(c core.Core) error {
	m.c = c
	m.spoolRead, m.checked, m.spoolFails, m.spoolBusy, m.procBusy, m.recheck = false, false, 0, false, false, nil
	m.quietScan, m.quietScanAt = nil, time.Time{}
	m.sessions = map[string]*session{}
	m.handPIDs = map[string]handProcess{}
	m.unregistered = map[string]bool{}
	m.running = map[string]bool{}
	m.rescan, m.logs, m.seen, m.notices = false, map[string]*files.ServiceLog{}, map[string]known{}, map[string]ProcessesNotice{}
	m.gone, m.held, m.deaths = map[string][]goneSession{}, map[string][]files.OpenLine{}, map[string][]time.Time{}
	m.openedAt = map[string]time.Time{}
	m.arcChecked, m.copies, m.started = map[string]time.Time{}, files.Copies{}, c.Now()
	m.ending = map[string]*session{}
	m.askPause, m.mute, m.oddStatus = asking{}, map[string]asking{}, map[string]bool{}
	err := c.Tx(func(tx *store.Tx) error {
		cs, err := loadSessions(tx, stateActive)
		for _, cv := range cs {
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
	c.On(core.OnFact(facts.FactService, core.Observe, m.onService))
	c.On(core.OnFact(facts.FactPluginHealthy, core.Judge, func(facts.Change) { m.judge() }))
	c.On(core.OnFact(facts.FactKeeper, core.Observe, func(facts.Change) { m.readSpool() }))
	c.On(core.OnNotify(core.NotifyFolderRemoved, core.Observe, m.onFolderRemoved))
	c.Contribute(core.SessionReader(m.readRecords))
	c.Contribute(core.TalkReader(readTalks))
	c.Handle(OpList, m.list)
	c.Handle(OpOpened, m.listOpened)
	c.Handle(OpWhoami, m.whoami)
	c.Handle(OpHistory, m.history)
	c.Contribute(core.StatusPart(m.status))
	c.Contribute(core.TokenCounter(m.countTokens))
	c.Contribute(core.ImpactPart(m.impact))
	for _, cv := range m.sessions {
		m.publish(cv, "")
	}
	m.judge()
	m.readSpool()
	m.scanProcesses()
	c.At(c.Now().Add(spoolScanInterval), core.Observe, "sessions_spool", m.spoolTick)
	c.At(c.Now().Add(processScanInterval), core.Observe, "sessions_processes", m.processTick)
	m.startHistory()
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
	sig := readSignal(s.Event, s.At, s.Payload)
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
		users := hooktext.FromUserAfter(sig.Prompt, cv.tr.Box == boxAnswered || cv.tr.Box == boxShown)
		cv.tr = apply(cv.tr, sig, now)
		signalledAfterRun(cv, signalTime(sig, now))
		if sig.SessionID != "" {
			cv.localID = sig.SessionID
		}
		if sig.Transcript != "" {
			cv.transcript = sig.Transcript
		}
		switch {
		case s.Event == "SessionEnd" && sig.Reason != "clear" && sig.Reason != "resume":
			cv.state = stateEnded
			cv.endedAt = signalTime(sig, now)
			m.ending[cv.id] = cv
		case cv.state != stateActive:
			cv.state = stateActive // a resumed session
			delete(m.ending, cv.id)
		}
		m.followTitle(cv, s.Event)
		if s.Event == "Stop" || s.Event == "StopFailure" {
			m.stopContext(cv)
		}
		hookTitle = m.titles(cv, s.Event, sig, users)
		m.settle(cv)
		switch s.Event {
		case "UserPromptSubmit":
			switch {
			case users:
				m.said(cv, sig.Prompt, signalTime(sig, now))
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
func fromUser(sig hookSignal, transcript string) bool {
	if !hooktext.FromUser(sig.Prompt) || transcript == "" || sig.Prompt == "" {
		return hooktext.FromUser(sig.Prompt)
	}
	system, _, _ := files.PromptSince(transcript, files.PromptMark(transcript), sig.Prompt)
	return !system
}

// session finds the session, registering it when it is new.
func (m *Module) session(tx *store.Tx, id, folder string, now time.Time) (*session, error) {
	if cv := m.sessions[id]; cv != nil {
		return cv, nil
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
		address: m.c.Host() + "/" + folder + "/" + strconv.Itoa(seq), tr: track{Activity: Idle}}
	m.opened(folder)
	m.c.Log().Info("sessions.register", "a session registered", "session", id, "folder", folder,
		"address", cv.address)
	return cv, nil
}

// titles gives the title for the hook now handled, by Claude Code's
// version: the short address at session start, the short address and the
// first words of the message on the user's first prompt; users tells whether
// the prompt is the user's.
func (m *Module) titles(cv *session, event string, sig hookSignal, users bool) string {
	if !m.hookTitles(cv.folder) {
		return ""
	}
	short := cv.folder + "/" + strconv.Itoa(cv.seq)
	switch {
	case event == "SessionStart" && !cv.titled:
		cv.title = short
		return short
	case event == "UserPromptSubmit" && !cv.titled && users:
		cv.titled = true
		if w := firstWords(sig.Prompt, titleFirstWords); w != "" {
			short += " " + w
		}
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
	t := files.LatestTitle(cv.transcript)
	if t == "" || m.ownTitle(cv, t) {
		return
	}
	cv.title, cv.titled = t, true
}

// takeTitle takes a title read from a live session's transcript outside a
// hook signal by the rule followTitle keeps, saves and publishes it, and
// reports whether it was taken.
func (m *Module) takeTitle(cv *session, t string) bool {
	if t == "" || m.ownTitle(cv, t) {
		return false
	}
	cv.title, cv.titled = t, true
	m.save(cv)
	m.publish(cv, "")
	return true
}

// ownTitle reports whether a transcript's title is the session's stored
// one or one nestbox gave it: its start title, or the service's name or
// name prefix, which a session the service creates may carry.
func (m *Module) ownTitle(cv *session, t string) bool {
	host := m.c.Host()
	return t == cv.title || t == cv.folder+"/"+strconv.Itoa(cv.seq) || t == core.ServiceName(host, cv.folder) ||
		strings.HasPrefix(t, host+"-"+cv.folder)
}

// hookTitles reports whether the folder's Claude Code takes titles from
// hooks.
func (m *Module) hookTitles(folder string) bool {
	v, err := claudecli.ParseVersion(m.c.Facts().ClaudeVersion(folder))
	if err != nil {
		return false
	}
	min, _ := claudecli.ParseVersion(hookTitleVersion)
	return !v.Less(min)
}

// autoMode reports whether the folder's service starts sessions in auto
// mode, from the launch specification the keeper holds: only there is a
// session asked to set its title, as in other modes each change would
// need the user's approval.
func (m *Module) autoMode(folder string) bool {
	sp, ok := m.c.Facts().Spec(folder)
	if !ok {
		return false
	}
	for i, a := range sp.Args {
		if a == "--permission-mode" && i+1 < len(sp.Args) {
			return sp.Args[i+1] == autoPermissionMode
		}
		if v, ok := strings.CutPrefix(a, "--permission-mode="); ok {
			return v == autoPermissionMode
		}
	}
	return false
}

// autoPermissionMode is the name of Claude Code's auto permission mode.
const autoPermissionMode = "auto"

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

// readerTools are the tools whose answer carries other sessions' text:
// nestbox's own by name, and Remote Control's reads of other sessions.
var readerTools = map[string]bool{"list_sessions": true, "search_sessions": true, "sessions_history": true, "events_list": true,
	"status": true, "inbox_list": true, "inbox_read": true, "inbox_claim": true, "blocked_read": true}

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
		Title: cv.title, HookTitle: hookTitle, AskTitle: !m.hookTitles(cv.folder) && !cv.titled && m.autoMode(cv.folder)}))
}

// sessionBusy reports whether a session is busy at now, and when that
// may change without a signal (zero for never).
func (m *Module) sessionBusy(cv *session, now time.Time) (bool, time.Time) {
	t := cv.tr
	if busyActivity(t.Activity) {
		if t.boxStands() && len(t.Running()) == 0 {
			return false, time.Time{} // nestbox's own question holds nothing up
		}
		if t.Activity == Waiting {
			return true, time.Time{}
		}
		end := t.LastSignalAt
		if t.Since.After(end) {
			end = t.Since
		}
		return true, end.Add(keyTurnTimeout.Get(m.c.Settings()))
	}
	if t.Activity == Unknown {
		return true, time.Time{}
	}
	if t.ActivityBy == "Stop" || t.ActivityBy == "StopFailure" {
		// The transcript copy decides once a look after the Stop read it:
		// idle when it shows the turn's end, busy while it does not. When
		// it cannot be read, idle a while after the last signal. A copy
		// that never shows the end holds the turn only up to the turn
		// timeout, counted like a turn's from the newest signal.
		if cv.copyKnown && !cv.copyAt.Before(t.ActivityAt) {
			if cv.copyEnded {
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

// judge applies the turn timeout, writes every folder's busy source and
// arms the next check.
func (m *Module) judge() {
	now := m.c.Now()
	busy := map[string]bool{}
	var next time.Time
	timeout := keyTurnTimeout.Get(m.c.Settings())
	for _, cv := range m.sessions {
		// Until the spool is read a resume may wait there unseen.
		if m.spoolRead {
			ended, due := m.pastWindow(cv, now)
			if ended {
				continue
			}
			if !due.IsZero() && (next.IsZero() || due.Before(next)) {
				next = due
			}
		}
		if m.spoolRead && timedOut(cv.tr, now, timeout) {
			cv.tr = expire(cv.tr, now)
			m.save(cv)
		}
		b, at := m.sessionBusy(cv, now)
		if b {
			busy[cv.folder] = true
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
		blind := m.running[f] && !m.c.Facts().PluginHealthy(f)
		m.c.Publish(facts.SetBusy(facts.BusySessions, f, !ready || busy[f] || m.unregistered[f] || blind))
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
		if cv.tr.Activity != Turn && cv.tr.Activity != Waiting {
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
	now := m.c.Now()
	for _, cv := range m.sessions {
		if cv.folder == fc.Key && cv.tr.Activity != Idle {
			cv.tr = gone(cv.tr, now)
			m.save(cv)
		}
	}
	m.endOfDisabled(fc.Key, now)
	delete(m.unregistered, fc.Key)
	delete(m.running, fc.Key)
	delete(m.logs, fc.Key)
	m.processesGone(fc.Key)
	m.judge()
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
			"the removed folder's sessions could not be marked", "folder", r.Short)
		return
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
	m.c.Publish(facts.SetBusy(facts.BusySessions, r.Short, false))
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
		if cv.folder != folder || cv.kind == kindHand {
			continue
		}
		cv.state, cv.endedAt = stateEnded, now
		m.save(cv)
		delete(m.sessions, id)
		m.c.Publish(facts.SetSession(id, nil))
		m.c.Publish(facts.SetReadOthers(id, false))
	}
}
