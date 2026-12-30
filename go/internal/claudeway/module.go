// Package claudeway is the way into the sessions of Claude Code, as the inbox asks for it
// (core/reach): how a session is asked to begin a turn, what its hooks tell of its turns and
// of the questions in it, and what Claude is given and the user is shown by them. What comes
// in, where and when is the inbox's.
package claudeway

import (
	"context"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudetext"
	"nestbox/internal/claudeway/asking"
	"nestbox/internal/claudeway/waiters"
	"nestbox/internal/claudeway/ways"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/reach"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// Name is the module's name.
const Name = "claudeway"

const (
	// wakeWait is how long a session is without a hook that waits before a line goes to its
	// socket.
	//
	//nestbox:fixed wake_wait
	wakeWait = 30 * time.Second
	// socketLook is how soon a session's socket that is not in its record yet is looked for again.
	socketLook = 3 * time.Second
)

// The capabilities of a version of Claude Code that the way needs.
const (
	capLine     = "session_line"
	capWake     = "session_wake"
	capQuestion = "user_question"
	capRecord   = "session_record"
	capOpens    = "background_session"
)

// The permission modes that count here: in the first a turn stops at each permission question,
// the second asks none, and the third denies every question.
const (
	modeDefault = "default"
	modeBypass  = "bypassPermissions"
	modeDontAsk = "dontAsk"
)

// Option tunes a Module.
type Option func(*Module)

// WithHost replaces how a session is found idle and given a line.
func WithHost(h asking.Host) Option { return func(m *Module) { m.host = h } }

// WithParents replaces how the process above a hook that waits is found.
func WithParents(parentOf func(pid int) int) Option { return func(m *Module) { m.parentOf = parentOf } }

// Module is the way.
type Module struct {
	c        core.Core
	host     asking.Host
	waiters  *waiters.List // the hooks that wait to wake their sessions
	parentOf func(pid int) int
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Name is the module's name.
func (*Module) Name() string { return Name }

// Declare lists what the module declares.
func (*Module) Declare(d *decl.Decl) {
	declareOps(d)
	waiters.Declare(d)
}

// Start registers what the hooks tell and ask.
func (m *Module) Start(c core.Core) error {
	m.c = c
	m.host = m.host.Of(c.Layout().ConfigDir)
	m.waiters = waiters.New(c, m.parentOf, func() { core.Inbox(c).Look() })
	c.Contribute(core.WayPart(m))
	c.Contribute(core.TextPart(m.textPart))
	c.Handle(OpDelivered, m.delivered)
	c.Handle(OpNotice, m.noticeOp)
	c.On(core.OnSignal(decl.HookUserPromptSubmit, core.Act, m.onPrompt))
	c.On(core.OnSignal(decl.HookPostToolUse, core.Act, m.onAnswer))
	c.On(core.OnSignal(decl.HookSessionStart, core.Act, func(s core.Signal) { m.waiters.Begins(s.Session) }))
	for _, ev := range []string{decl.HookPreToolUse, decl.HookNotification} {
		c.On(core.OnSignal(ev, core.Act, m.onBox))
	}
	for _, ev := range []string{decl.HookStop, decl.HookStopFailure, decl.HookInterrupt} {
		c.On(core.OnSignal(ev, core.Act, m.onTurnEnd))
	}
	c.On(core.OnFact(facts.FactSession, core.Act, func(ch facts.Change) {
		if ch.New == nil {
			m.waiters.Forget(ch.Key)
		}
	}))
	return nil
}

// Has says that every folder's service is Claude Code's.
func (*Module) Has(string) bool { return true }

// sessionsRead are Claude Code's own records of the open sessions, by its ids.
type sessionsRead map[string]claudetext.OpenSession

// Read reads them.
func (m *Module) Read(context.Context) (reach.State, error) {
	open := m.host.Open()
	if open == nil {
		open = sessionsRead{}
	}
	return sessionsRead(open), nil
}

// lineTo is what says whether a session takes a line: its folder and mode, and the number
// of one that nestbox opened, which has settings of its own.
type lineTo struct {
	folder string
	own    int
	mode   string
}

// Reading reads the settings files once for all the sessions.
func (m *Module) Reading(state reach.State) func(reach.Session) reach.Here {
	open, _ := state.(sessionsRead)
	takes, closed := map[lineTo]bool{}, map[lineTo]bool{}
	return func(x reach.Session) reach.Here {
		s, mode := x.Record, x.Talk.Mode
		if mode == "" {
			mode = records.StartMode(m.c, s.Folder)
		}
		k := lineTo{s.Folder, x.Own, mode}
		if _, known := takes[k]; !known {
			takes[k] = records.TakesLine(m.c, k.folder, k.own, k.mode)
			closed[k] = records.ClosedOutside(m.c, k.folder, k.own)
		}
		version := m.version(s)
		q := ways.Session{Version: version, Line: m.known(version, capLine), Wake: m.known(version, capWake), Question: m.known(version, capQuestion),
			NoRecord: m.known(version, capRecord).No, Takes: takes[k], Closed: closed[k], DontAsk: mode == modeDontAsk, Signalled: x.Talk.Signalled,
			Waits: ways.Waits{Wake: wakeWait, PassOver: reach.PassOver, Retry: reach.Retry, Socket: socketLook}}
		q.Hook, q.HookGone = m.waiters.In(s.ID)
		here := reach.Here{Grace: wakeWait}
		if s.Active {
			o := open[s.LocalID]
			q.Socket, here.Status = o.Socket, reach.Status(o.Status)
		}
		here.Can = q.Can
		return here
	}
}

// version is the Claude Code version that a session runs: its service's, or its own where
// nestbox opened it.
func (m *Module) version(s records.SessionRecord) string {
	if s.Kind == opened.Kind && s.Claude != "" {
		return s.Claude
	}
	return m.c.Facts().ClaudeVersion(ipc.Folder(s.Folder))
}

func (m *Module) known(version, capability string) ways.Ability {
	f, _ := records.Capability(m.c, version, capability)
	return ways.Ability{No: f.Result == claudecheck.No, Tried: f.Tried}
}

// Closed says that Claude Code's settings keep out of the folder's sessions what comes from
// outside.
func (m *Module) Closed(folder string) bool { return records.ClosedOutside(m.c, folder, 0) }

// Opens says whether the Claude Code in use can open a session for messages.
func (m *Module) Opens() bool { return !m.known(m.c.Facts().ClaudeInUse(), capOpens).No }

// Limited says that a turn failed for a usage limit.
func (*Module) Limited(class string) bool { return claudetext.LimitMet(class) }

// Mode is a permission mode of Claude Code's.
func (m *Module) Mode(folder, word string) reach.Mode {
	if word == "" {
		word = records.StartMode(m.c, folder)
	}
	return reach.Mode{Word: word, Stops: word == modeDefault, Skips: word == modeBypass, Denies: word == modeDontAsk}
}

// Begins says whether a hook waits in the session, or it takes a line.
func (m *Module) Begins(x reach.Session) (now, later bool) {
	s := x.Record
	if records.ClosedOutside(m.c, s.Folder, x.Own) {
		return false, false
	}
	hook, _ := m.waiters.In(s.ID)
	now = hook || records.TakesLine(m.c, s.Folder, x.Own, m.Mode(s.Folder, x.Talk.Mode).Word)
	return now, now || x.Own == 0 && records.TakesLineLater(m.c, s.Folder)
}

// LetsOthersIn says that the setting which lets nestbox's line in is written for the folder's
// service: it lets in other sessions' messages too.
func (m *Module) LetsOthersIn(folder string) bool { return records.TakesLineLater(m.c, folder) }

// Text is a text for a session.
func (*Module) Text(w reach.Words) string { return asking.Text(w) }

// record is the session of the id.
func (m *Module) record(session string) (out records.SessionRecord) {
	_ = m.c.Tx(func(tx *store.Tx) error {
		all, err := records.Sessions(m.c, tx)
		for _, s := range all {
			if s.ID == session {
				out = s
			}
		}
		return err
	})
	return out
}

// sees tells what a session showed of what its version of Claude Code can do.
func (m *Module) sees(session, folder, capability string, there bool) {
	s := m.record(session)
	if s.ID == "" {
		s.Folder = folder
	}
	core.SeeCapability(m.c, core.CapabilitySeen{Version: m.version(s), Capability: capability, Folder: folder, There: there})
	if !there {
		m.c.Log().Info("claudeway.line", "a session did not do what a line of nestbox's asks for", "session", session, "capability", capability)
	}
}

// Missed tells that of a session that did not do what it was asked to.
func (m *Module) Missed(x reach.Missed) {
	what := capLine
	switch {
	case x.NoBox:
		what = capQuestion
	case x.Unseen:
		what = capWake
	}
	m.sees(x.Session, x.Folder, what, false)
}

var says = map[reach.Why]string{
	reach.NoWay:     "no hook of nestbox's waits in its session, and without one its permission mode takes no turn that nestbox begins, or not until its service starts again",
	reach.KeptOut:   "Claude Code's setting crossSessionInbound keeps out what comes from outside, a turn that nestbox begins too",
	reach.PassedBy:  "its session did not take nestbox's last line, or showed no question",
	reach.NoVersion: "its version of Claude Code takes no turn that nestbox begins",
	reach.NoRecord:  "Claude Code's record of its sessions could not be read",
	reach.Denied:    "its session is in the mode dontAsk, which denies the question",
}

// Says is a reason in words.
func (*Module) Says(why reach.Why) string { return says[why] }
