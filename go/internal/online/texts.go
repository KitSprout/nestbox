package online

import (
	"maps"
	"slices"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/services"
	"nestbox/internal/ipc"
)

// ownPlugin is the name of nestbox's plugin in the lines about its hooks.
const ownPlugin = "nestbox"

// texts gathers, while the debug logs are read for the judgement, which texts of
// Claude Code they hold for the run, so that no line is read for it a second time.
type texts struct {
	// Open are the sessions whose processes run under the service, by the names of
	// their logs, each with when that was first seen.
	Open map[string]time.Time
	Seen claudetext.Matches
	// Begun: the service's log is there from the beginning of the run on.
	Begun bool
	// Sessions is how many of Open have a log and are old enough to have written what
	// a session does. Session is when the newest of them began, and Unstreamed when the
	// newest did whose log, whole since then, does not say that its stream is connected.
	Sessions            int
	Session, Unstreamed time.Time
}

// begins takes that the service's log is there from the beginning of the run on.
func (t *texts) begins() {
	if t != nil {
		t.Begun = true
	}
}

// ofService takes a line of the service's log.
func (t *texts) ofService(l claudetext.DebugLine, said any) {
	if t == nil {
		return
	}
	if said == nil {
		said = l.OfProcesses()
	}
	t.Seen.Add("debug_line", l.At)
	t.Seen.Add(claudetext.ServiceText(said), l.At)
}

// ofSession takes a line of a session's log.
func (t *texts) ofSession(l claudetext.DebugLine, said any) {
	if t == nil {
		return
	}
	t.Seen.Add("debug_line", l.At)
	t.Seen.Add(claudetext.SessionText(said), l.At)
	if said == nil {
		if _, ok := l.HookEnd(ownPlugin); ok {
			t.Seen.Add("hook_ended", l.At)
		}
	}
}

// beginning is how long after the start of what writes a log its first line comes at
// most; one that begins later was emptied since.
const beginning = time.Minute

// session takes the log of a session, whole when all of it was read; reaches when it
// holds lines of before the run. first is its first line of the run, streamed whether
// its stream was connected since.
func (t *texts) session(name string, first, now time.Time, whole, reaches, streamed bool) {
	if t == nil {
		return
	}
	t.Seen.Add("session_log_name", now)
	seen, open := t.Open[name]
	if !open || first.IsZero() || now.Sub(first) < youngProcessAge {
		return
	}
	t.Sessions++
	t.Session = later(t.Session, first)
	if (reaches || whole && first.Sub(seen).Abs() <= beginning) && !streamed {
		t.Unstreamed = later(t.Unstreamed, first)
	}
}

// sessionsRun takes which processes of sessions run under a folder's service. A session
// whose process has ended without a word stays open for the other modules.
func (m *Module) sessionsRun(data any) {
	p, ok := data.(core.SessionProcesses)
	if !ok {
		return
	}
	s, now := m.state(p.Folder), map[string]time.Time{}
	s.unnamed = false
	for _, id := range p.Running {
		name := claudetext.SessionLogName(id)
		if !claudetext.IsSessionLog(name) {
			s.unnamed = true
			continue // not known by its id yet
		}
		if now[name] = s.sessions[name]; now[name].IsZero() {
			now[name] = m.c.Now()
		}
	}
	s.sessions = now
}

// tellTexts tells which texts the run holds, and which are due. whole: the output is
// kept from its beginning.
func (m *Module) tellTexts(folder string, in inputs, j judgement, lines []claudetext.StatusLine, whole bool, t *texts) {
	out := services.Texts{Version: m.c.Facts().ClaudeVersion(ipc.Folder(folder)), Seen: t.Seen,
		Online: j.State == StateOnline && !j.Limited && in.Probe == probeOK, Due: map[string]time.Time{}}
	if out.Version == "" {
		return
	}
	for _, l := range lines {
		t.Seen.Add(l.Pattern(), in.Now)
	}
	due := func(is bool, since time.Time, names ...string) {
		for _, name := range names {
			if is {
				out.Due[name] = since
			}
		}
	}
	atStart := func(is bool, since time.Time, names ...string) {
		due(is, since, slices.DeleteFunc(names, func(name string) bool { return !t.Seen[name].IsZero() })...)
	}
	if s := m.state(folder); s.takenUp != s.pid { // else it is not known when the run began, nor what it wrote then
		atStart(t.Begun, in.Started, "debug_line", "bridge_registered", "bridge_watch")
		atStart(t.Begun && t.Sessions > 0, t.Session, "transcript_copy_named")
		atStart(whole, in.Started, "status_connected")
		due(!t.Unstreamed.IsZero(), t.Unstreamed, "stream_connected")
	}
	due(in.Debug.Written && len(t.Open) > 0, in.Now, "session_log_name")
	due(t.Sessions > 0, in.Now, "session_heartbeat_sent")
	m.c.Notify(services.NotifyTexts, out)
}

// textsFor is what gathers the texts of a look at the folder's service.
func (m *Module) textsFor(folder string) *texts {
	return &texts{Open: maps.Clone(m.state(folder).sessions), Seen: claudetext.Matches{}}
}
