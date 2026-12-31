package inbox_test

import (
	"strings"
	"testing"
	"time"
)

// starts holds how each line begins that the program was given since the last call.
func (x *talker) starts(when string, want ...string) {
	x.w.t.Helper()
	got := x.heard()
	ok := len(got) == len(want)
	for i := range want {
		ok = ok && strings.HasPrefix(got[i], want[i])
	}
	if !ok {
		x.w.t.Errorf("%s: its program got %q, want lines that begin with %q", when, got, want)
	}
}

// With a window an extension has several items at once. The opening of an event that it has is
// left to it when the event ends, whichever of them it is, and the end follows; one that
// waits behind the window goes with its end.
func TestAnEventThatEndsWhileTheWindowHasItsOpeningIsToldToItsEnd(t *testing.T) {
	t.Parallel()
	w := newChannelled(t)
	x := newTalker(w, "alarm", 2, false)
	x.kinds = []string{"message", bothEnds}
	x.agreed()
	x.opens()
	id := x.sends("a")
	x.starts("a message", "hello", "notice config_changed", "item a")
	w.down("notes")
	x.starts("the window has room", "item box, folder notes: ")
	w.down("web") // behind the window
	w.up("notes")
	w.up("web")
	x.starts("the window is full")
	x.acks(id["a"], "done")
	x.starts("the end of the one that it has", "item box, folder notes: ended")
	if got := w.items("unread"); len(got) != 2 {
		t.Errorf("what is left: %q", got)
	}
	for _, m := range w.items("unread") {
		x.acks(strings.Fields(m)[0], "done")
	}
	x.starts("the other was over before it was told")
	if got := w.items("unread"); len(got) != 0 {
		t.Errorf("still there: %q", got)
	}
}

// An item that the program claims by a request is its own from then on: its place in the
// window is free, and an acknowledgement that follows changes nothing.
func TestAClaimFreesThePlaceInTheWindow(t *testing.T) {
	t.Parallel()
	w := newChannelled(t)
	x := newTalker(w, "mail", 1, false)
	x.opens()
	id := x.sends("a", "b", "c")
	x.wants("one at a time", "hello", "item a")
	claims := func(of string) {
		t.Helper()
		if a := x.ask("r-"+of, "inbox_claim", `{"message_id": "`+id[of]+`"}`); a.Error != nil {
			t.Fatalf("claim: %+v", a.Error)
		}
		w.h.Settle()
	}
	claims("a")
	x.wants("claimed", "item b")
	x.acks(id["a"], "done")
	x.wants("a word on what it claimed")
	claims("c") // one that it was not given yet
	x.wants("b is still with it")
	x.acks(id["b"], "done")
	x.wants("nothing is left")
	w.h.Advance(time.Hour)
	x.wants("nor later")
	if got := w.stands(id, "a b c"); got != "a:read, b:read, c:read" {
		t.Error(got)
	}
}
