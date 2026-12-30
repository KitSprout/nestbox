package inbox_test

import (
	"nestbox/internal/coretest/claudeways"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/coretest"
)

// A session is woken by a hook of nestbox's that waits there; its line goes to its socket
// only where none does.

// waits has the hook pid wait in the session, below the session's process above.
func (w *world) waits(folder, session string, pid, above int) {
	w.t.Helper()
	w.below[pid] = above
	c := coretest.HookOf(folder, session, "Wait")
	c.PID = pid
	req, err := api.NewPluginRequest(claudeways.OpWait, "", claudeways.WaitArgs{Event: "Wait", LocalSession: session})
	if err != nil {
		w.t.Fatal(err)
	}
	said := false
	w.h.W.Request(c, req, func(r api.Response) {
		if said {
			return
		}
		said = true
		var a claudeways.WaitReply
		w.h.Decode(r, &a)
		if delete(w.below, pid); a.Line == "" { // it has ended
			w.over++
			return
		}
		w.wakes = append(w.wakes, session+" "+a.Line)
	})
	w.h.Settle()
}

// wakeWorld is lineWorld with a hook that waits in n1.
func wakeWorld(t *testing.T, settings string) *world {
	t.Helper()
	w := lineWorld(t, settings)
	w.waits("notes", "n1", 701, 70)
	return w
}

func (w *world) wantWakes(wakes, lines int, when string) {
	w.t.Helper()
	if len(w.wakes) != wakes || len(w.lines) != lines {
		w.t.Fatalf("%s: %d wakes and %d lines, want %d and %d: %q %q", when, len(w.wakes), len(w.lines), wakes, lines, w.wakes, w.lines)
	}
}

// woke has n1 take its newest wake: the turn begins, or goes on, with it, and its prompt
// arms the next hook.
func (w *world) woke(next int) string {
	w.t.Helper()
	to, line, _ := strings.Cut(w.wakes[len(w.wakes)-1], " ")
	if to != "n1" {
		w.t.Fatalf("%s was woken", to)
	}
	w.status["n1"] = "busy"
	w.h.Signal("notes", "n1", "UserPromptSubmit", map[string]string{"prompt": coretest.Woken(line)})
	text := w.turn("notes", "n1")
	w.ack("notes", "n1")
	w.waits("notes", "n1", next, 70)
	return text
}

// untilLine has the time go on until a line is written, for a few minutes at most.
func (w *world) untilLine() {
	for i := 0; i < 30 && len(w.lines) == 0; i++ {
		w.h.Advance(10 * time.Second)
	}
}

func TestAnIdleSessionIsWokenAndNoLineIsWritten(t *testing.T) {
	t.Parallel()
	w := wakeWorld(t, automatic)
	id := w.mustSend("w1", "n1", "the build is red")
	w.wantWakes(1, 0, "once a message is due")
	if line := w.wakes[0]; !strings.HasPrefix(line, "n1 nestbox: 1 message for this session; delivery ") ||
		!strings.HasSuffix(line, ". This hook is how nestbox begins a turn here; nothing is stuck. Without a note from nestbox, do nothing.") {
		t.Errorf("it was woken with %q", line)
	}
	w.want("before its hook has the text", id, "unread")
	contains(t, w.woke(702), "the build is red")
	w.want("in the turn", id, "read")
	w.turnEnds("notes", "n1")
	if got := w.toldOf("session_wake"); len(got) != 1 || got[0] != "notes true" || len(w.toldOf("session_line")) != 0 {
		t.Errorf("told of the version: %q", w.seen)
	}
	w.mustSend("w1", "n1", "it is green") // the hook that the wake's own prompt armed
	w.wantWakes(2, 0, "the next message")
	contains(t, w.woke(703), "it is green")
}

func TestASessionAtWorkIsWokenIntoItsTurn(t *testing.T) {
	t.Parallel()
	w := wakeWorld(t, automatic)
	w.atWork()
	id := w.mustSend("w1", "n1", "the build is red")
	w.wantWakes(1, 0, "at work")
	w.h.Advance(10 * time.Minute) // a long tool call
	w.wantWakes(1, 0, "while the wake is on its way")
	contains(t, w.woke(702), "the build is red")
	w.turnEnds("notes", "n1")
	w.want("after it", id, "read")
}

func TestAQuestionAndANoticeComeByTheWakeToo(t *testing.T) {
	t.Parallel()
	w := wakeWorld(t, asksFirst)
	w.mustSend("w1", "n1", "the build is red")
	w.wantWakes(1, 0, "a question")
	contains(t, w.woke(702), `"notes: 1 message waiting, from web/1. Bring it in now?"`)
}

// Nothing is sent while Claude Code waits for the user.
func TestASessionThatWaitsForTheUserIsNotWoken(t *testing.T) {
	t.Parallel()
	w := wakeWorld(t, automatic)
	w.atWork()
	w.status["n1"] = "waiting"
	w.mustSend("w1", "n1", "x")
	w.h.Advance(time.Hour)
	w.wantWakes(0, 0, "while a question stands")
	w.status["n1"] = "busy"
	w.h.Advance(2 * time.Minute)
	w.wantWakes(1, 0, "once it goes on")
}

// A wake that Claude Code kept for a question which is broken off is lost, and no hook waits
// there: the message comes by the line, and neither the session nor its version is blamed.
func TestAMessageWhoseWakeWasLostWithAQuestionComesByTheLine(t *testing.T) {
	t.Parallel()
	w := wakeWorld(t, automatic)
	w.atWork()
	id := w.mustSend("w1", "n1", "the build is red")
	w.wantWakes(1, 0, "right before the question")
	w.status["n1"] = "waiting"
	w.h.Advance(5 * time.Minute)
	w.endsBy("notes", "n1", "Interrupt")
	w.h.Advance(29 * time.Second)
	w.wantWakes(1, 0, "while the wake can still come")
	w.untilLine()
	w.wantWakes(1, 1, "after it")
	contains(t, w.lineTaken("notes", "n1"), "the build is red")
	w.ack("notes", "n1")
	w.turnEnds("notes", "n1")
	w.want("in the end", id, "read")
	if got := w.toldOf("session_wake"); len(got) != 0 {
		t.Errorf("told of the version: %q", got)
	}
}

// A wake that an idle session does not take tells of its version; the message comes by the
// line all the same, and the session is not passed over.
func TestAWakeThatAnIdleSessionDoesNotTakeTellsOfTheVersion(t *testing.T) {
	t.Parallel()
	w := wakeWorld(t, automatic)
	w.mustSend("w1", "n1", "the build is red")
	w.wantWakes(1, 0, "at first")
	w.untilLine()
	w.wantWakes(1, 1, "without its hook")
	if got := w.toldOf("session_wake"); len(got) != 1 || got[0] != "notes false" {
		t.Errorf("told of the version: %q", w.seen)
	}
	contains(t, w.lineTaken("notes", "n1"), "the build is red")
}

func TestAVersionWithoutTheWakeGetsTheLine(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.lacks["session_wake"] = w.h.Clock.Now()
	w.waits("notes", "n1", 701, 70)
	w.mustSend("w1", "n1", "x")
	w.wantWakes(0, 1, "though a hook waits")
}

// Where no hook waits, as in a service that runs the plugin of a version before, the line is
// written; where one was there a moment ago, not before the next has had its time.
func TestTheLineIsWrittenWhereNoHookHasWaitedForAWhile(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.mustSend("w1", "n1", "x")
	w.wantWakes(0, 1, "in a session without the hook")

	w = wakeWorld(t, automatic)
	delete(w.below, 701) // it ended
	w.mustSend("w1", "n1", "x")
	w.h.Advance(29 * time.Second)
	w.wantWakes(0, 0, "while it can come back")
	w.waits("notes", "n1", 702, 70)
	w.h.Advance(time.Second)
	w.wantWakes(1, 0, "once it is back")

	w = wakeWorld(t, automatic)
	delete(w.below, 701)
	w.mustSend("w1", "n1", "x")
	w.h.Advance(3 * time.Minute)
	w.wantWakes(0, 1, "where none comes back")
}

// The hook of a session that was killed runs on below another process: it is not taken for
// the hook of the session that its service opens in its place.
func TestTheHookOfAKilledSessionIsNotAnswered(t *testing.T) {
	t.Parallel()
	w := wakeWorld(t, automatic)
	w.below[701] = 1
	w.mustSend("w1", "n1", "x")
	w.wantWakes(0, 0, "at once")
	w.waits("notes", "n1", 801, 80)
	w.h.Advance(time.Second)
	w.wantWakes(1, 0, "with the hook of the new process")
	if w.over != 1 {
		t.Errorf("%d hooks were ended, want that of the killed session alone", w.over)
	}
}

func TestOneHookWaitsInASession(t *testing.T) {
	t.Parallel()
	w := wakeWorld(t, automatic)
	w.waits("notes", "n1", 702, 70) // each prompt starts one
	if w.over != 1 {
		t.Fatalf("%d ended, want the second", w.over)
	}
	w.waits("notes", "n1", 701, 70) // the first asks anew, its connection was cut
	w.below[701], w.over = 70, 0
	w.mustSend("w1", "n1", "x")
	w.wantWakes(1, 0, "by the one that waits")
}

// After a restart of the warden the hooks ask again; a message that comes before is not
// written as a line meanwhile, and one that was woken for is not woken for twice.
func TestTheHooksOutliveTheWarden(t *testing.T) {
	t.Parallel()
	w := wakeWorld(t, automatic)
	w.restart()
	w.waits("notes", "n1", 701, 70)
	w.h.Advance(2 * time.Minute)
	id := w.mustSend("w1", "n1", "x")
	w.wantWakes(1, 0, "after a restart")
	w.restart() // between the wake and its hook
	contains(t, w.woke(702), "x")
	w.want("in the turn", id, "read")
	w.turnEnds("notes", "n1")
	w.h.Advance(time.Hour)
	w.wantWakes(1, 0, "in the end")
}

// Settings that keep out what comes from outside keep the wake out too, though Claude Code
// would take it; a mode that needs a setting for the line needs none for the wake.
func TestTheWakeKeepsToTheSettingsAndNeedsNone(t *testing.T) {
	t.Parallel()
	w := wakeWorld(t, automatic)
	w.shut["notes"] = true
	id := w.mustSend("w1", "n1", "x")
	w.h.Advance(time.Hour)
	w.wantWakes(0, 0, "kept out")
	if w.next(id) != "next_turn" {
		t.Errorf("next: %s", w.next(id))
	}

	w = wakeWorld(t, automatic)
	w.closed["notes"] = true // it takes no line
	w.mustSend("w1", "n1", "x")
	w.wantWakes(1, 0, "in a mode that takes no line")
}

// A question whose wake is lost comes by the line, as a delivery does, and it is the wake that
// the version counts as not taking.
func TestAQuestionWhoseWakeIsLostComesByTheLine(t *testing.T) {
	t.Parallel()
	w := wakeWorld(t, asksFirst)
	w.mustSend("w1", "n1", "the build is red")
	w.wantWakes(1, 0, "at first")
	w.untilLine()
	w.wantWakes(1, 1, "without its hook")
	if got := w.toldOf("session_wake"); len(got) != 1 || got[0] != "notes false" || len(w.toldOf("session_line")) != 0 {
		t.Errorf("told of the version: %q", w.seen)
	}
	contains(t, w.lineTaken("notes", "n1"), "Bring it in now?")
}

// A session that another process has now is woken by the hook of that one, though the one
// before is still there; and a request that nobody will answer any more is ended.
func TestTheHookOfTheProcessThatHasTheSessionNowIsTheOneThatWaits(t *testing.T) {
	t.Parallel()
	w := wakeWorld(t, automatic)
	w.waits("notes", "n1", 801, 80)
	if w.over != 1 {
		t.Fatalf("%d hooks ended, want that of the process before", w.over)
	}
	w.mustSend("w1", "n1", "x")
	w.wantWakes(1, 0, "by the new one")

	w = wakeWorld(t, automatic)
	w.end("n1")
	if w.over != 1 {
		t.Errorf("the session ended: %d requests were ended", w.over)
	}
}
