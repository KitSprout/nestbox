package sessions_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core/question"
	"nestbox/internal/coretest"
	"nestbox/internal/sessions"
)

// official stands in for Claude Code's own list of sessions.
type official struct {
	status map[int]string
	err    error
	asked  int
	env    []string
}

func (o *official) read(_ context.Context, _ string, env []string) (map[int]string, error) {
	o.asked++
	o.env = env
	return o.status, o.err
}

func newOfficialWorld(t *testing.T, status map[int]string) (*world, *official) {
	t.Helper()
	o := &official{status: status}
	return newWorldWith(t, coretest.Options{}, "2.1.352", "", nil, nil, sessions.WithStatuses(o.read)), o
}

// Claude Code says itself whether a session is busy; the transcript, whose form
// is its own affair, is not read for it.
func TestAStoppedTurnIsIdleOnceClaudeCodeSaysSo(t *testing.T) {
	t.Parallel()
	w, o := newOfficialWorld(t, map[int]string{700: claudecli.SessionBusy})
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.writeCopy("cse_a", recStart, recUser, recResult)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(12 * time.Second)
	if !w.busy("web") {
		t.Fatal("idle although Claude Code says that the session is busy")
	}
	o.status[700] = claudecli.SessionIdle
	w.Advance(10 * time.Second)
	if w.busy("web") {
		t.Fatal("still busy after Claude Code said that the session is idle")
	}
}

func TestAnInterruptedTurnEndsWhenClaudeCodeSaysThatTheSessionIsIdle(t *testing.T) {
	t.Parallel()
	w, o := newOfficialWorld(t, map[int]string{700: claudecli.SessionWaiting})
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.Advance(20 * time.Second)
	if !w.busy("web") {
		t.Fatal("a session that waits for an answer leaves its folder idle")
	}
	o.status[700] = claudecli.SessionIdle
	w.Advance(6 * time.Second)
	if w.busy("web") {
		t.Fatal("an interrupted turn keeps its folder busy")
	}
}

func TestAProcessWithNoSignalsIsJudgedByClaudeCode(t *testing.T) {
	t.Parallel()
	w, o := newOfficialWorld(t, map[int]string{700: claudecli.SessionBusy})
	w.sessionProc(700, "cse_q", coretest.Start)
	w.Advance(20 * time.Second)
	if !w.busy("web") {
		t.Fatal("a busy process with no signals leaves its folder idle")
	}
	o.status[700] = claudecli.SessionIdle
	w.Advance(6 * time.Second)
	if w.busy("web") {
		t.Fatal("an idle process with no signals keeps its folder busy")
	}
}

// Without the list, or for a session it leaves out, the transcript copy
// decides as before; the log says so once.
func TestWithoutClaudeCodesAnswerTheTranscriptCopyDecides(t *testing.T) {
	t.Parallel()
	for name, o := range map[string]*official{
		"no list":      {err: errors.New("unknown option '--json'")},
		"not listed":   {status: map[int]string{}},
		"no such call": nil,
	} {
		read := func(context.Context, string, []string) (map[int]string, error) { return nil, errors.New("no") }
		if o != nil {
			read = o.read
		}
		w := newWorldWith(t, coretest.Options{}, "2.1.330", "", nil, nil, sessions.WithStatuses(read))
		w.sessionProc(700, "cse_a", coretest.Start)
		w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
		w.writeCopy("cse_a", recStart, recUser)
		w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
		w.Advance(12 * time.Second)
		if !w.busy("web") {
			t.Errorf("%s: idle although the copy shows a turn", name)
		}
		w.writeCopy("cse_a", recStart, recUser, recResult)
		w.Advance(6 * time.Second)
		if w.busy("web") {
			t.Errorf("%s: busy although the copy shows the turn's end", name)
		}
		if n := len(w.Logs.Find("", "sessions.statuses", "", "")); n != 1 {
			t.Errorf("%s: %d log lines, want 1", name, n)
		}
	}
}

// The question costs a process of Claude Code: it is put only where a
// session's state is in doubt, never by the scan's own rhythm.
func TestClaudeCodeIsAskedOnlyWhileASessionIsInDoubt(t *testing.T) {
	t.Parallel()
	w, o := newOfficialWorld(t, map[int]string{700: claudecli.SessionIdle, 701: claudecli.SessionIdle})
	w.Advance(time.Minute)
	if o.asked != 0 {
		t.Fatalf("asked %d times with no session", o.asked)
	}
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	for range 6 {
		w.Advance(5 * time.Second)
		w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "Bash"})
	}
	if o.asked != 0 {
		t.Fatalf("asked %d times during a turn that sends signals", o.asked)
	}
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(time.Minute)
	if w.busy("web") || o.asked != 1 {
		t.Fatalf("busy %v, asked %d times for the end of one turn", w.busy("web"), o.asked)
	}
	w.Advance(5 * time.Minute)
	if o.asked != 1 {
		t.Fatalf("asked %d times while everything is idle", o.asked)
	}
}

// A command that runs for minutes sends no signal meanwhile.
func TestASilentTurnIsAskedAboutLessAndLessOften(t *testing.T) {
	t.Parallel()
	w, o := newOfficialWorld(t, map[int]string{700: claudecli.SessionBusy})
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.Advance(110 * time.Second) // under the turn timeout of these tests
	if !w.busy("web") || o.asked < 4 || o.asked > 7 {
		t.Fatalf("busy %v, asked %d times in 100 seconds of silence, want 4 to 7", w.busy("web"), o.asked)
	}
	before := o.asked
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "Bash"})
	o.status[700] = claudecli.SessionIdle
	w.Advance(12 * time.Second)
	if w.busy("web") || o.asked != before+1 {
		t.Fatalf("after a new signal: busy %v, asked %d times", w.busy("web"), o.asked-before)
	}
}

// A Claude Code that hangs is given up well before the scan's own end, so the
// transcript copy is still read.
func TestAClaudeCodeThatDoesNotAnswerInTimeLeavesItToTheTranscriptCopy(t *testing.T) {
	t.Parallel()
	var w *world
	var given time.Duration
	hang := func(ctx context.Context, _ string, _ []string) (map[int]string, error) {
		if end, ok := ctx.Deadline(); ok {
			given = end.Sub(w.Clock.Now())
		}
		return nil, context.DeadlineExceeded
	}
	w = newWorldWith(t, coretest.Options{}, "2.1.352", "", nil, nil, sessions.WithStatuses(hang))
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.writeCopy("cse_a", recStart, recUser, recResult)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(12 * time.Second)
	if w.busy("web") {
		t.Fatal("busy although the copy shows the turn's end")
	}
	if given <= 0 || given > 5*time.Second {
		t.Fatalf("Claude Code is given %s", given)
	}
}

// A status that a later Claude Code words otherwise must not go unnoticed: the
// copy decides, and the log names the word once.
func TestAStatusNotKnownIsToldOnceAndTheCopyDecides(t *testing.T) {
	t.Parallel()
	w, o := newOfficialWorld(t, map[int]string{700: "resting"})
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.writeCopy("cse_a", recStart, recUser)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(time.Minute)
	if !w.busy("web") {
		t.Fatal("idle although the copy shows a turn")
	}
	if n := len(w.Logs.Find("", "sessions.statuses", "", "")); n != 1 || o.asked < 2 {
		t.Fatalf("%d log lines after %d questions, want 1 after several", n, o.asked)
	}
}

// Each question is a process of Claude Code, so one that gives nothing is put
// less and less often, up to every five minutes.
func TestAQuestionWithoutAnAnswerIsPutLessAndLessOften(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		o    official
		stop bool
	}{
		"no answer":  {official{err: errors.New("no")}, false},
		"not listed": {official{status: map[int]string{}}, true},
	} {
		o := c.o
		w := newWorldWith(t, coretest.Options{}, "2.1.352", "", nil, nil, sessions.WithStatuses(o.read))
		w.sessionProc(700, "cse_a", coretest.Start)
		w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
		walk := 110 * time.Second // under the turn timeout of these tests
		if c.stop {
			w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
			walk = 10 * time.Minute
		}
		w.Advance(walk)
		if o.asked < 3 || o.asked > 10 {
			t.Errorf("%s: asked %d times in %s, want 3 to 10", name, o.asked, walk)
		}
	}
}

func TestAQuestionIsPutAgainOnceClaudeCodeAnswers(t *testing.T) {
	t.Parallel()
	w, o := newOfficialWorld(t, map[int]string{700: claudecli.SessionBusy})
	o.err = errors.New("no")
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.Advance(20 * time.Second)
	o.err = nil
	w.Advance(20 * time.Second)
	o.status[700] = claudecli.SessionIdle
	w.Advance(20 * time.Second)
	if w.busy("web") {
		t.Fatal("still busy after Claude Code answers again")
	}
	if n := len(w.Logs.Find("", "sessions.statuses", "", "")); n != 2 {
		t.Fatalf("%d log lines, want one for the failure and one for its end", n)
	}
}

func TestAProcessWithNoSignalsIsAskedAboutLessAndLessOften(t *testing.T) {
	t.Parallel()
	w, o := newOfficialWorld(t, map[int]string{700: claudecli.SessionIdle})
	w.sessionProc(700, "cse_q", coretest.Start)
	w.Advance(10 * time.Minute)
	if w.busy("web") || o.asked < 10 || o.asked > 25 {
		t.Fatalf("busy %v, asked %d times in 10 minutes, want 10 to 25", w.busy("web"), o.asked)
	}
	o.status[700] = claudecli.SessionBusy
	w.Advance(35 * time.Second)
	if !w.busy("web") {
		t.Fatal("a turn of a process with no signals is not seen")
	}
}

func TestASignalStartsTheQuestionsAboutASilentTurnAnew(t *testing.T) {
	t.Parallel()
	w, o := newOfficialWorld(t, map[int]string{700: claudecli.SessionBusy})
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.Advance(100 * time.Second)
	before := o.asked
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "Bash"})
	w.Advance(31 * time.Second)
	if n := o.asked - before; n < 3 {
		t.Fatalf("asked %d times in 31 seconds after a signal, want 3 or more", n)
	}
}

// Nestbox's own question holds nothing up, so nothing is asked about it.
func TestNothingIsAskedWhileNestboxsOwnQuestionStands(t *testing.T) {
	t.Parallel()
	w, o := newOfficialWorld(t, map[int]string{700: claudecli.SessionWaiting})
	w.sessionProc(700, "cse_a", coretest.Start)
	w.prompt("cse_a", question.Line(2, "k1"))
	w.Signal("web", "cse_a", "Notification", map[string]string{"notification_type": "permission_prompt"})
	w.Advance(time.Minute)
	if w.busy("web") || o.asked != 0 {
		t.Fatalf("busy %v, asked %d times", w.busy("web"), o.asked)
	}
}

func TestClaudeCodeIsAskedWithTheServicesEnvironment(t *testing.T) {
	t.Parallel()
	o := &official{status: map[int]string{700: claudecli.SessionIdle}}
	w := newWorldWith(t, coretest.Options{}, "2.1.352", "", []string{"OWN=1"}, nil, sessions.WithStatuses(o.read))
	w.sessionProc(700, "cse_q", coretest.Start)
	w.Advance(20 * time.Second)
	if !slices.Contains(o.env, "OWN=1") {
		t.Fatalf("asked with %v", o.env)
	}
}
