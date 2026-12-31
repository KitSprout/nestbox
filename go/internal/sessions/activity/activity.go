// Package activity holds the rules that turn a session's hook signals into
// what it is doing. A session is busy while it is in a turn, waiting for the
// user's answer, or has background work; the rules that need more than the
// signals (the process gone, no signals at all, a warden restart) are those of
// the module sessions.
package activity

import (
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"time"

	"nestbox/internal/core/question"
	"nestbox/internal/core/turns"
)

// What a session does.
const (
	Idle       = "idle"
	Working    = "working"    // in a turn
	Waiting    = "waiting"    // a turn waiting for the user's answer: still busy, never timed out
	Background = "background" // its turn ended, its background work goes on
	Unknown    = "unknown"    // not yet judged after a warden start
)

// Known says whether nestbox has a word for what a session does; "" is one that was not
// judged yet.
func Known(activity string) bool {
	return activity == "" || activity == Idle || activity == Unknown || BusyActivity(activity)
}

// BusyActivity tells whether an activity is work in progress (a turn, a
// wait for the user's answer, background work; an open session waiting
// for input is not).
func BusyActivity(activity string) bool {
	return activity == Working || activity == Waiting || activity == Background
}

// task is one piece of background work, by its id: whether the newest
// signal about it says it runs, and that signal's time. A task that ended
// is remembered for a while, so a start that arrives after its stop (the
// start spooled, the stop direct) does not bring it back.
type task struct {
	Running bool      `json:"running"`
	At      time.Time `json:"at"`
}

// Track is what the module keeps of one session's activity.
type Track struct {
	Activity     string
	Since        time.Time       // when Activity last changed
	LastSignal   string          // the newest hook signal taken, by its hook's start
	LastSignalAt time.Time       // its hook's start: the turn timeout's clock, any signal moves it
	Tasks        map[string]task // background work by id
	// Turns counts the prompts the user sent (a scheduled prompt is not
	// one); FirstTurnAt is the first one's time.
	Turns       int
	FirstTurnAt time.Time
	// HandPID is the process of a session opened by hand, whose end
	// without a signal is seen by its absence.
	HandPID int `json:",omitempty"`
	// HandRun names that process's start (proc.Info.Run), known for a session
	// nestbox claude opened: another process given the same id later is not
	// it.
	// HandClaude is the Claude Code version it runs.
	HandRun    string `json:",omitempty"`
	HandClaude string `json:",omitempty"`
	// Context is the latest context size read from the transcript; the
	// read was made for the turn that began at ContextFor, so a turn's end
	// is read once.
	Context    *ContextRecord
	ContextFor time.Time
	// ActivityAt is the hook start of the newest signal that decides the
	// activity (changing it or not): an older one of that kind no longer
	// does (a signal that never decides it, a subagent's stop
	// say, does not hide one that does).
	ActivityAt time.Time
	// ActivityBy is that signal's event (a session idle by a Stop
	// counts as idle only once its transcript copy shows the turn's
	// result; a Stop another hook blocks goes on with the same turn).
	ActivityBy string
	// PromptAt is the hook start of the newest UserPromptSubmit (the bridge
	// transcript's guard, which looks for that turn's own start record).
	PromptAt time.Time
	// RunEndedAt is when the service run the session last ran in was
	// known to have ended, while it has not signalled or run since; zero
	// while that run lasts.
	RunEndedAt time.Time `json:",omitzero"`
	// AtStop says that a session that ended was open until its service stopped, the last
	// one that ran under its account.
	AtStop bool `json:",omitempty"`
	// BackendGone says that a session that ended does not come back, since the backend has it
	// no more.
	BackendGone bool `json:",omitempty"`
	// Box is how far nestbox's own question to the user is in this session;
	// "" when there is none. It outlasts a stop and start of the service, as
	// the box does.
	Box string `json:",omitempty"`
	// SaidAt is when the user last sent a prompt, AnsweredAt when they last
	// answered a question or a permission prompt, or closed one.
	SaidAt     time.Time `json:",omitzero"`
	AnsweredAt time.Time `json:",omitzero"`
	// HeardAt is the newest prompt but nestbox's own line, which came at
	// LineAt.
	HeardAt time.Time `json:",omitzero"`
	LineAt  time.Time `json:",omitzero"`
	// Ran are its newest turns, whoever began them, with how each ended.
	Ran turns.List `json:",omitempty"`
	// Named is what became of the titles that hooks' answers gave.
	Named Named `json:",omitzero"`
	// Mode is the permission mode the newest hook that names one gave.
	Mode string `json:",omitempty"`
}

// Named follows the titles that a hook's answer gave the session. Claude Code writes one
// into the transcript when the hook has ended, so one that the user gave meanwhile stands
// before it and is written over.
type Named struct {
	// Ours is the title that nestbox made for the first prompt.
	Ours string `json:",omitempty"`
	// Gave is the title that an answer gave last, until it was found in the transcript In;
	// From is where that ended when the hook read it.
	Gave string `json:",omitempty"`
	In   string `json:",omitempty"`
	From int64  `json:",omitempty"`
	// Back is the user's title that was written over: every hook that can name the session
	// gives it back until it stands again. Over is the title that stands over it.
	Back string `json:",omitempty"`
	Over string `json:",omitempty"`
}

// How far nestbox's own question is.
const (
	boxAsked    = "asked"    // its line started a turn; no box yet
	BoxShown    = "shown"    // the box stands
	BoxAnswered = "answered" // just answered: an empty prompt that follows is Claude Code's
)

// Running lists the ids of the background work that runs, sorted.
func (s Track) Running() []string {
	var out []string
	for id, t := range s.Tasks {
		if t.Running {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// bgTask is one entry of background_tasks in Stop's input (the
// running background work with its id, type and status).
type bgTask struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Status string `json:"status"`
}

// HookSignal is one hook signal as activity reads it.
type HookSignal struct {
	Event            string
	At               time.Time // when its hook started
	Source           string    // SessionStart's source
	Reason           string    // SessionEnd's reason
	ToolName         string    // PreToolUse's tool
	NotificationType string
	Error            string // StopFailure's error type
	AgentID          string // SubagentStart's and SubagentStop's subagent
	Prompt           string // UserPromptSubmit's message
	SessionID        string // the local session id, which changes on /clear
	Transcript       string // the transcript's path
	Mode             string // the session's permission mode
	// Tasks is the input's background_tasks; Listed tells whether the input
	// carried that field at all (an empty list says nothing runs, a missing
	// one says nothing).
	Tasks  []bgTask
	Listed bool
}

// ReadSignal reads the fields of a hook's input that activity uses. A field
// of another type, or an input that is not a JSON object, is left empty.
func ReadSignal(event string, at time.Time, input json.RawMessage) HookSignal {
	s := HookSignal{Event: event, At: at}
	var f struct {
		Source           any             `json:"source"`
		Reason           any             `json:"reason"`
		ToolName         any             `json:"tool_name"`
		NotificationType any             `json:"notification_type"`
		Error            any             `json:"error"`
		AgentID          any             `json:"agent_id"`
		Prompt           any             `json:"prompt"`
		SessionID        any             `json:"session_id"`
		Transcript       any             `json:"transcript_path"`
		Mode             any             `json:"permission_mode"`
		Tasks            json.RawMessage `json:"background_tasks"`
	}
	if len(input) == 0 || json.Unmarshal(input, &f) != nil {
		return s
	}
	str := func(v any) string { t, _ := v.(string); return t }
	s.Source, s.Reason, s.ToolName = str(f.Source), str(f.Reason), str(f.ToolName)
	s.NotificationType, s.Error, s.AgentID = str(f.NotificationType), str(f.Error), str(f.AgentID)
	s.Prompt, s.SessionID, s.Transcript, s.Mode = str(f.Prompt), str(f.SessionID), str(f.Transcript), str(f.Mode)
	var raw []json.RawMessage
	if len(f.Tasks) > 0 && json.Unmarshal(f.Tasks, &raw) == nil && string(f.Tasks) != "null" {
		s.Listed = true
		for _, r := range raw {
			var o map[string]any
			if json.Unmarshal(r, &o) != nil {
				continue
			}
			if t := (bgTask{ID: str(o["id"]), Type: str(o["type"]), Status: str(o["status"])}); t.ID != "" {
				s.Tasks = append(s.Tasks, t)
			}
		}
	}
	return s
}

// listCap is the most background_tasks entries a spooled signal keeps
// (a hook input may carry a cut list): a list that long may have left
// running work out, so it ends none.
const listCap = 64

// maxEnded bounds the ended tasks a session remembers (oldest dropped).
const maxEnded = 32

// waitingTools are the tools whose call waits for the user's answer
// (the official hooks reference).
var waitingTools = map[string]bool{"AskUserQuestion": true, "ExitPlanMode": true}

// waitingNotifications are the Notification types of a turn waiting for an
// answer.
var waitingNotifications = map[string]bool{"permission_prompt": true, "elicitation_dialog": true}

// waitEndNotifications are the Notification types that end a wait for the
// user's answer: the turn goes on.
var waitEndNotifications = map[string]bool{"elicitation_complete": true, "elicitation_response": true}

// Apply applies one signal of the session (the busy-and-idle signal table) and
// returns the session after it; s is not changed.
//
//   - SessionStart: registered, idle (startup, resume, clear), but waiting
//     again when it resumes with nestbox's question open. One whose
//     source is compact can come in the middle of a turn (a compaction),
//     so it is only a signal (busy longer, never shorter).
//   - UserPromptSubmit: a turn.
//   - PreToolUse: a turn; AskUserQuestion and ExitPlanMode wait for the
//     answer. PostToolUse, which comes for AskUserQuestion alone, ends that.
//   - Notification permission_prompt, elicitation_dialog: waiting;
//     elicitation_complete, elicitation_response: the wait ends, the turn
//     goes on; idle_prompt: the turn is over, but
//     not a wait for an answer (it counts as in progress however long
//     it waits; an interrupted wait ends
//     by the transcript copy, EndTurn); other types are only a signal.
//   - Stop, StopFailure and Interrupt: the turn is over (StopFailure is idle;
//     with background work counted it is background, as after Stop).
//   - SubagentStart: background work (its input does not say whether it
//     runs in the background: busy longer, never shorter); SubagentStop
//     ends it; Stop's background_tasks tells which work runs at its time,
//     and ends what it does not list (a background shell has no stop hook);
//     SubagentStop's list adds what runs beside it (it lists itself as
//     running) and ends nothing.
//   - SessionEnd: the session ended (its process ends): idle, no
//     work; with reason clear or resume it goes on, only a signal.
//   - PostModelSwitch, ConfigChange and the rest: only a signal.
//
// The hooks run asynchronously and spooled copies come late, so a signal
// that decides the activity changes it only when no newer such signal was
// taken (ActivityAt, by their hooks' start); the signals that never decide
// it (a subagent's start or stop, PostModelSwitch, ConfigChange, another
// Notification type, SessionStart compact, SessionEnd clear or resume)
// neither change nor guard it. What a signal says of background work,
// which each task orders by its own time, always counts. Every signal
// taken restarts the turn timeout's clock (LastSignalAt, the newest of any
// kind). A session not in a turn is background exactly while some
// work runs, idle otherwise.
func Apply(s Track, sig HookSignal, now time.Time) Track {
	at := sig.At
	if at.IsZero() {
		at = now
	}
	s.Tasks = maps.Clone(s.Tasks)
	if s.Activity == "" {
		s.Activity = Idle
	}
	s.tasksFrom(sig, at)
	if !at.Before(s.LastSignalAt) {
		s.LastSignal, s.LastSignalAt = sig.Event, at
	}
	if sig.Event == "UserPromptSubmit" && at.After(s.PromptAt) {
		if !question.Own(sig.Prompt) {
			s.HeardAt = at
		} else {
			if s.HeardAt.IsZero() && !s.PromptAt.Equal(s.LineAt) {
				s.HeardAt = s.PromptAt // kept by a version that had no HeardAt
			}
			s.LineAt = at
		}
		s.PromptAt = at
	}
	when := at
	if sig.Event == "Interrupt" && s.LineAt.Equal(s.PromptAt) {
		when = turns.Interrupts(at, s.LineAt)
	}
	s.Ran = s.Ran.Hook(sig.Event, when, sig.Error, sig.AgentID == "", s.PromptAt)
	switch {
	case sig.Event == "SessionEnd" && sig.Reason != "clear" && sig.Reason != "resume",
		sig.Event == "SessionStart" && sig.Source != "compact": // where the end of its process was not heard
		s.Ran = s.Ran.Leaves(at, s.Activity == Waiting)
	case sig.Event == "Notification" && sig.NotificationType == "idle_prompt" && s.Activity != Waiting:
		s.Ran = s.Ran.Ends(at, turns.Recorded, "", time.Time{})
	}
	if sig.Mode != "" {
		s.Mode = sig.Mode
	}
	if s.decides(sig) && !at.Before(s.ActivityAt) {
		if s.answers(sig) {
			s.AnsweredAt = at
		}
		s.box(sig)
		s.ActivityAt, s.ActivityBy = at, sig.Event
		switch sig.Event {
		case "SessionStart":
			switch {
			case s.Box == BoxShown:
				s.set(Waiting, at)
			case sig.Source != "compact":
				s.set(Idle, at)
			}
		case "UserPromptSubmit":
			s.set(Working, at)
		case "PreToolUse":
			if waitingTools[sig.ToolName] {
				s.set(Waiting, at)
			} else {
				s.set(Working, at)
			}
		case "PostToolUse":
			s.set(Working, at)
		case "Notification":
			switch {
			case waitingNotifications[sig.NotificationType]:
				s.set(Waiting, at)
			case waitEndNotifications[sig.NotificationType] && s.Activity == Waiting:
				s.set(Working, at)
			case sig.NotificationType == "idle_prompt" && s.Activity != Waiting:
				s.set(Idle, at)
			}
		case "Stop", "StopFailure", "Interrupt":
			s.set(Idle, at)
		case "SessionEnd":
			if sig.Reason != "clear" && sig.Reason != "resume" {
				s.Tasks = nil
				s.set(Idle, at)
			}
		}
	}
	s.settle(at)
	s.prune()
	return s
}

// answers tells whether sig is what follows the user's answer to what the
// session waited for: a question's end, or the next signal of the turn after a
// permission prompt. The tool call of a question is not: it runs again just
// before the answer when the service was restarted meanwhile.
func (s Track) answers(sig HookSignal) bool {
	switch sig.Event {
	case "PostToolUse":
		return true
	case "PreToolUse":
		// A subagent's call beside the question answers nothing.
		return s.Activity == Waiting && !waitingTools[sig.ToolName] && sig.AgentID == ""
	case "Stop", "StopFailure", "Interrupt":
		return s.Activity == Waiting
	case "Notification":
		return s.Activity == Waiting && waitEndNotifications[sig.NotificationType]
	}
	return false
}

// box follows nestbox's own question: its line starts it in a session that is
// not in a turn, the box shows it, and the first answer, the turn's end or a
// prompt ends it.
func (s *Track) box(sig HookSignal) {
	switch sig.Event {
	case "UserPromptSubmit":
		kind, _, _ := question.Of(sig.Prompt)
		if s.Box = ""; kind == question.Asks && s.Activity != Working {
			s.Box = boxAsked
		}
	case "PreToolUse", "Notification":
		if s.Box == boxAsked && (sig.ToolName == question.Tool || sig.NotificationType == "permission_prompt") {
			s.Box = BoxShown
		}
	case "PostToolUse":
		if s.Box != "" {
			s.Box = BoxAnswered
		}
	case "SessionStart":
		if sig.Source != "resume" {
			s.Box = ""
		}
	case "SessionEnd":
	default:
		s.Box = ""
	}
}

// BoxStands tells whether the session waits for the answer to nestbox's own
// question and nothing else: it holds up no restart and no update.
func (s Track) BoxStands() bool { return s.Box == BoxShown && s.Activity == Waiting }

// Prompted is when the newest prompt came that is not nestbox's own line.
func (s Track) Prompted() time.Time {
	if s.HeardAt.IsZero() && !s.PromptAt.Equal(s.LineAt) {
		return s.PromptAt
	}
	return s.HeardAt
}

// SignalTime is when a signal's hook started, else fallback.
func SignalTime(sig HookSignal, fallback time.Time) time.Time {
	if sig.At.IsZero() {
		return fallback
	}
	return sig.At
}

// CountTurn counts a prompt the user sent at at.
func (s *Track) CountTurn(at time.Time) {
	s.Turns++
	if s.FirstTurnAt.IsZero() {
		s.FirstTurnAt = at
	}
}

// decides tells whether sig is one of the signals that decide the activity
// (Apply): a turn's start or tool call, a wait, its end. idle_prompt does not
// decide a wait (Apply).
func (s Track) decides(sig HookSignal) bool {
	switch sig.Event {
	case "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop", "StopFailure", "Interrupt":
		return true
	case "SessionStart":
		return sig.Source != "compact"
	case "SessionEnd":
		return sig.Reason != "clear" && sig.Reason != "resume"
	case "Notification":
		return waitingNotifications[sig.NotificationType] || waitEndNotifications[sig.NotificationType] && s.Activity == Waiting ||
			sig.NotificationType == "idle_prompt" && s.Activity != Waiting
	}
	return false
}

// tasksFrom applies what sig says of background work at its time at.
func (s *Track) tasksFrom(sig HookSignal, at time.Time) {
	mark := func(id string, running bool) {
		if id == "" {
			return
		}
		if old, ok := s.Tasks[id]; ok && old.At.After(at) {
			return // a newer signal decided it
		}
		if s.Tasks == nil {
			s.Tasks = map[string]task{}
		}
		s.Tasks[id] = task{Running: running, At: at}
	}
	switch sig.Event {
	case "SubagentStart":
		mark(sig.AgentID, true)
	case "SubagentStop":
		mark(sig.AgentID, false)
		for _, t := range sig.Tasks {
			if t.ID != sig.AgentID && runs(t.Status) {
				mark(t.ID, true)
			}
		}
	case "Stop", "StopFailure":
		if !sig.Listed {
			return
		}
		listed := map[string]bool{}
		for _, t := range sig.Tasks {
			listed[t.ID] = true
			mark(t.ID, runs(t.Status))
		}
		if len(sig.Tasks) >= listCap {
			return // perhaps cut: what it left out may run
		}
		for id, t := range s.Tasks {
			if t.Running && !listed[id] {
				mark(id, false)
			}
		}
	}
}

// runs tells whether a background task's status is one of work that runs:
// real runs showed only "running"; a status that says the work is over is not, and
// any other counts as running (busy longer, never shorter; the other
// values are inferred, not seen).
func runs(status string) bool {
	switch status {
	case "completed", "failed", "killed", "stopped", "cancelled", "canceled", "error", "done", "finished":
		return false
	}
	return true
}

// set makes the activity a at time at (Since moves only when it changes).
func (s *Track) set(a string, at time.Time) {
	if s.Activity != a {
		s.Activity, s.Since = a, at
	}
}

// settle keeps a session that is not in a turn background exactly
// while work runs. Since never moves back.
func (s *Track) settle(at time.Time) {
	if at.Before(s.Since) {
		at = s.Since
	}
	switch running := len(s.Running()) > 0; {
	case s.Activity == Idle && running:
		s.set(Background, at)
	case s.Activity == Background && !running:
		s.set(Idle, at)
	}
}

// prune forgets the oldest ended tasks beyond maxEnded.
func (s *Track) prune() {
	var ended []string
	for id, t := range s.Tasks {
		if !t.Running {
			ended = append(ended, id)
		}
	}
	if len(ended) <= maxEnded {
		return
	}
	slices.SortFunc(ended, func(a, b string) int { return s.Tasks[a].At.Compare(s.Tasks[b].At) })
	for _, id := range ended[:len(ended)-maxEnded] {
		delete(s.Tasks, id)
	}
}

// TimedOut tells whether the turn timeout ends the session's turn or
// background work: only a turn or background work, and only when its
// last hook signal of any kind, tool calls included, is turnTimeout old
// or older. Never a turn waiting for an answer: that one stays busy
// until its process ends or a signal comes. A zero turnTimeout ends
// nothing.
func TimedOut(s Track, now time.Time, turnTimeout time.Duration) bool {
	if turnTimeout <= 0 || (s.Activity != Working && s.Activity != Background) {
		return false
	}
	last := s.LastSignalAt
	if s.Since.After(last) {
		last = s.Since
	}
	return !now.Before(last.Add(turnTimeout))
}

// Expire ends what the turn timeout ends at at: the turn and all background
// work.
func Expire(s Track, at time.Time) Track {
	s.Tasks = maps.Clone(s.Tasks)
	for id, t := range s.Tasks {
		if t.Running {
			s.Tasks[id] = task{Running: false, At: at}
		}
	}
	s.set(Idle, at)
	s.prune()
	s.Ran = s.Ran.Ends(at, turns.Silent, "", time.Time{})
	return s
}

// Unfinished ends a turn in which the session's process ended and that the session, which
// runs again, has not gone on with for the turn timeout; one that waits for the user, whose
// box stood over the stop, has not ended however long. next is when that is due.
func Unfinished(s Track, now time.Time, turnTimeout time.Duration) (_ Track, next time.Time, ended bool) {
	last := s.Ran.Newest()
	if turnTimeout <= 0 || !last.Runs() || last.Left.IsZero() || last.Waited {
		return s, time.Time{}, false
	}
	if next = last.Left.Add(turnTimeout); next.After(now) {
		return s, next, false
	}
	s.Ran = s.Ran.Ends(now, turns.Silent, "", time.Time{})
	return s, time.Time{}, true
}

// EndTurn ends a turn or a wait whose end the transcript copy recorded
// (a result record; an interrupted turn or wait fires no hook at all): idle, or background while work runs. Other activities stay.
func EndTurn(s Track, at time.Time) Track {
	if s.Activity == Working {
		s.set(Idle, at)
		s.settle(at)
		s.Ran = s.Ran.Ends(at, turns.Recorded, "", time.Time{})
	}
	return s
}

// Gone is the session whose process ended: idle, its background
// work gone with it.
func Gone(s Track, at time.Time) Track {
	s.Tasks = nil
	s.Ran = s.Ran.Leaves(at, s.Activity == Waiting)
	s.set(Idle, at)
	return s
}

// ContextRecord is the latest context as the session's record keeps it:
// raw, with no window resolved.
type ContextRecord struct {
	Used  int64
	Model string
	At    time.Time
	// TTL is the prompt cache's lifetime last seen in use; 0 unknown.
	TTL time.Duration `json:",omitempty"`
}
