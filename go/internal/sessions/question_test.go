package sessions_test

import (
	"testing"
	"time"

	"nestbox/internal/core/question"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// talk is what the module tells of a session as a conversation.
func (w *world) talk(session string) records.Talk {
	w.t.Helper()
	var out records.Talk
	err := w.c.Tx(func(tx *store.Tx) error {
		ts, err := records.Talks(w.c, tx, "web")
		for _, t := range ts {
			if t.ID == session {
				out = t
			}
		}
		return err
	})
	if err != nil || out.ID == "" {
		w.t.Fatalf("no talk of %s: %v", session, err)
	}
	return out
}

func (w *world) prompt(session, text string) {
	w.Signal("web", session, "UserPromptSubmit", map[string]any{"prompt": text, "permission_mode": "default"})
}

func (w *world) tool(session, event, tool string) {
	w.Signal("web", session, event, map[string]any{"tool_name": tool})
}

func (w *world) stop(session string) {
	w.Signal("web", session, "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(5 * time.Minute) // past every wait for the transcript copy
}

// used starts a session the user has spoken in, idle since.
func used(t *testing.T) *world {
	w := newWorld(t, "2.1.352", nil)
	w.sessionProc(700, "cse_a", w.Clock.Now())
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "startup"})
	w.prompt("cse_a", "look at the build")
	w.stop("cse_a")
	return w
}

func TestTheTurnOfNestboxsQuestionIsNotTheUsersAndItsBoxHoldsNothingUp(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]string{"the line": question.Line(2, "k1"), "in a hook's words": coretest.Woken(question.Line(2, "k1"))} {
		t.Run(name, func(t *testing.T) { t.Parallel(); nestboxAsks(t, line) })
	}
}

func nestboxAsks(t *testing.T, line string) {
	t.Helper()
	w := used(t)
	said, title := w.talk("cse_a").Said, w.entry("cse_a").Title
	w.prompt("cse_a", line)
	if !w.busy("web") {
		t.Fatal("not busy in the turn before the box")
	}
	w.tool("cse_a", "PreToolUse", question.Tool)
	w.Signal("web", "cse_a", "Notification", map[string]string{"notification_type": "permission_prompt"})
	if e := w.entry("cse_a"); e.Activity != "waiting" || w.busy("web") {
		t.Fatalf("with the box up: %s, busy %v", e.Activity, w.busy("web"))
	}
	if tk := w.talk("cse_a"); tk.Idle || !tk.Said.Equal(said) {
		t.Fatalf("with the box up: %+v", tk)
	}
	w.Advance(time.Hour)
	answered := w.Clock.Now()
	w.tool("cse_a", "PostToolUse", question.Tool)
	if e := w.entry("cse_a"); e.Activity != "working" || !w.busy("web") {
		t.Fatalf("answered: %s, busy %v", e.Activity, w.busy("web"))
	}
	if e := w.entry("cse_a"); e.Turns != 1 || e.Title != title {
		t.Fatalf("%d turns, titled %q; want 1, %q", e.Turns, e.Title, title)
	}
	if tk := w.talk("cse_a"); !tk.Said.Equal(answered) {
		t.Fatalf("the last word is %v, want the answer's %v", tk.Said, answered)
	}
	// A question of Claude's own afterwards is one like any other.
	w.tool("cse_a", "PreToolUse", question.Tool)
	if !w.busy("web") {
		t.Fatal("a question of Claude's own after the answer holds nothing up")
	}
}

func TestABoxLastsOverARestartOfTheServiceAndTheEmptyPromptAfterItsAnswerIsNotTheUsers(t *testing.T) {
	t.Parallel()
	w := used(t)
	w.prompt("cse_a", question.Line(1, "k1"))
	w.tool("cse_a", "PreToolUse", question.Tool)
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "other"})
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	w.Settle()
	w.Restart()
	w.c = w.v.c
	w.serviceUp()
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "resume"})
	if e := w.entry("cse_a"); e.Activity != "waiting" || w.busy("web") {
		t.Fatalf("resumed: %s, busy %v", e.Activity, w.busy("web"))
	}
	said := w.talk("cse_a").Said
	w.Advance(time.Minute)
	// Claude Code runs the tool call's hook once more before the answer.
	w.tool("cse_a", "PreToolUse", question.Tool)
	if tk := w.talk("cse_a"); !tk.Said.Equal(said) {
		t.Fatal("the tool call counts as the user's word")
	}
	w.tool("cse_a", "PostToolUse", question.Tool)
	w.prompt("cse_a", "")
	if e := w.entry("cse_a"); e.Turns != 1 {
		t.Fatalf("%d turns after the empty prompt, want 1", e.Turns)
	}
	w.stop("cse_a")
	w.prompt("cse_a", "")
	if e := w.entry("cse_a"); e.Turns != 2 {
		t.Fatalf("%d turns after an empty prompt of its own, want 2", e.Turns)
	}
}

func TestALineInsideATurnOfTheUsersMakesNoQuestionOfNestboxs(t *testing.T) {
	t.Parallel()
	w := used(t)
	w.prompt("cse_a", "and the tests")
	w.prompt("cse_a", question.Line(1, "k1"))
	w.tool("cse_a", "PreToolUse", question.Tool)
	if !w.busy("web") {
		t.Fatal("a question of Claude's own in the user's turn holds nothing up")
	}
}

func TestAStartThatIsNoResumeEndsTheBox(t *testing.T) {
	t.Parallel()
	w := used(t)
	w.prompt("cse_a", question.Line(1, "k1"))
	w.tool("cse_a", "PreToolUse", question.Tool)
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "clear"})
	if e := w.entry("cse_a"); e.Activity != "idle" {
		t.Fatalf("after /clear: %s", e.Activity)
	}
}

func TestBackgroundWorkBesideTheBoxHoldsTheFolderBusy(t *testing.T) {
	t.Parallel()
	w := used(t)
	w.prompt("cse_a", question.Line(1, "k1"))
	w.Signal("web", "cse_a", "SubagentStart", map[string]string{"agent_id": "a1"})
	w.tool("cse_a", "PreToolUse", question.Tool)
	if !w.busy("web") {
		t.Fatal("not busy with work in the background")
	}
}

func TestTheUsersLastWordIsAPromptOrAnAnswer(t *testing.T) {
	t.Parallel()
	w := used(t)
	step := func(name string, counts bool, f func()) {
		t.Helper()
		before := w.talk("cse_a").Said
		w.Advance(time.Minute)
		f()
		got := w.talk("cse_a").Said
		if counts && !got.Equal(w.Clock.Now()) || !counts && !got.Equal(before) {
			t.Errorf("%s: the last word moved from %v to %v at %v", name, before, got, w.Clock.Now())
		}
	}
	step("a prompt", true, func() { w.prompt("cse_a", "go on") })
	step("a tool call", false, func() { w.tool("cse_a", "PreToolUse", "Bash") })
	step("a permission prompt", false, func() {
		w.Signal("web", "cse_a", "Notification", map[string]string{"notification_type": "permission_prompt"})
	})
	step("the next signal after it", true, func() { w.tool("cse_a", "PreToolUse", "Read") })
	step("a plan shown", false, func() { w.tool("cse_a", "PreToolUse", "ExitPlanMode") })
	step("its approval", true, func() { w.tool("cse_a", "PreToolUse", "Edit") })
	step("a question", false, func() { w.tool("cse_a", "PreToolUse", question.Tool) })
	step("closed", true, func() { w.Signal("web", "cse_a", "Interrupt", map[string]string{"source": "user"}) })
	step("a subagent's report", false, func() { w.prompt("cse_a", "<agent-message from=\"a\">done</agent-message>") })
	step("the turn's end", false, func() { w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}}) })
}

func TestAPromptTakenBackTakesTheLastWordWithIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.352", nil)
	tr := w.transcript("cse_a", userLine)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}, "transcript_path": tr})
	said := w.talk("cse_a").Said
	w.Advance(time.Hour)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "run the scheduled check", "transcript_path": tr})
	appendLines(t, tr, scheduledLine)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}, "transcript_path": tr})
	tk := w.talk("cse_a")
	if !tk.Said.Equal(said) || !tk.Prompted.After(said) || !tk.Open || tk.Mode != "" {
		t.Fatalf("%+v, want the last word at %v", tk, said)
	}
}

func TestNestboxsOwnLineIsNoPromptThatTheSilenceCountsFrom(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.352", nil)
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "startup"})
	w.Advance(time.Hour)
	w.prompt("cse_a", question.Line(1, "k1"))
	if tk := w.talk("cse_a"); !tk.Prompted.IsZero() || !tk.Said.IsZero() {
		t.Fatalf("a session never spoken in: %+v", tk)
	}
	w.stop("cse_a")
	at := w.Clock.Now()
	w.prompt("cse_a", "<task-notification>x</task-notification>")
	w.stop("cse_a")
	w.prompt("cse_a", question.Line(1, "k2"))
	if tk := w.talk("cse_a"); !tk.Prompted.Equal(at) || !tk.Said.IsZero() {
		t.Fatalf("%+v, want the prompt of %v", tk, at)
	}
}

func TestAWordInASessionOpenedByHandCountsForItsFolder(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.352", nil)
	handSignals(t, w)("UserPromptSubmit", map[string]string{"cwd": "/srv/web", "session_id": "hand-1", "prompt": "hello"})
	if tk := w.talk("hand-1"); !tk.Said.Equal(w.Clock.Now()) || tk.Open {
		t.Fatalf("%+v", tk)
	}
}

func TestTheEndTheTranscriptCopyShowsDoesNotTakeAStandingBoxAway(t *testing.T) {
	t.Parallel()
	w := used(t)
	w.prompt("cse_a", question.Line(1, "k1"))
	w.tool("cse_a", "PreToolUse", question.Tool)
	w.writeCopy("cse_a", recStart, recUser, recResult) // as a stopped service leaves it
	w.Advance(5 * time.Minute)
	if e := w.entry("cse_a"); e.Activity != "waiting" {
		t.Fatalf("%s, want waiting", e.Activity)
	}
}

func TestTheLastWordMovesOnlyForwardAndNotByASubagentsCall(t *testing.T) {
	t.Parallel()
	w := used(t)
	w.tool("cse_a", "PreToolUse", question.Tool)
	said := w.talk("cse_a").Said
	w.Advance(time.Hour)
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "Read", "agent_id": "a1"})
	if tk := w.talk("cse_a"); !tk.Said.Equal(said) {
		t.Fatalf("a subagent's call moved the last word to %v", tk.Said)
	}
}

func TestTheEmptyPromptIsNotTheUsersEvenBeforeTheAnswersSignal(t *testing.T) {
	t.Parallel()
	w := used(t)
	w.prompt("cse_a", question.Line(1, "k1"))
	w.tool("cse_a", "PreToolUse", question.Tool)
	w.prompt("cse_a", "")
	if e := w.entry("cse_a"); e.Turns != 1 {
		t.Fatalf("%d turns", e.Turns)
	}
}

func TestAConversationIsToldWithItsModeAndWhenItEnded(t *testing.T) {
	t.Parallel()
	w := used(t)
	if tk := w.talk("cse_a"); tk.Mode != "default" || !tk.Ended.IsZero() || !tk.Idle || tk.LocalID != "s-cse_a" && tk.LocalID != "" || tk.Signalled.IsZero() {
		t.Fatalf("%+v", tk)
	}
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "other"})
	if tk := w.talk("cse_a"); !tk.Ended.Equal(w.Clock.Now()) || tk.Open || tk.Archived {
		t.Fatalf("ended: %+v", tk)
	}
}

func TestAConversationIsToldWithTheTokensInUse(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.352", nil)
	tr := w.transcript("cse_a", userLine, replyLine("claude-haiku-5-5", w.Clock.Now(), 10, 200, 3000, ""))
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}, "transcript_path": tr})
	if tk := w.talk("cse_a"); tk.Tokens != 3210 {
		t.Fatalf("%+v", tk)
	}
}
