package sessions_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/question"
	"nestbox/internal/core/records"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// ends are how the recorded turns of a session ended, with the class of a failed one.
func (w *world) ends(session string) string {
	w.t.Helper()
	var out []string
	err := w.c.Tx(func(tx *store.Tx) error {
		all, err := records.Sessions(w.c, tx)
		for _, s := range all {
			if s.ID == session {
				for _, t := range s.Turns {
					out = append(out, strings.TrimSpace(fmt.Sprint(t.End, " ", t.Class)))
				}
			}
		}
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return strings.Join(out, "; ")
}

func (w *world) wantEnds(when, want string) {
	w.t.Helper()
	if got := w.ends("cse_a"); got != want {
		w.t.Errorf("%s: %q, want %q", when, got, want)
	}
}

// turnWorld has a session in a turn; told counts the ends told that no hook gave.
func turnWorld(t *testing.T) (w *world, told *int) {
	w = newWorld(t, "2.1.352", nil)
	told = new(int)
	w.c.On(core.OnNotify(core.NotifyTurnEnded, core.Act, func(any) { *told++ }))
	w.sessionProc(700, "cse_a", w.Clock.Now())
	w.prompt("cse_a", "look at the build")
	return w, told
}

func TestHowEachTurnOfASessionEndedIsRecordedOverARestart(t *testing.T) {
	t.Parallel()
	w, told := turnWorld(t)
	w.wantEnds("it runs", "")
	for _, end := range []string{"Interrupt", "StopFailure"} {
		w.Advance(time.Second)
		w.Signal("web", "cse_a", end, map[string]string{"error": map[string]string{"StopFailure": "rate_limit"}[end]})
		w.Advance(time.Second)
		w.prompt("cse_a", "go on")
	}
	w.Restart()
	w.Settle()
	w.c = w.v.c
	w.wantEnds("after a restart", "interrupt; failed rate_limit; ")
	w.Advance(time.Second)
	w.stop("cse_a")
	w.wantEnds("the turn that ran over it", "interrupt; failed rate_limit; usual")
	if *told != 0 {
		t.Errorf("%d ends told beside the hooks", *told)
	}
}

func TestATurnThatNothingEndsIsOverByTheTime(t *testing.T) {
	t.Parallel()
	w, told := turnWorld(t)
	w.Advance(3 * time.Minute) // sessions.turn_timeout is 2 minutes here
	w.wantEnds("silent", "silent")
	if *told != 1 {
		t.Errorf("told %d times", *told)
	}
}

// Its service is stopped in the turn and starts again: the session does not take the turn
// up, which is known by its next prompt or by the time.
func TestATurnWhoseProcessEndedIsOverOnceTheSessionGoesOnWithAnother(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"prompt", "time", "waits", "answer"} {
		w, told := turnWorld(t)
		tool := "AskUserQuestion"
		if how == "prompt" || how == "time" {
			tool = "Bash"
		}
		w.tool("cse_a", "PreToolUse", tool)
		w.Advance(time.Second)
		w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "other"})
		w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
		w.Settle()
		w.wantEnds(how+", stopped", "")
		w.serviceUp()
		w.sessionProc(700, "cse_a", w.Clock.Now())
		w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "resume"})
		w.wantEnds(how+", resumed", "")
		w.Advance(time.Second)
		switch how {
		case "prompt":
			w.prompt("cse_a", "what now?")
			w.wantEnds(how, "cut; ")
		case "time":
			w.Advance(3 * time.Minute)
			w.wantEnds(how, "silent")
			if *told != 1 {
				t.Errorf("told %d times", *told)
			}
		case "waits": // a question of Claude's own can stand again
			w.Advance(time.Hour)
			w.wantEnds(how, "")
		case "answer": // to a question that stood over the restart
			w.tool("cse_a", "PreToolUse", "AskUserQuestion")
			w.tool("cse_a", "PostToolUse", "AskUserQuestion")
			w.Advance(time.Second)
			w.stop("cse_a")
			w.wantEnds(how, "usual")
		}
	}
}

func TestATurnThatNoHookEndedIsOverByItsTranscript(t *testing.T) {
	t.Parallel()
	w, told := turnWorld(t)
	w.writeCopy("cse_a", recStart, recUser, recResult)
	w.Advance(15 * time.Second)
	w.wantEnds("the copy shows its end", "recorded")
	if *told != 1 {
		t.Errorf("told %d times", *told)
	}
}

// The box of nestbox's own question stands over the restart, however long.
func TestATurnWhoseBoxStandsOverARestartHasNotEnded(t *testing.T) {
	t.Parallel()
	w := used(t)
	w.prompt("cse_a", question.Line(1, "k1"))
	w.tool("cse_a", "PreToolUse", question.Tool)
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "other"})
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	w.Settle()
	w.Advance(time.Minute)
	w.serviceUp()
	w.sessionProc(700, "cse_a", w.Clock.Now())
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "resume"})
	w.Advance(time.Hour)
	w.wantEnds("with the box up", "usual; ")
	w.tool("cse_a", "PreToolUse", question.Tool)
	w.tool("cse_a", "PostToolUse", question.Tool)
	w.stop("cse_a")
	w.wantEnds("after its answer", "usual; usual")
}

// The hook that ended the turn was lost, and its process ends or is taken up anew.
func TestATurnWhoseEndWasNotHeardGoesNoFurtherThanItsProcess(t *testing.T) {
	t.Parallel()
	for how, want := range map[string]string{"idle_prompt": "recorded; ", "gone": "cut; ", "resumed": "cut; "} {
		w, _ := turnWorld(t)
		switch how {
		case "idle_prompt":
			w.Signal("web", "cse_a", "Notification", map[string]string{"notification_type": "idle_prompt"})
		case "gone":
			w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
			w.Settle()
			w.serviceUp()
		case "resumed":
			w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "resume"})
		}
		w.Advance(time.Second)
		w.prompt("cse_a", "go on")
		w.wantEnds(how, want)
	}
}

func TestWhatBeginsAndEndsNoTurn(t *testing.T) {
	t.Parallel()
	w, _ := turnWorld(t)
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "compact"})
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "clear"})
	w.Advance(time.Second)
	w.prompt("cse_a", "into the turn")
	w.wantEnds("compacted, cleared", "")
	w.stop("cse_a")
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "Read", "agent_id": "a1"})
	w.wantEnds("a subagent goes on", "usual")
}

// A hook that does not say when it began: the interrupt is heard after the prompt that the
// waiting line began.
func TestAnInterruptHeardRightAfterALineEndsTheTurnBeforeIt(t *testing.T) {
	t.Parallel()
	for wait, want := range map[time.Duration]string{0: "interrupt; ", 90 * time.Millisecond: "interrupt; ", 200 * time.Millisecond: "interrupt"} {
		w, _ := turnWorld(t)
		w.Advance(time.Second)
		w.prompt("cse_a", question.DeliveryLine(1, "k1"))
		w.Advance(wait)
		w.Signal("web", "cse_a", "Interrupt", map[string]string{"source": "user"})
		w.wantEnds(wait.String(), want)
	}
}
