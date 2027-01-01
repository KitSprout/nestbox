package inbox_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/coretest/claudeways"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/store"
)

// Nothing begins turns without end: each one spends usage and reads the whole context of
// its session.

// works has n1 take each line a second after it came and end its turn after five, for as
// long as said, and gives how many turns began. does, where given, is done before each line
// is taken, and answer is what the user says to a box, "" for nothing.
func (w *world) works(long time.Duration, answer string, does func()) (turns int) {
	w.t.Helper()
	for end := w.h.Clock.Now().Add(long); w.h.Clock.Now().Before(end) && turns < 50; {
		if len(w.lines) == 0 || !strings.HasPrefix(w.lines[len(w.lines)-1], "n1 ") {
			w.lines = nil
			next, ok := w.h.Clock.Next()
			if !ok || next.After(end) {
				w.h.AdvanceTo(end)
				break
			}
			w.h.AdvanceTo(next)
			continue
		}
		w.h.Advance(time.Second)
		if does != nil {
			does()
		}
		text := w.lineTaken("notes", "n1")
		w.lines = nil
		turns++
		if strings.Contains(text, "Ask the user whether") && answer != "" {
			w.box("notes", "n1")
			w.h.Advance(time.Second)
			w.answered("notes", "n1", answer)
			if answer == "Bring it in" {
				w.text("notes", "n1", "PostToolUse")
				w.h.Call(coretest.HookOf("notes", "n1", "PostToolUse"), false, claudeways.OpDelivered, claudeways.DeliveredArgs{Event: "PostToolUse"})
			}
		} else {
			w.ack("notes", "n1")
		}
		w.h.Advance(5 * time.Second)
		w.turnEnds("notes", "n1")
	}
	return turns
}

func listWith(way string) string {
	return "defaults.deliver = [{" + way + ", session = \"notes/1\"}]\n"
}

// A message for which no session could be opened, and then the user has it come in by
// another way: it does so as any other message, by every way.
func TestAfterAFailedOpeningAnotherWayBringsTheMessageInOnce(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		way, answer string
		restart     bool
		turns       int
		state       string
	}{
		{`way = "ask_first"`, "Bring it in", false, 1, "read"},
		{`way = "ask_first"`, "Bring it in", true, 1, "read"},
		{`way = "ask_first"`, "Later", false, 1, "put_off"},
		{`way = "ask_first"`, "Later", true, 1, "put_off"},
		{`way = "automatic"`, "", false, 1, "read"},
		{`way = "automatic"`, "", true, 1, "read"},
		{`way = "automatic", content = "one_line"`, "", false, 1, "unread"},
		{`way = "scheduled", timing = {every = "15m"}`, "", false, 1, "read"},
		{`way = "next_turn"`, "", false, 0, "unread"},
		{`way = "manual"`, "", false, 0, "unread"},
	} {
		name := fmt.Sprintf("%s, %s, a start in between: %v", c.way, c.answer, c.restart)
		w := lineWorld(t, intoNew)
		id := w.mustSend("w1", "notes", "the build is red")
		w.wantAsked(1, name)
		w.notOpen(w.asks[0])
		w.want(name, id, "open_failed")
		w.settings(w.h.Layout.HostSettings, listWith(c.way))
		if c.restart {
			w.restart()
		}
		if got := w.works(time.Hour, c.answer, nil); got != c.turns {
			t.Errorf("%s: %d turns in an hour, want %d", name, got, c.turns)
		}
		w.want(name, id, c.state)
		w.wantAsked(1, name)
		if c.answer == "Later" {
			w.mustSend("w1", "notes", "another")
			if got := w.works(time.Hour, c.answer, nil); got != 0 {
				t.Errorf("%s: asked %d times more after Later", name, got)
			}
		}
		if strings.Contains(c.way, "next_turn") {
			contains(t, w.prompt("notes", "n1", "hello"), "the build is red")
		}
	}
}

// Whatever takes what a line was for from under it, so that its turn is for nothing and it
// is due as before: the turns come after ever longer times, and then no more. The message is
// not lost: the user's next word there brings it in.
func TestTurnsForNothingEndByThemselves(t *testing.T) {
	t.Parallel()
	for way, restart := range map[string]bool{"ask_first": false, "automatic": true} {
		t.Run(way, func(t *testing.T) {
			t.Parallel()
			name := fmt.Sprintf("%s, starts in between: %v", way, restart)
			w := lineWorld(t, listWith(`way = "`+way+`"`))
			id := w.mustSend("w1", "notes", "the build is red")
			fault := func() {
				if err := w.c.Tx(func(tx *store.Tx) error {
					for _, kind := range []plan.Kind{plan.KindQuestion, plan.KindDelivery} {
						if err := tables.DropRows(tx, kind, "n1"); err != nil {
							return err
						}
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			does := fault
			if restart {
				does = func() { fault(); w.restart() }
			}
			hour := w.works(time.Hour, "", does)
			day := w.works(35*time.Hour, "", does)
			later := w.works(30*time.Hour, "", does)
			if hour < 2 || hour > 4 || hour+day != 7 || later != 0 {
				t.Errorf("%s: %d turns in the first hour, %d in the day after, %d then", name, hour, day, later)
			}
			w.want(name, id, "waiting")
			if got := w.read(id); got.Next == nil || got.Next.What != "next_turn" || !strings.Contains(got.Why, "it no longer tries by itself") {
				t.Errorf("%s: %+v %q", name, got.Next, got.Why)
			}
			if text := w.prompt("notes", "n1", "hello"); !strings.Contains(text, "the build is red") {
				t.Errorf("%s: the user's turn: %q", name, text)
			}
		})
	}
}

// What did not fit beside others follows at once, however often: these turns are not in vain.
func TestWhatDoesNotFitFollowsWithoutAWait(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "")
	var ids []string
	for i := range 40 {
		ids = append(ids, w.mustSend("w1", "notes", fmt.Sprint(i, strings.Repeat(" word", 700))))
	}
	w.settings(w.h.Layout.HostSettings, listWith(`way = "automatic"`))
	turns := w.works(3*time.Minute, "", nil)
	for _, id := range ids {
		if s := w.state(id); s != "read" {
			t.Fatalf("after %d turns one is %s", turns, s)
		}
	}
	if turns < 5 {
		t.Errorf("%d turns; the test wants several", turns)
	}
}

// The user's own acts begin anew.
func TestAMessageMarkedUnreadIsTriedAnew(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, listWith(`way = "automatic"`))
	id := w.mustSend("w1", "notes", "x")
	for i := range 5 {
		if n := w.works(20*time.Second, "", nil); n != 1 {
			t.Fatalf("time %d: %d turns", i+1, n)
		}
		w.want("given", id, "read")
		w.mark(id, "unread")
	}
}

// A session's own tools begin no loop: Claude marks what it was given unread, or two
// sessions hand one message to and fro.
func TestASessionsOwnToolsLeadToNoLoop(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, listWith(`way = "automatic"`))
	id := w.mustSend("w1", "notes", "x")
	again := func() {
		w.h.Advance(0)
		if _, err := w.tool("notes", "n1", inbox.OpMark, inbox.MarkArgs{ID: id, State: "unread"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := w.workingOn(3*time.Hour, again); n < 2 || n > 5 {
		t.Errorf("marked unread by its session each time: %d turns in three hours", n)
	}
	// One time costs a minute at the most.
	w = lineWorld(t, listWith(`way = "automatic"`))
	id = w.mustSend("w1", "notes", "x")
	w.works(20*time.Second, "", nil)
	again()
	if n := w.works(61*time.Second, "", nil); n != 1 {
		t.Errorf("marked unread once: %d turns", n)
	}

	w = lineWorld(t, intoNew)
	id = w.mustSend("w1", "notes", "x")
	for end := w.h.Clock.Now().Add(3 * time.Hour); w.h.Clock.Now().Before(end) && len(w.asks) < 20; w.h.Advance(5 * time.Second) {
		if s := w.asks[len(w.asks)-1]; !s.up {
			w.begins(s)
			w.ack("notes", s.id())
			if _, err := w.tool("notes", s.id(), inbox.OpMark, inbox.MarkArgs{ID: id, State: "unread"}); err != nil {
				t.Fatal(err)
			}
			w.turnEnds("notes", s.id())
		}
	}
	if n := len(w.asks); n < 2 || n > 5 {
		t.Errorf("by each new session: %d sessions in three hours", n)
	}
}

// workingOn is works with something done in each turn once its text is there.
func (w *world) workingOn(long time.Duration, does func()) (turns int) {
	w.t.Helper()
	for end := w.h.Clock.Now().Add(long); w.h.Clock.Now().Before(end) && turns < 20; w.h.Advance(5 * time.Second) {
		if len(w.lines) == 0 {
			continue
		}
		w.lineTaken("notes", "n1")
		w.lines = nil
		turns++
		w.ack("notes", "n1")
		does()
		w.h.Advance(time.Second)
		w.turnEnds("notes", "n1")
	}
	return turns
}

// A question whose turn fails each time is asked ever more seldom, and then no more.
func TestAQuestionThatIsLostEachTimeIsNotAskedForEver(t *testing.T) {
	t.Parallel()
	for _, shown := range []bool{false, true} {
		t.Run(fmt.Sprintf("shown %v", shown), func(t *testing.T) {
			t.Parallel()
			w := lineWorld(t, listWith(`way = "ask_first"`))
			w.mustSend("w1", "notes", "x")
			var at []time.Duration
			began := w.h.Clock.Now()
			for end := began.Add(5 * 24 * time.Hour); w.h.Clock.Now().Before(end); {
				if len(w.lines) == 0 {
					if next, ok := w.h.Clock.Next(); ok && next.Before(end) {
						w.h.AdvanceTo(next)
					} else {
						w.h.AdvanceTo(end)
					}
					continue
				}
				at = append(at, w.h.Clock.Now().Sub(began).Round(time.Minute))
				w.lineTaken("notes", "n1")
				w.lines = nil
				if shown {
					w.box("notes", "n1")
				}
				w.h.Advance(time.Second)
				w.fails("notes", "n1", "server_error")
			}
			if len(at) < 3 || len(at) > 7 || at[1] < time.Hour {
				t.Errorf("shown %v: asked at %v", shown, at)
			}
		})
	}
}

// The user's acts begin anew: a list that is changed, whatever was tried before it.
func TestAChangedListTriesAnew(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, listWith(`way = "automatic"`))
	id := w.mustSend("w1", "notes", "the build is red")
	if err := w.c.Tx(func(tx *store.Tx) error {
		for range 9 {
			if err := tables.SetTried(tx, plan.KindDelivery, "n1", w.h.Clock.Now(), id); err != nil {
				return err
			}
		}
		return tables.DropRows(tx, plan.KindDelivery, "n1")
	}); err != nil {
		t.Fatal(err)
	}
	w.lines = nil
	if n := w.works(time.Hour, "", nil); n != 0 || w.next(id) != "next_turn" {
		t.Fatalf("%d turns, %s", n, w.next(id))
	}
	w.settings(w.h.Layout.HostSettings, "defaults.deliver = [{way = \"automatic\", session = \"notes/1\", label = [\"x\"]}, {way = \"automatic\", session = \"notes/1\"}]\n")
	if n := w.works(time.Minute, "", nil); n != 1 {
		t.Errorf("%d turns once the list was changed", n)
	}
	w.want("then", id, "read")
}

// While it waits for its next try, a message says when that is.
func TestAMessageSaysWhenItIsTriedAgain(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "")
	id := w.mustSend("w1", "notes", "x")
	w.settings(w.h.Layout.HostSettings, listWith(`way = "automatic"`))
	if got := w.next(id); got != "automatic" {
		t.Errorf("with its line on its way: %s", got)
	}
	if err := w.c.Tx(func(tx *store.Tx) error {
		return errors.Join(tables.SetTried(tx, plan.KindDelivery, "n1", w.h.Clock.Now(), id), tables.DropRows(tx, plan.KindDelivery, "n1"))
	}); err != nil {
		t.Fatal(err)
	}
	if got := w.read(id); w.next(id) != "scheduled 4m0s" || !strings.Contains(got.Why, "it tries less and less often, then stops. It also comes in with your next message in its session") {
		t.Errorf("%s, %q", w.next(id), got.Why)
	}
}

// Openings that fail one after the other for the same message, whatever says that it is to
// have one: with the clock set back the item seems to be set anew each time.
func TestOpeningsThatFailEndByThemselves(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, intoNew)
	w.h.Clock.SetBack(24 * time.Hour)
	w.restart()
	w.mustSend("w1", "notes", "x")
	for end := w.h.Clock.Now().Add(3 * time.Hour); w.h.Clock.Now().Before(end) && len(w.asks) < 20; w.h.Advance(5 * time.Second) {
		if n := len(w.asks); n > 0 && !w.asks[n-1].over {
			w.notOpen(w.asks[n-1])
		}
	}
	w.wantAsked(1, "each fails")

	// The same where what became of it is lost each time.
	w = lineWorld(t, intoNew)
	id := w.mustSend("w1", "notes", "x")
	for end := w.h.Clock.Now().Add(3 * time.Hour); w.h.Clock.Now().Before(end) && len(w.asks) < 20; w.h.Advance(5 * time.Second) {
		if s := w.asks[len(w.asks)-1]; !s.over {
			s.over = true
			w.tells(s)
			if err := w.c.Tx(func(tx *store.Tx) error { return handover.Forget(tx, id) }); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n := len(w.asks); n < 2 || n > 5 {
		t.Errorf("%d openings in three hours", n)
	}
}

// Set back without a start of the warden, the clock holds nothing up for as long.
func TestAClockThatIsSetBackHoldsNothingUp(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, listWith(`way = "automatic"`))
	w.h.Clock.SetBack(24 * time.Hour)
	id := w.mustSend("w1", "notes", "x")
	if n := w.works(5*time.Minute, "", nil); n != 1 {
		t.Errorf("%d turns", n)
	}
	w.want("then", id, "read")
}

// Two sessions that hand one message to each other end by themselves too.
func TestAMessageThatIsHandedToAndFroComesToRest(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "defaults.deliver = [{way = \"automatic\"}]\n")
	id, turns := w.mustSend("n1", "w1", "x"), 0
	for end := w.h.Clock.Now().Add(3 * time.Hour); w.h.Clock.Now().Before(end) && turns < 20; w.h.Advance(5 * time.Second) {
		if len(w.lines) == 0 {
			continue
		}
		at, to, folder := "n1", "w1", "notes"
		if strings.HasPrefix(w.lines[len(w.lines)-1], "w1 ") {
			at, to, folder = "w1", "n1", "web"
		}
		w.lineTaken(folder, at)
		w.lines = nil
		turns++
		w.ack(folder, at)
		if _, err := w.tool(folder, at, inbox.OpReassign, inbox.ReassignArgs{ID: id, To: to}); err != nil {
			t.Fatal(err)
		}
		w.h.Advance(time.Second)
		w.turnEnds(folder, at)
	}
	if turns < 3 || turns > 10 {
		t.Errorf("%d turns in three hours", turns)
	}
}

// A line that could not be written spent nothing and does not count.
func TestALineThatCouldNotBeWrittenIsNoTry(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, listWith(`way = "automatic"`))
	w.deaf = true
	id := w.mustSend("w1", "notes", "x")
	w.h.Advance(2 * time.Hour)
	w.deaf = false
	if n := w.works(5*time.Hour, "", nil); n != 1 { // by then the session is tried seldom
		t.Errorf("%d turns once it can be written", n)
	}
	w.want("then", id, "read")
}
