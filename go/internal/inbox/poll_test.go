package inbox_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/inbox"
	"nestbox/internal/manifest/envelope"
)

// asker is a program that asks for the items of an extension; got is what it was given,
// nil while it waits.
type asker struct {
	got   []string
	items []envelope.Envelope
	at    time.Time
	gone  bool
}

func (w *world) polls(name string, limit int, wait time.Duration, began time.Time) *asker {
	a := &asker{}
	core.Extensions(w.c).(interface {
		Polled(name string, asks installed.Poll, done func([]envelope.Envelope, error))
	}).Polled(name, installed.Poll{Limit: limit, Wait: wait, Began: began, Gone: func() bool { return a.gone }}, func(items []envelope.Envelope, err error) {
		if a.got != nil || err != nil {
			w.t.Errorf("answered: %v, %v", a.got, err)
		}
		a.got, a.items, a.at = []string{}, items, w.h.Clock.Now()
		for _, e := range items {
			a.got = append(a.got, e.Body.(*envelope.Item).Text)
		}
	})
	w.h.Settle()
	return a
}

func (w *world) wantsAsked(when string, a *asker, want ...string) {
	w.t.Helper()
	if a.got == nil || !slices.Equal(a.got, want) {
		w.t.Errorf("%s: given %v, want %v", when, a.got, want)
	}
}

// fetches is an extension whose own program asks for its items, with no service.
func (w *world) fetches(name string) *talker {
	w.t.Helper()
	x := newTalker(w, name, 0, false)
	x.bare = true
	x.agreed()
	return x
}

func newAsked(t *testing.T) (*world, *talker) {
	t.Helper()
	w := newWorld(t, opt{extensions: true})
	w.programs()
	w.h.Advance(time.Minute)
	w.open("a", "notes", "1")
	return w, w.fetches("mail")
}

func TestWhatAProgramAsksForIsGivenInOrderUntilItIsAcknowledged(t *testing.T) {
	t.Parallel()
	w, x := newAsked(t)
	w.wantsAsked("nothing waits", w.polls("mail", 1, 0, time.Time{}))
	id := x.sends("a1", "a2", "a3", "a4")
	if got := w.stands(id, "a1 a2"); got != "a1:unread queued, a2:unread queued" || len(w.handed) > 0 {
		t.Errorf("before it asked: %s, run for %d", got, len(w.handed))
	}
	first := w.polls("mail", 2, 0, time.Time{})
	w.wantsAsked("two", first, "a1", "a2")
	if e := first.items[0]; e.Type != "item" || e.ID != id["a1"] {
		t.Errorf("the item: %+v", e)
	}
	w.wantsAsked("not acknowledged", w.polls("mail", 3, 0, time.Time{}), "a1", "a2", "a3")
	if !w.says("mail", id["a2"], "done") || !w.says("mail", id["a2"], "done") {
		t.Error("the word on an item is not known, or not twice")
	}
	w.h.Settle()
	if !w.says("mail", id["a1"], "later") {
		t.Error("later is not known")
	}
	w.h.Settle()
	w.wantsAsked("one is to come later", w.polls("mail", 3, 0, time.Time{}))
	if got := w.stands(id, "a1 a2 a3"); got != "a1:unread retry 1m0s, a2:read, a3:unread queued" {
		t.Error(got)
	}
	if w.says("mail", id["a1"], "done") || !w.says("mail", id["a1"], "later") {
		t.Error("another word while it waits is known, or the same is not")
	}
	waits := w.polls("mail", 3, 2*time.Minute, time.Time{})
	w.h.Advance(time.Minute)
	w.wantsAsked("its time has come, and nothing new goes with it", waits, "a1")
	w.says("mail", id["a1"], "done")
	w.h.Settle()
	// An item has no time for its word, and is given after a restart too.
	w.wantsAsked("the rest", w.polls("mail", 32, 0, time.Time{}), "a3", "a4")
	w.h.Advance(24 * time.Hour)
	w.h.Restart()
	if !w.says("mail", id["a3"], "done") || !w.says("mail", id["a3"], "done") || w.says("mail", id["a3"], "failed") {
		t.Error("the word on what the warden before gave")
	}
	w.h.Settle()
	w.wantsAsked("after a restart", w.polls("mail", 32, 0, time.Time{}), "a4")
	w.says("mail", id["a4"], "failed")
	w.h.Settle()
	w.h.Advance(time.Minute)
	w.wantsAsked("once more after a failure", w.polls("mail", 32, 0, time.Time{}), "a4")
	w.says("mail", id["a4"], "failed")
	w.h.Settle()
	if got := w.stands(id, "a1 a2 a3 a4"); got != "a1:read, a2:read, a3:read, a4:failed" {
		t.Error(got)
	}
	id = x.sends("b1")
	w.wantsAsked("one that nobody takes", w.polls("mail", 1, 0, time.Time{}), "b1")
	w.h.Advance(7 * 24 * time.Hour)
	w.wantsAsked("past its validity", w.polls("mail", 1, 0, time.Time{}))
	if w.state(id["b1"]) != "expired" || !w.says("mail", id["b1"], "done") || w.state(id["b1"]) != "read" {
		t.Errorf("taken after that: %s", w.state(id["b1"]))
	}
	w.h.Advance(time.Minute)
	id = x.sends("c1")
	w.wantsAsked("one more", w.polls("mail", 1, 0, time.Time{}), "c1")
	w.h.Restart()
	w.h.Advance(7 * 24 * time.Hour)
	if w.state(id["c1"]) != "expired" || w.says("mail", id["c1"], "later") || !w.says("mail", id["c1"], "done") || w.state(id["c1"]) != "read" {
		t.Errorf("taken after that and a restart: %s", w.state(id["c1"]))
	}
}

func TestAProgramThatAsksWaitsForAnItem(t *testing.T) {
	t.Parallel()
	w, x := newAsked(t)
	first, second := w.polls("mail", 1, 2*time.Minute, time.Time{}), w.polls("mail", 5, time.Minute, time.Time{})
	killed := w.polls("mail", 1, 2*time.Minute, time.Time{})
	last := w.polls("mail", 1, 2*time.Minute, time.Time{})
	if first.got != nil || second.got != nil {
		t.Fatal("answered without an item")
	}
	w.h.Advance(10 * time.Second)
	began := w.h.Clock.Now()
	id := x.sends("a1")
	w.wantsAsked("the first that asked", first, "a1")
	if second.got != nil || killed.got != nil || last.got != nil {
		t.Errorf("two at once were given the same: %v %v %v", second.got, killed.got, last.got)
	}
	w.wantsAsked("one that began before that and comes late", w.polls("mail", 1, 0, began))
	w.h.Advance(50 * time.Second)
	w.wantsAsked("its time is over", second)
	killed.gone = true
	id["a2"] = x.sends("a2")["a2"]
	w.wantsAsked("the one before it is gone", last, "a2")
	w.wantsAsked("whoever asks after that", w.polls("mail", 5, time.Minute, w.h.Clock.Now()), "a1", "a2")
	for _, i := range id {
		w.says("mail", i, "done")
	}
	w.h.Settle()
	// A hundred that ask at once get a hundred items, each one.
	var all []*asker
	for range 100 {
		all = append(all, w.polls("mail", 1, 2*time.Minute, time.Time{}))
	}
	seen := map[string]int{}
	for i := range 100 {
		if i == 50 { // no session may send more in a minute
			w.h.Advance(time.Minute)
		}
		w.mustSend("a", "extension:mail", fmt.Sprint("n", i))
	}
	w.h.Settle()
	for _, a := range all {
		seen[strings.Join(a.got, " ")]++
	}
	if len(seen) != 100 || seen[""] > 0 {
		t.Errorf("a hundred got %d different ones, %d none", len(seen), seen[""])
	}
}

// Items that a program asks for and those that a program is run for do not hold up each
// other; and when the way changes, what is with a program that asked goes the other way.
func TestTheWaysOfOneExtensionStandBesideEachOther(t *testing.T) {
	t.Parallel()
	w, x := newAsked(t)
	x.kinds = []string{`message, "label": "ask"`, `message, "run": ["./take.sh"]`}
	x.agreed()
	ask := w.mustSend("a", "extension:mail", "one", labelled("ask"))
	run := w.mustSend("a", "extension:mail", "two")
	if w.state(ask) != "unread" || w.state(run) != "read" {
		t.Errorf("asked for %s, run for %s", w.state(ask), w.state(run))
	}
	w.wantsAsked("the one", w.polls("mail", 5, 0, time.Time{}), "one")
	w.says("mail", ask, "later")
	w.h.Settle()
	if run = w.mustSend("a", "extension:mail", "three"); w.state(run) != "read" {
		t.Errorf("behind one that was put off: %s", w.state(run))
	}
	w.h.Advance(time.Minute)
	w.wantsAsked("once more", w.polls("mail", 5, 0, time.Time{}), "one")
	waits := w.polls("mail", 5, 2*time.Minute, w.h.Clock.Now().Add(-time.Second))
	x.kinds, x.bare, x.window = []string{"message"}, false, 1
	x.agreed()
	x.heard()
	x.opens()
	x.wants("now over a channel", "item one")
	x.acks(ask, "done")
	if w.state(ask) != "read" {
		t.Errorf("it is %s", w.state(ask))
	}
	w.h.Advance(2 * time.Minute)
	w.wantsAsked("nothing is asked for any more", waits)
}

func labelled(label string) func(*inbox.Draft) {
	return func(d *inbox.Draft) { d.Labels = []string{label} }
}

// A word on an item that was put off counts again once its wait is over, also before the
// program asks for it anew.
func TestAnItemThatWasPutOffCanBeTakenOnceItsWaitIsOver(t *testing.T) {
	t.Parallel()
	w, x := newAsked(t)
	id := x.sends("a1")["a1"]
	w.polls("mail", 1, 0, time.Time{})
	w.says("mail", id, "later")
	w.h.Advance(time.Minute)
	if !w.says("mail", id, "done") || w.state(id) != "read" {
		t.Errorf("it is %s", w.state(id))
	}
}

// Long items are given a few at a time, one at least; and an item given before the clock was
// set back is given to whoever asks then.
func TestAnAnswerHasRoomForSomeItemsAndOneAtLeast(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{extensions: true, hostClock: true, settings: "[messaging]\nmax_body_kb = 1500\n"})
	w.h.Advance(time.Minute)
	w.open("a", "notes", "1")
	x := w.fetches("mail")
	for _, c := range []string{"a", "b", "c"} {
		w.mustSend("a", "extension:"+x.name, strings.Repeat(c, 1500<<10))
		w.h.Advance(time.Second)
	}
	if a := w.polls("mail", 5, 0, time.Time{}); len(a.got) != 2 {
		t.Errorf("%d in one answer", len(a.got))
	}
	w.h.Clock.SetBack(time.Hour)
	if a := w.polls("mail", 1, 0, w.h.Clock.Now()); len(a.got) != 1 || a.got[0][0] != 'a' {
		t.Errorf("after the clock was set back: %d", len(a.got))
	}
}
