package claudetext

import (
	"strconv"
	"strings"
	"time"

	"nestbox/internal/pattern"
)

// DebugLine is one stamped line of a debug log of Claude Code:
// "<ISO time> [<LEVEL>] <message>". What it says is asked with its methods,
// each for one kind of log. All of them look at the logger's own message: the
// same words elsewhere in a line (a hook's output echoed in a session's log,
// say) never count, but where a method says so.
type DebugLine struct {
	At    time.Time
	Level string // "DEBUG", "ERROR"
	Msg   string
}

// ParseDebugLine splits a stamped line; ok is false for anything else, such as
// the continuation of an entry.
func ParseDebugLine(s string) (l DebugLine, ok bool) {
	tok, rest, ok := strings.Cut(s, " ")
	if !ok || len(tok) < 20 || tok[4] != '-' || tok[10] != 'T' {
		return DebugLine{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, tok)
	if err != nil || len(rest) < 3 || rest[0] != '[' {
		return DebugLine{}, false
	}
	end := strings.Index(rest, "] ")
	if end < 2 {
		return DebugLine{}, false
	}
	for _, c := range rest[1:end] {
		if c < 'A' || c > 'Z' {
			return DebugLine{}, false
		}
	}
	return DebugLine{At: at, Level: rest[1:end], Msg: rest[end+2:]}, true
}

// The parts of Claude Code that write the lines nestbox reads, as they name
// themselves at the beginning of a message.
const (
	loggerService = "[bridge:"
	loggerSession = "CCRClient: "
	loggerStream  = "SSETransport: "
	loggerPrint   = "[print.ts] "
)

// LevelError is the level of a line that tells an error.
const LevelError = "ERROR"

// ErrorLead begins the text of an error in a message and in a service's output.
const ErrorLead = "Error: "

func (l DebugLine) says(pattern string) bool { return strings.HasPrefix(l.Msg, pattern) }

// Text is the message, and of an error written in quotes its first line alone,
// without the stack and the "Error: " before it.
func (l DebugLine) Text() string {
	rest, quoted := strings.CutPrefix(l.Msg, `"`)
	if !quoted {
		return l.Msg
	}
	msg, _, stack := strings.Cut(rest, `\n`)
	if !stack {
		msg = strings.TrimSuffix(msg, `"`)
	}
	bare := msg
	for {
		next, ok := strings.CutPrefix(bare, ErrorLead)
		if !ok {
			break
		}
		bare = next
	}
	if strings.TrimSpace(bare) != "" {
		return bare
	}
	return msg
}

// Line patterns of a service's debug log (2.1.323 to 2.1.328, real runs).
const (
	patRegistered    = "[bridge:init] Registered, server environmentId="
	patServiceFailed = "[bridge:heartbeat] Failed"
	// The service's request for a session's heartbeat, answered:
	// "[bridge:api] POST .../work/<id>/heartbeat -> 200 lease_extended=true" (2.1.352).
	patServicePost     = "[bridge:api] POST "
	patServiceAnswered = "/heartbeat -> 200"
	patAuthFailed      = "Poll: Authentication failed (401)"
	// patWatch: the service's connection to the backend changing state,
	// "[bridge:watch] connected -> backoff after network" (2.1.345).
	patWatch = "[bridge:watch] "
)

// What a service's debug log says of its connection (OfConnection), and a
// session's of its own (InSession).
type (
	// Registered: the service registered with the backend, as the environment Env.
	Registered struct{ Env string }
	// HeartbeatFailed: a heartbeat of the service, or of the session, failed.
	HeartbeatFailed struct{}
	// HeartbeatAnswered: a heartbeat of the service went through.
	HeartbeatAnswered struct{}
	// LoginRefused: the backend refused the login.
	LoginRefused struct{}
	// Watch: the service's connection changed its state.
	Watch struct{ From, To string }
	// NeedsPerson: a cause only a person can clear; Reason is one of the Need codes.
	NeedsPerson struct{ Reason string }
)

const watchConnected = "connected"

// Left says that the connection was there before the change.
func (w Watch) Left() bool { return w.From == watchConnected }

// Back says that the connection is there after the change.
func (w Watch) Back() bool { return strings.HasPrefix(w.To, watchConnected) }

// OfConnection is what a line of a service's debug log says of the service's
// own connection: Registered, HeartbeatFailed, HeartbeatAnswered, LoginRefused, Watch
// or NeedsPerson; nil when nothing.
func (l DebugLine) OfConnection() any {
	switch {
	case l.says(patRegistered):
		id := strings.TrimPrefix(l.Msg, patRegistered)
		if i := strings.IndexAny(id, " ,"); i >= 0 {
			id = id[:i]
		}
		return Registered{Env: id}
	case l.says(patServiceFailed):
		return HeartbeatFailed{}
	case l.says(patServicePost) && strings.Contains(l.Msg, patServiceAnswered):
		return HeartbeatAnswered{}
	case l.says(patAuthFailed):
		return LoginRefused{}
	case l.says(patWatch):
		if from, to, ok := strings.Cut(strings.TrimPrefix(l.Msg, patWatch), " -> "); ok {
			return Watch{From: from, To: to}
		}
		return nil
	}
	if r := reasonOfMessage(l.Msg); r != "" {
		return NeedsPerson{Reason: r}
	}
	return nil
}

// ProcessExited is what a service says of a session's process that ended with an
// error.
const ProcessExited = "Process exited with error"

// Lines of a service's debug log about the processes of its sessions (up to
// 2.1.345, real runs).
const (
	patTranscriptLog = "[bridge:session] Transcript log: "
	patAtCapacity    = "[bridge:work] At capacity ("
	patSpawnError    = "spawn error: "
	patNoFolder      = "Bridge session failed: working folder not found"
	patProcessExited = "Bridge session failed: " + ProcessExited
	// patExitStatus begins the service's line for a session process that
	// ended: "[bridge:session] sessionId=... workId=<id> exited
	// status=<status> duration=<d>". It comes just before the line above
	// and is the only one of the two that names the session.
	patExitStatus = "[bridge:session] "
	exitWorkID    = " workId="
	exitStatus    = " exited status="
	exitDuration  = " duration="
)

// What a service's debug log says of its sessions' processes (OfProcesses).
type (
	// CopyNamed: the transcript copy that a session's process was given.
	CopyNamed struct{ Path string }
	// AtCapacity: a session could not open since the service is full.
	AtCapacity struct{}
	// CannotStart: a session's process did not start, or, when Exited, ended
	// with an error, which a session at work writes as well.
	CannotStart struct{ Exited bool }
	// ProcessEnded: the process of a session ended, after it ran for Ran (0
	// when the line does not say).
	ProcessEnded struct {
		Session string
		Ran     time.Duration
	}
)

// OfProcesses is what a line of a service's debug log says of the processes of
// its sessions: CopyNamed, AtCapacity, CannotStart or ProcessEnded; nil when
// nothing. The texts of CannotStart count anywhere in the message, since the
// service writes them in quotes too.
func (l DebugLine) OfProcesses() any {
	switch {
	case l.says(patTranscriptLog):
		return CopyNamed{Path: strings.TrimSpace(strings.TrimPrefix(l.Msg, patTranscriptLog))}
	case l.says(patAtCapacity):
		return AtCapacity{}
	case strings.Contains(l.Msg, patProcessExited):
		return CannotStart{Exited: true}
	case strings.Contains(l.Msg, patSpawnError), strings.Contains(l.Msg, patNoFolder):
		return CannotStart{}
	case l.says(patExitStatus):
		if e, ok := processEnded(l.Msg); ok {
			return e
		}
	}
	return nil
}

func processEnded(msg string) (ProcessEnded, bool) {
	_, rest, ok := strings.Cut(msg, exitWorkID)
	if !ok {
		return ProcessEnded{}, false
	}
	id, rest, ok := strings.Cut(rest, exitStatus)
	if !ok || id == "" || strings.ContainsAny(id, " /") {
		return ProcessEnded{}, false
	}
	e := ProcessEnded{Session: id}
	if _, d, ok := strings.Cut(rest, exitDuration); ok {
		// A duration over a minute has its parts apart ("6h 28m 37s"):
		// the parts are read up to the first word that is none.
		var parts []string
		for _, w := range strings.Fields(d) {
			if _, err := time.ParseDuration(w); err != nil {
				break
			}
			parts = append(parts, w)
		}
		if dur, err := time.ParseDuration(strings.Join(parts, "")); err == nil && dur >= 0 {
			e.Ran = dur
		}
	}
	return e, true
}

// Line patterns of a session's own debug log (2.1.323 to 2.1.345, real runs).
const (
	patHeartbeat   = "CCRClient: Heartbeat sent"
	patHeartFailed = "CCRClient: Heartbeat failed"
	patNoResponse  = "SSETransport: No response within"
	patConnError   = "SSETransport: Connection error"
	patStreamUp    = "SSETransport: Connected"

	patArchived      = "[print.ts] end_session received, reason=archived"
	patArchivedStale = "[print.ts] stale 'archived' end_session ignored"
	patEpoch         = "CCRClient: Epoch mismatch (409, reason="
	patEpochArchived = "CCRClient: Epoch mismatch (409, reason=session_not_active)"
	// patGone follows the logger's name and how many requests were answered so (2.1.353).
	patGone = " consecutive 404s — session gone, exiting"
)

// What a session's own debug log says (InSession), beside HeartbeatFailed.
type (
	// HeartbeatSent: a heartbeat of the session went out.
	HeartbeatSent struct{}
	// StreamConnected: the session's stream from the backend is there.
	StreamConnected struct{}
	// StreamFailed: that stream failed, or said nothing for too long.
	StreamFailed struct{}
	// ArchiveEnd: the session was told to end since it is archived; Stale when
	// it passed that over as out of date.
	ArchiveEnd struct{ Stale bool }
	// Refused: the backend refused the session's process; Archived when since
	// the session is archived.
	Refused struct{ Archived bool }
	// NoSession: the session's process exits, since the backend has the session no more.
	NoSession struct{}
)

// InSession is what a line of a session's own debug log says: HeartbeatSent,
// HeartbeatFailed, StreamConnected, StreamFailed, ArchiveEnd, Refused or NoSession;
// nil when nothing. The end of a hook is asked with HookEnd.
func (l DebugLine) InSession() any {
	switch {
	case l.says(patHeartbeat):
		return HeartbeatSent{}
	case l.says(patHeartFailed):
		return HeartbeatFailed{}
	case l.says(patStreamUp):
		return StreamConnected{}
	case l.says(patNoResponse), l.says(patConnError):
		return StreamFailed{}
	case l.says(patArchived):
		return ArchiveEnd{}
	case l.says(patArchivedStale):
		return ArchiveEnd{Stale: true}
	case l.says(patEpoch):
		return Refused{Archived: l.says(patEpochArchived)}
	case l.saysGone():
		return NoSession{}
	}
	return nil
}

// saysGone tells the line that the backend has the session no more. Those of a login that
// failed begin and end alike and say nothing of the session.
func (l DebugLine) saysGone() bool {
	rest, ok := strings.CutPrefix(l.Msg, loggerSession)
	text := strings.TrimLeft(rest, "0123456789")
	return ok && text != rest && strings.HasPrefix(text, patGone)
}

// A hook's line in a session's debug log: "Hooks: <event>[:<value>] [command
// hook] (plugin <name>@inline) <ending>" (2.1.328).
const (
	hooksPrefix  = "Hooks: "
	commandHook  = "[command hook"
	inlinePlugin = "@inline) "
	commandStart = " ["
	endFinished  = "finished with status "
	endCompleted = "completed with status "
	endTimedOut  = "timed out after "
	endNoStart   = "failed to start"
)

// The second form of a hook's end, which names no plugin:
// "<event>[:<value>] [command hook N] completed with status S", or
// "[command hook]" when the event has one hook only (2.1.345). A plugin loaded
// through CLAUDE_CODE_PLUGIN_DIRS is the first hook of each of its events (the
// first form names it as command hook 1), so only hook 1, or the only hook, is
// taken as the plugin's. The second hook that nestbox has for the tool that confirms
// a change is so not seen in this form.
var secondFormHooks = []string{" " + commandHook + " 1] ", " " + commandHook + "] "}

// hookFailed is what stands in the line that Claude Code writes, beside those, of each hook that
// ended with another status than 0: "Hook <event>[:<value>] (<event>) error: status code S"
// (2.1.358). It names no program; one that wakes its session ends so.
const hookFailed = ") error: status code "

// OfHook says that the line tells of a hook's end with a status that is not 0.
func (l DebugLine) OfHook() bool {
	rest, is := strings.CutPrefix(strings.TrimPrefix(l.Msg, `"`), "Hook ")
	event, _, ends := strings.Cut(rest, hookFailed)
	return is && ends && strings.Count(event, " ") == 1
}

// HookEnded is what a line says of a hook of a plugin.
type HookEnded struct {
	Hook   string // the event with its matched value, as the line names it ("SessionStart:startup")
	Event  string // the event alone
	Ending string // "finished with status 1 (27ms)", "timed out after 5000ms (5035ms)"
	// Failed: a status that is not 0, a time-out, or a hook that did not start;
	// "moved to the background" and "cancelled" are no failure.
	Failed bool
}

// HookEnd reads a line of a session's debug log about a hook of the plugin of
// that name, loaded through CLAUDE_CODE_PLUGIN_DIRS. The message must begin with
// "Hooks: " and name the plugin, or, in the second form, begin with the event;
// that form names no plugin, and the event's first hook is taken for this one's.
func (l DebugLine) HookEnd(plugin string) (HookEnded, bool) {
	hook, ending, ok := "", "", false
	if rest, first := strings.CutPrefix(l.Msg, hooksPrefix); first {
		if hook, ending, ok = strings.Cut(rest, "] (plugin "+plugin+inlinePlugin); ok {
			hook, _, _ = strings.Cut(hook, commandStart)
		}
	} else {
		for _, mark := range secondFormHooks {
			if hook, ending, ok = strings.Cut(l.Msg, mark); ok {
				ok = hook != "" && strings.HasPrefix(ending, endCompleted)
				break
			}
		}
	}
	if !ok || strings.ContainsAny(hook, " \t") {
		return HookEnded{}, false
	}
	event, _, _ := strings.Cut(hook, ":")
	ending = strings.TrimSpace(ending)
	return HookEnded{Hook: hook, Event: event, Ending: ending, Failed: failedEnding(ending)}, true
}

// failedEnding tells whether a hook's ending is one that counts as a
// failure.
func failedEnding(ending string) bool {
	switch {
	case strings.HasPrefix(ending, endFinished), strings.HasPrefix(ending, endCompleted):
		rest := strings.TrimPrefix(strings.TrimPrefix(ending, endFinished), endCompleted)
		word, _, _ := strings.Cut(rest, " ")
		n, err := strconv.Atoi(word)
		return err == nil && n != 0
	case strings.HasPrefix(ending, endTimedOut), strings.HasPrefix(ending, endNoStart):
		return true
	}
	return false
}

// SessionLogName is the name of a session's debug log, which lies beside the
// service's; with "*" for the id, the pattern of all of them.
func SessionLogName(id string) string { return "debug-" + id + ".log" }

// sessionLogStart begins the name of the log of a session that the backend knows.
const sessionLogStart = "debug-cse_"

var sessionLog = pattern.Late(`^` + sessionLogStart + `[A-Za-z0-9_]+\.log$`)

// IsSessionLog tells whether a file beside a service's debug log is one of a
// session that the backend knows.
func IsSessionLog(name string) bool { return sessionLog().MatchString(name) }
