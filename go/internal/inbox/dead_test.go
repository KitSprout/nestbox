package inbox_test

import (
	"testing"
	"time"
)

// A session whose process is gone, while Claude Code's record still has it idle, holds up its
// own lines alone: those of the others go at once, by either way and for whatever they are.
func TestASessionThatCannotBeReachedHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		set  string
		hook bool // one waits in the other session
	}{
		"a delivery by a wake": {`defaults.deliver = [{way = "automatic"}]`, true},
		"a delivery by a line": {`defaults.deliver = [{way = "automatic"}]`, false},
		"a question by a wake": {`defaults.deliver = [{way = "ask_first"}]`, true},
		"a question by a line": {`defaults.deliver = [{way = "ask_first"}]`, false},
		"a notice by a wake":   {"defaults.deliver = [{from = \"entry\", way = \"automatic\"}]\ninbox.notice.way = \"automatic\"\ninbox.notice.show_in = \"notes/2\"", true},
		"a notice by a line":   {"defaults.deliver = [{from = \"entry\", way = \"automatic\"}]\ninbox.notice.way = \"automatic\"\ninbox.notice.show_in = \"notes/2\"", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, opt{settings: c.set + "\n"})
			w.open("e", "entry", "1")
			w.open("w1", "web", "1")
			w.open("gone", "notes", "1")
			w.open("n2", "notes", "2")
			w.status["gone"], w.status["n2"], w.dead["gone"] = "idle", "idle", true
			w.h.Advance(2 * time.Minute)
			waits := func() {
				if c.hook {
					w.waits("notes", "n2", 702, 70)
				}
			}
			waits()
			w.mustSend("e", "gone", "for the one that is gone")
			w.h.Advance(time.Second)
			if len(w.refused) != 1 {
				t.Fatalf("refused %d times", len(w.refused))
			}
			from := "e"
			if len(c.set) > 60 {
				from = "w1" // which no item brings in: the notice tells of it
			}
			if from == "w1" {
				w.mustSend(from, "notes", "x")
			} else {
				w.mustSend(from, "n2", "x")
			}
			w.h.Advance(2 * time.Second)
			if n := len(w.lines) + len(w.wakes); n != 1 {
				t.Errorf("the other was given %d lines within 2 seconds: %q %q", n, w.lines, w.wakes)
			}
		})
	}
}

// It is tried again ever more seldom, and at once after a start of its service or once it has
// shown itself; its messages come in at the user's next turn there all the while.
func TestASessionThatCannotBeReachedIsTriedMoreAndMoreSeldom(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: `defaults.deliver = [{way = "automatic"}]` + "\n"})
	w.open("e", "entry", "1")
	w.open("gone", "notes", "1")
	w.status["gone"], w.dead["gone"] = "idle", true
	w.h.Advance(2 * time.Minute)
	id := w.mustSend("e", "gone", "x")
	w.h.Advance(10 * 24 * time.Hour)
	if n := len(w.refused); n < 10 || n > 20 {
		t.Errorf("tried %d times in ten days", n)
	}
	for i := 2; i < len(w.refused); i++ {
		if was, is := w.refused[i-1].Sub(w.refused[i-2]), w.refused[i].Sub(w.refused[i-1]); is < was-time.Minute {
			t.Errorf("after %s again after %s", was, is)
		}
	}
	if len(w.seen) != 0 {
		t.Errorf("told of the version, which has nothing to do with it: %q", w.seen)
	}
	if got := w.read(id); got.State != "unclaimed" || w.next(id) != "next_turn" || got.Why == "" {
		t.Errorf("the message: %s, next %s, why %q", got.State, w.next(id), got.Why)
	}
	delete(w.dead, "gone")
	contains(t, w.prompt("notes", "gone", "good morning"), "x")
	w.ack("notes", "gone")
	w.want("at the user's turn", id, "read")
	w.turnEnds("notes", "gone")
	w.mustSend("e", "gone", "y")
	w.h.Advance(31 * time.Second)
	if len(w.lines) != 1 {
		t.Errorf("after it showed itself: %q", w.lines)
	}
}
