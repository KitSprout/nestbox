package inbox_test

import (
	"fmt"
	"nestbox/internal/coretest/claudeways"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/core/turns"
	"nestbox/internal/coretest"
	"nestbox/internal/inbox"
	"nestbox/internal/ipc"
)

// Where a line of nestbox's goes and what becomes of the messages it was for, whatever the
// session does at that time and however its turn ends.

// atWork has a turn of the user's run in n1.
func (w *world) atWork() {
	w.prompt("notes", "n1", "build it")
	w.status["n1"] = "busy"
	w.h.Advance(time.Second)
}

// signalAt is a hook that began at the time and is heard now.
func (w *world) signalAt(folder, session, event string, at time.Time) {
	w.t.Helper()
	if r := w.h.Call(coretest.HookOf(folder, session, event), false, coredecl.OpSignal, coredecl.SignalArgs{Event: event, T: at, Payload: []byte(`{}`)}); !r.OK {
		w.t.Fatalf("%s: %+v", event, r.Error)
	}
}

// fails ends the turn of a session with the class of an error.
func (w *world) fails(folder, session, class string) {
	w.status[session] = "idle"
	w.h.Signal(folder, session, "StopFailure", map[string]string{"error": class})
}

// given has the newest line taken in n1 and its text reported.
func (w *world) given() string {
	w.t.Helper()
	text := w.lineTaken("notes", "n1")
	w.ack("notes", "n1")
	w.h.Advance(time.Second)
	return text
}

func (w *world) want(when, id, state string) {
	w.t.Helper()
	got := w.state(id)
	if got == "unclaimed" {
		got = w.why(id)
	}
	if got != state {
		w.t.Errorf("%s: the message is %s, want %s", when, got, state)
	}
}

// neverAgain checks that nothing of the messages comes in by itself any more.
func (w *world) neverAgain(when string, lines int) {
	w.t.Helper()
	w.h.Advance(3 * time.Hour)
	w.restart()
	w.h.Advance(23 * time.Hour)
	w.wantLines(lines, when)
	if got := w.prompt("notes", "n1", "hello"); got != "" {
		w.t.Errorf("%s: the user's next turn brings %q", when, got)
	}
}

func TestASessionAtWorkTakesAMessageInItsTurnAndGoesOn(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.atWork()
	first := w.mustSend("w1", "n1", "the build is red")
	w.wantLines(1, "at work")
	w.h.Advance(10 * time.Minute) // a long tool call
	w.wantLines(1, "while the line is on its way")
	text := w.given()
	if !strings.HasPrefix(text, claudeways.Joined+"\n[nestbox message ") || !strings.Contains(text, "the build is red") {
		t.Fatalf("the text: %s", text)
	}
	second := w.mustSend("w1", "n1", "it is green again")
	w.wantLines(2, "the next, in the same turn")
	contains(t, w.given(), "it is green again")
	w.want("in the turn", first, "read")
	w.turnEnds("notes", "n1")
	w.want("after it", first, "read")
	w.want("after it", second, "read")
	w.neverAgain("after it", 2)
}

// A line that came into a turn without a further tool call begins one of its own.
func TestALineThatWaitedForATurnsEndBeginsTheNext(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.atWork()
	id := w.mustSend("w1", "n1", "x")
	w.h.Advance(time.Hour)
	w.turnEnds("notes", "n1")
	w.h.Advance(time.Second)
	if text := w.given(); !strings.HasPrefix(text, claudeways.Delivered) {
		t.Fatalf("the text: %s", text)
	}
	w.turnEnds("notes", "n1")
	w.want("at its end", id, "read")
	w.wantLines(1, "in all")
}

func TestASessionThatWaitsForTheUserIsGivenItsMessageOnceItGoesOn(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.atWork()
	first := w.mustSend("w1", "n1", "in the turn")
	w.given()
	w.status["n1"] = "waiting"
	w.h.Signal("notes", "n1", "Notification", map[string]string{"notification_type": "permission_prompt"})
	second := w.mustSend("w1", "n1", "meanwhile")
	w.h.Advance(2 * time.Hour)
	w.wantLines(1, "at the permission question")
	w.want("the turn's message", first, "read")
	w.status["n1"] = "busy" // allowed
	w.h.Advance(time.Minute)
	w.wantLines(2, "after the answer")
	contains(t, w.given(), "meanwhile")
	w.turnEnds("notes", "n1")
	w.want("the turn's message", first, "read")
	w.want("the second", second, "read")
}

// The turn that was refused a permission is broken off, and the one that its waiting line
// begins right after it is not, in whichever order the two hooks are heard.
func TestARefusedPermissionBreaksOffItsOwnTurnAlone(t *testing.T) {
	t.Parallel()
	for _, late := range []bool{false, true} {
		w := lineWorld(t, automatic)
		w.atWork()
		first := w.mustSend("w1", "n1", "in the turn")
		w.given()
		second := w.mustSend("w1", "n1", "waits in the session")
		w.status["n1"] = "waiting" // at a permission question, with the line taken in
		w.h.Advance(time.Minute)
		refused := w.h.Clock.Now()
		interrupt := func() {
			w.signalAt("notes", "n1", "Interrupt", refused)
		}
		if !late {
			interrupt()
		}
		w.h.Clock.Advance(5 * time.Millisecond)
		_, line, _ := strings.Cut(w.lines[1], " ")
		w.status["n1"] = "busy"
		w.h.Signal("notes", "n1", "UserPromptSubmit", map[string]string{"prompt": line})
		if late {
			interrupt()
		}
		contains(t, w.turn("notes", "n1"), "waits in the session")
		w.ack("notes", "n1")
		w.h.Advance(time.Second)
		name := fmt.Sprintf("heard late: %v", late)
		w.want(name+", the first", first, "broken_off")
		w.want(name+", the second", second, "read")
		w.turnEnds("notes", "n1")
		w.want(name+", the first at the end", first, "broken_off")
		w.want(name+", the second at the end", second, "read")
		w.neverAgain(name, 2)
	}
}

// Whatever ends the turn in which a message was given, and whenever that is known, it
// waits again once, for whoever asks, or stays with its session.
func TestWhatBecomesOfAMessageByTheEndOfItsTurn(t *testing.T) {
	t.Parallel()
	signal := func(event string) func(*world) {
		return func(w *world) {
			w.status["n1"] = "idle"
			w.h.Signal("notes", "n1", event, map[string]string{"error": "server_error"})
		}
	}
	silent := func(end string) func(*world) {
		return func(w *world) { w.untold("n1", end); w.h.Advance(time.Minute) }
	}
	for name, c := range map[string]struct {
		ends func(*world)
		want string
	}{
		"as usual":          {signal("Stop"), "read"},
		"interrupted":       {signal("Interrupt"), "broken_off"},
		"failed":            {signal("StopFailure"), "broken_off"},
		"by the transcript": {silent("recorded"), "read"},
		"by the time":       {silent("silent"), "broken_off"},
		"archived":          {func(w *world) { w.end("n1") }, "broken_off"},
		"stopped for good":  {func(w *world) { w.stop("n1"); w.h.Advance(5 * time.Hour) }, "broken_off"},
		"stopped for a while": {func(w *world) {
			w.stop("n1")
			w.h.Advance(time.Hour)
			w.resume("n1")
		}, "read"},
	} {
		for _, restart := range []string{"no", "before the end", "after the end"} {
			t.Run(name+", a restart "+restart, func(t *testing.T) {
				t.Parallel()
				w := lineWorld(t, automatic)
				id := w.mustSend("w1", "n1", "the build is red")
				w.given()
				if restart == "before the end" {
					w.restart()
					w.h.Advance(2 * time.Minute)
				}
				c.ends(w)
				if restart == "after the end" {
					w.restart()
					w.h.Advance(2 * time.Minute)
				}
				when := name + ", a restart: " + restart
				w.want(when, id, c.want)
				w.h.Advance(24 * time.Hour)
				w.wantLines(1, when)
				w.want(when+", a day later", id, c.want)
			})
		}
	}
}

// untold ends the turn of a session without a hook, as the sessions module tells it.
func (w *world) untold(id, end string) {
	for i := range w.sessions {
		if s := &w.sessions[i]; s.ID == id {
			s.Turns = s.Turns.Ends(w.h.Clock.Now(), turns.End(end), "", time.Time{})
		}
	}
	w.status[id] = "idle"
	w.c.Notify(core.NotifyTurnEnded, id)
	w.h.Settle()
}

func TestALineLostWithItsServiceIsWrittenAnewAndSaysNothingOfTheVersion(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.status["n1"] = "busy"
	w.prompt("notes", "n1", "build it")
	id := w.mustSend("w1", "n1", "x")
	w.wantLines(1, "into the turn")
	w.h.Advance(time.Minute)
	w.h.Signal("notes", "n1", "SessionEnd", map[string]string{"reason": "other"})
	w.stop("n1")
	w.h.Advance(10 * time.Minute)
	w.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("notes"), State: ipc.StateRunning, PID: 900, Start: w.h.Clock.Now()})
	w.h.Settle()
	w.status["n1"] = "idle"
	w.resume("n1")
	w.h.Advance(5 * time.Second)
	w.wantLines(2, "after the start")
	w.given()
	w.turnEnds("notes", "n1")
	w.want("after its turn", id, "read")
	if slices.Contains(w.seen, "session_line notes false") {
		t.Errorf("told of the version: %q", w.seen)
	}
}

func TestWhatASessionDoesWithALineIsToldOfItsVersion(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	id := w.mustSend("w1", "n1", "x")
	w.h.Advance(time.Minute)
	if got := strings.Join(w.seen, "; "); got != "session_line notes false" {
		t.Fatalf("not taken: %q", got)
	}
	w.want("not taken", id, "unread")
	w.mustSend("n1", "w1", "y")
	w.lineTaken("web", "w1")
	if got := strings.Join(w.seen, "; "); got != "session_line notes false; session_line web true" {
		t.Fatalf("taken: %q", got)
	}
}

func TestOnAVersionThatTakesNoLineOneMessageADayTries(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.lacks["session_line"] = w.h.Clock.Now()
	first, second := w.mustSend("w1", "n1", "x"), w.mustSend("n1", "w1", "y")
	w.h.Advance(23 * time.Hour)
	w.wantLines(0, "within a day")
	if w.next(first) != "next_turn" || w.next(second) != "next_turn" {
		t.Fatalf("next: %s, %s", w.next(first), w.next(second))
	}
	w.h.Advance(2 * time.Hour)
	w.wantLines(1, "the one try")
	w.h.Advance(10 * time.Minute)
	w.wantLines(1, "and no second one")
	if got := w.prompt("web", "w1", "hello"); !strings.Contains(got, second) {
		t.Fatalf("the user's next turn brings %q", got)
	}
}

func TestNoLineIsWrittenWhereItWouldNotBeTaken(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*world){
		"the folder's settings hold it": func(w *world) { w.closed["notes"] = true },
		"the session was switched to a mode without": func(w *world) {
			w.talks["n1"] = records.Talk{Mode: "bypassPermissions"}
			w.closed["bypassPermissions"] = true
		},
		"Claude Code's record cannot be read": func(w *world) { w.lacks["session_record"] = time.Time{} },
	} {
		w := lineWorld(t, automatic)
		set(w)
		id := w.mustSend("w1", "n1", "x")
		w.h.Advance(26 * time.Hour)
		w.wantLines(0, name)
		if w.next(id) != "next_turn" {
			t.Errorf("%s: next %s", name, w.next(id))
		}
		if got := w.prompt("notes", "n1", "hello"); !strings.Contains(got, id) {
			t.Errorf("%s: the user's next turn brings %q", name, got)
		}
	}
}

// /clear keeps the process and the socket and gives the session another id of its own.
func TestAClearedSessionIsReachedUnderItsNewID(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	delete(w.status, "n1")
	w.status["n1-cleared"] = "idle"
	id := w.mustSend("w1", "n1", "x")
	w.h.Advance(5 * time.Minute)
	w.wantLines(0, "before its hook told the new id")
	for i := range w.sessions {
		if w.sessions[i].ID == "n1" {
			w.sessions[i].LocalID = "n1-cleared"
		}
	}
	w.h.Advance(time.Minute)
	w.wantLines(1, "after it")
	_, line, _ := strings.Cut(w.lines[0], " ")
	contains(t, w.prompt("notes", "n1", line), "\n| x")
	w.ack("notes", "n1")
	w.turnEnds("notes", "n1")
	w.want("after its turn", id, "read")
}

func TestNothingBeginsATurnWhileTheUsageLimitIsMet(t *testing.T) {
	t.Parallel()
	for _, settings := range []string{automatic, asksFirst} {
		w := lineWorld(t, settings)
		now := w.h.Clock.Now()
		w.limit = records.UsageLimit{Met: true, Since: now.Add(-time.Minute), Reset: now.Add(3 * time.Hour)}
		id := w.mustSend("w1", "n1", "x")
		w.h.Advance(3*time.Hour - time.Minute)
		w.wantLines(0, "before the reset")
		if got := w.next(id); settings == automatic && !strings.HasPrefix(got, "scheduled ") {
			t.Errorf("next: %s", got)
		}
		w.h.Advance(2 * time.Minute)
		w.wantLines(1, "after it")
	}
}

// A turn that failed at the limit breaks its message off; the next one waits for the reset
// that a reading tells, or an hour where none does, or until a turn ends well.
func TestATurnThatFailsAtTheUsageLimitHoldsTheNextOneBack(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"no reading", "a reading", "a turn that ends well", "another error"} {
		w := lineWorld(t, automatic)
		first := w.mustSend("w1", "n1", "x")
		w.given()
		class := "rate_limit"
		if how == "another error" {
			class = "server_error"
		}
		w.fails("notes", "n1", class)
		w.want(how, first, "broken_off")
		other := w.mustSend("n1", "w1", "another session's")
		w.mustSend("w1", "n1", "y")
		if how == "another error" {
			w.wantLines(3, how)
			continue
		}
		w.wantLines(1, how+", after the failure")
		if got := w.next(other); got != "automatic" {
			t.Errorf("%s: next %s", how, got)
		}
		now := w.h.Clock.Now()
		switch how {
		case "no reading":
			w.h.Advance(59 * time.Minute)
			w.wantLines(1, how+", within the hour")
			w.h.Advance(2 * time.Minute)
			w.wantLines(3, how+", an hour later")
		case "a reading":
			w.limit = records.UsageLimit{Met: true, Since: now, Reset: now.Add(3 * time.Hour)}
			w.c.Notify(core.NotifyUsageLimit, nil)
			w.h.Advance(2*time.Hour + 59*time.Minute)
			w.wantLines(1, how+", before the reset")
			w.h.Advance(2 * time.Minute)
			w.wantLines(3, how+", after it")
		case "a turn that ends well":
			w.h.Advance(time.Minute)
			w.prompt("web", "w1", "go on")
			w.ack("web", "w1")
			w.h.Advance(time.Second)
			w.turnEnds("web", "w1")
			w.wantLines(1, how+": the session that failed is still held back")
			w.mustSend("n1", "w1", "one more")
			w.wantLines(2, how+": another one is not")
			w.h.Advance(time.Hour)
			w.wantLines(3, how+", an hour later")
		}
	}
}

func TestAUsageLimitOfAnotherAccountHoldsNothingBack(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.fails("web", "w1", "rate_limit")
	for i := range w.sessions {
		if w.sessions[i].ID == "w1" {
			w.sessions[i].Organization = "another"
		}
	}
	w.c.Publish(facts.SetAccount("one"))
	if _, err := w.m.Write(inbox.Draft{Source: w.source("nestbox"), To: "notes/1", Body: "x"}); err != nil {
		t.Fatal(err)
	}
	w.h.Settle()
	w.wantLines(1, "in a session of the account in use")
}

func TestASessionThatWorksAgainAfterTheUsageLimitIsHeldBackNoLonger(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.atWork()
	w.fails("notes", "n1", "rate_limit")
	w.h.Advance(time.Minute)
	w.atWork()
	w.turnEnds("notes", "n1")
	w.mustSend("w1", "n1", "x")
	w.wantLines(1, "after a turn of its own that ended well")
}

// Claude Code says that it is at work where no hook told of a turn: it compacts the
// conversation, or another hook kept the turn from ending.
func TestALineWaitsWhileClaudeCodeSaysThatTheSessionIsAtWork(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.status["n1"] = "busy"
	id := w.mustSend("w1", "n1", "x")
	w.h.Advance(20 * time.Minute)
	w.wantLines(1, "at work")
	if len(w.seen) != 0 {
		t.Fatalf("told of the version: %q", w.seen)
	}
	contains(t, w.given(), "\n| x")
	w.turnEnds("notes", "n1")
	w.want("after its turn", id, "read")
	// The end of a turn that nobody heard holds a line for good no more.
	w.atWork()
	w.mustSend("w1", "n1", "y")
	w.status["n1"] = "idle"
	w.h.Advance(5 * time.Minute)
	if !slices.Contains(w.seen, "session_line notes false") {
		t.Errorf("a line that was not taken: %q", w.seen)
	}
}

// Without the time of the hooks' beginning the two are told apart by how near they are.
func TestAnInterruptHeardRightAfterTheNextLineTakesNothingFromIt(t *testing.T) {
	t.Parallel()
	for _, given := range []bool{false, true} {
		w := lineWorld(t, automatic)
		w.atWork()
		first := w.mustSend("w1", "n1", "in the turn")
		w.given()
		second := w.mustSend("w1", "n1", "waits in the session")
		_, line, _ := strings.Cut(w.lines[1], " ")
		w.h.Signal("notes", "n1", "UserPromptSubmit", map[string]string{"prompt": line})
		text := ""
		if given {
			text = w.turn("notes", "n1")
		}
		w.h.Clock.Advance(20 * time.Millisecond)
		w.h.Signal("notes", "n1", "Interrupt", map[string]string{"source": "user"})
		if !given {
			text = w.turn("notes", "n1")
		}
		contains(t, text, "waits in the session")
		w.ack("notes", "n1")
		w.h.Advance(time.Second)
		w.turnEnds("notes", "n1")
		w.want("the first", first, "broken_off")
		w.want("the second", second, "read")
	}
}

func TestTheUsageLimitByTurnsAlone(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	now := w.h.Clock.Now()
	w.fails("notes", "n1", "rate_limit")
	w.limit = records.UsageLimit{Met: true, Since: now.Add(-time.Hour), Reset: now.Add(3 * time.Hour)}
	w.h.Advance(time.Minute)
	id := w.mustSend("n1", "w1", "x")
	if got := w.next(id); got != "scheduled 2h59m0s" {
		t.Errorf("the reading's reset: %s", got)
	}
	// A reading says that it is over: told, it counts at once.
	w.prompt("web", "w1", "go on")
	w.ack("web", "w1")
	w.h.Advance(time.Second)
	w.untold("w1", "recorded")
	w.limit = records.UsageLimit{}
	w.mustSend("n1", "w1", "y")
	w.wantLines(1, "after a turn that ended well by its transcript")
}

func TestANewReadingIsActedOnAtOnce(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.limit = records.UsageLimit{Met: true, Since: w.h.Clock.Now(), Reset: w.h.Clock.Now().Add(9 * time.Hour)}
	w.mustSend("w1", "n1", "x")
	w.wantLines(0, "at the limit")
	w.limit = records.UsageLimit{}
	w.c.Notify(core.NotifyUsageLimit, nil)
	w.h.Settle()
	w.wantLines(1, "once it is over")
}

// A message read alone says why it waits.
func TestAMessageReadAloneSaysWhyItIsNotBroughtInYet(t *testing.T) {
	t.Parallel()
	for want, set := range map[string]func(*world){
		"the account's usage limit is reached": func(w *world) {
			w.limit = records.UsageLimit{Met: true, Since: w.h.Clock.Now(), Reset: w.h.Clock.Now().Add(time.Hour)}
		},
		"its version of Claude Code takes no turn that nestbox begins": func(w *world) { w.lacks["session_line"] = w.h.Clock.Now() },
		"Claude Code's record of its sessions could not be read":       func(w *world) { w.lacks["session_record"] = w.h.Clock.Now() },
	} {
		w := lineWorld(t, automatic)
		set(w)
		id := w.mustSend("w1", "n1", "x")
		if got := w.read(id).Why; got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
