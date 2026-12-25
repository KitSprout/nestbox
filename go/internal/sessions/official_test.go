package sessions_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/coretest"
	"nestbox/internal/sessions"
)

// official stands in for Claude Code's own list of sessions.
type official struct {
	status map[int]string
	err    error
	asked  int
}

func (o *official) read(context.Context, string, []string) (map[int]string, error) {
	o.asked++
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
		want := 1
		if name == "not listed" {
			want = 0
		}
		if n := len(w.Logs.Find("", "sessions.statuses", "", "")); n != want {
			t.Errorf("%s: %d log lines, want %d", name, n, want)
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
