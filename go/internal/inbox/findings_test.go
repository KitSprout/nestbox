package inbox_test

import (
	"testing"
	"time"

	"nestbox/internal/core/records"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
)

// The hook of a session that is open again waits some milliseconds before Claude Code's own
// record says that it is idle: what waited for it comes in once that says so, and not after
// the time for which a session at work is left alone.
func TestWhatWaitedComesInOnceTheRecordSaysThatItsSessionIsIdle(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.stop("n1")
	w.h.Advance(time.Minute)
	w.mustSend("w1", "n1", "the build is red")
	w.h.Advance(5 * time.Minute)
	w.wantWakes(0, 0, "while it is not open")
	w.status["n1"] = ""
	w.talks["n1"] = records.Talk{Signalled: w.h.Clock.Now()}
	w.resume("n1")
	w.waits("notes", "n1", 702, 70)
	w.h.Advance(10 * time.Millisecond)
	w.wantWakes(0, 0, "before its record says so")
	w.status["n1"] = "idle"
	w.h.Advance(2 * time.Second)
	w.wantWakes(1, 0, "once it does")

	// One that goes on being in another state is looked at seldom.
	w = lineWorld(t, automatic)
	w.waits("notes", "n1", 701, 70)
	w.status["n1"] = ""
	w.talks["n1"] = records.Talk{Signalled: w.h.Clock.Now()}
	was := w.reads
	w.mustSend("w1", "n1", "x")
	w.h.Advance(time.Hour)
	if n := w.reads - was; n > 90 {
		t.Errorf("Claude Code's record was read %d times in an hour", n)
	}
}

// The sender of a message is told of its answer by what holds for its own session, though no
// message and no item names that yet.
func TestTheSenderIsToldOfItsAnswerByWhatItsOwnSessionTakes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "defaults.deliver = [{way = \"automatic\"}]\n"})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	w.closed["notes"] = true // it takes no line, but a hook waits there
	w.waits("notes", "a", 701, 70)
	w.h.Advance(2 * time.Minute)
	text, err := w.send2("notes", "a", "web/1", "which one?")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, text, "An answer comes in here as soon as this session can take it.")
}

// A message for a new session where the settings let nothing in from outside waits, and every
// answer says so.
func TestAMessageThatTheSettingsKeepOutIsSaidToWait(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, intoNew)
	w.shut["notes"] = true
	r, err := w.send("w1", "notes", "x")
	if err != nil {
		t.Fatal(err)
	}
	if r.Next == nil || r.Next.What != extform.NextKeptOut || r.Delivery != "waits" {
		t.Errorf("the answer: %+v", r)
	}
	if says := r.Next.Says(time.UTC); says != "it waits: Claude Code's settings for its folder let nothing begin a turn there" {
		t.Errorf("in words: %s", says)
	}
	if got := w.next(r.ID); got != "kept_out" {
		t.Errorf("the list: %s", got)
	}
	w.wantAsked(0, "kept out")
	delete(w.shut, "notes")
	w.h.Advance(time.Minute)
	w.mustSend("w1", "notes", "y")
	w.wantAsked(2, "let in again")
}

// A session whose process is gone is not open, though it is active: nothing is sent there, and
// its message waits until it is open again.
func TestAMessageForASessionWithoutAProcessWaitsUntilItIsOpen(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	runs := func(since time.Time) {
		for i := range w.sessions {
			if w.sessions[i].ID == "n1" {
				w.sessions[i].NoProcess = since
			}
		}
	}
	runs(w.h.Clock.Now())
	id := w.mustSend("w1", "n1", "the build is red")
	w.h.Advance(6 * time.Hour)
	w.wantWakes(0, 0, "without a process")
	if got := w.next(id); got != "when_open" {
		t.Errorf("next: %s", got)
	}
	runs(time.Time{})
	w.waits("notes", "n1", 702, 70)
	w.h.Advance(time.Second)
	w.wantWakes(1, 0, "open again")
}

// One that Claude Code was told to open first, that did open, and whose process ended later:
// it waits for the user to open it, and does not count as one that never came.
func TestASessionThatWasOpenedFirstAndWasKilledSinceIsNotGone(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	start := w.h.Clock.Now()
	w.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("notes"), State: ipc.StateRunning, PID: 900, Start: start})
	w.named = map[string]records.Named{"notes": {"n1": start.Add(30 * time.Second)}}
	w.h.Advance(time.Hour)
	for i := range w.sessions {
		if w.sessions[i].ID == "n1" {
			w.sessions[i].NoProcess = w.h.Clock.Now()
		}
	}
	id := w.mustSend("w1", "n1", "x")
	if got := w.next(id); got != "when_open" {
		t.Errorf("next: %s", got)
	}
}
