package inbox_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/inbox"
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
	for end := w.h.Clock.Now().Add(long); w.h.Clock.Now().Before(end); {
		if len(w.lines) == 0 || !strings.HasPrefix(w.lines[len(w.lines)-1], "n1 ") {
			w.lines = nil
			step := time.Second
			if long > 2*time.Hour {
				step = 20 * time.Second // the hook of a line comes in time
			}
			w.h.Advance(step)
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
				w.h.Call(coretest.HookOf("notes", "n1", "PostToolUse"), false, inbox.OpDelivered, inbox.DeliveredArgs{Event: "PostToolUse"})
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
	for _, way := range []string{"ask_first", "automatic"} {
		for _, restart := range []bool{false, true} {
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
			if got := w.read(id); got.Next == nil || got.Next.What != "next_turn" || !strings.Contains(got.Why, "begins no more of them") {
				t.Errorf("%s: %+v %q", name, got.Next, got.Why)
			}
			if text := w.prompt("notes", "n1", "hello"); !strings.Contains(text, "the build is red") {
				t.Errorf("%s: the user's turn: %q", name, text)
			}
		}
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
