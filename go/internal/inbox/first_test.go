package inbox_test

import (
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
)

// names is what launch does once it has named the session of notes: until says by when it
// is open, zero while that is not known.
func (w *world) names(id string, until time.Time) {
	w.named = map[string]records.Named{"notes": {Session: id, Until: until}}
	w.c.Notify(core.NotifyFirstNamed, "notes")
	w.h.Settle()
}

// stopped is a world whose service of notes has stopped, with n1 and n2 open until then
// under account A, and with a message for n1 since.
func stoppedNotes(t *testing.T, after time.Duration) (w *world, id string) {
	t.Helper()
	w = newWorld(t, opt{folders: notes(`{way = "automatic"}`)})
	w.account("A")
	w.open("n2", "notes", "2")
	w.open("n1", "notes", "1")
	w.open("s", "web", "1")
	for _, s := range []string{"n1", "n2", "s"} {
		w.of(s, "A")
	}
	w.stop("n1")
	w.stop("n2")
	w.h.Advance(after)
	id = w.mustSend("s", "n1", "while it was stopped")
	return w, id
}

func TestAMessageComesIntoTheSessionThatItsServiceStartsWith(t *testing.T) {
	t.Parallel()
	for _, after := range []time.Duration{time.Minute, 5 * time.Hour} {
		w, id := stoppedNotes(t, after)
		if got := records.FirstSession(w.c, "notes"); got != "n1" {
			t.Fatalf("after %s first is %q", after, got)
		}
		w.names("n1", time.Time{})
		if got := w.next(id); got != "when_open" || w.why(id) != "" {
			t.Fatalf("after %s: next %s, %s", after, got, w.why(id))
		}
		w.names("n1", w.h.Clock.Now().Add(3*time.Minute))
		w.h.Advance(time.Minute)
		w.named = nil
		w.status["n1"] = "idle"
		w.resume("n1")
		w.h.Advance(time.Minute)
		w.ack("notes", "n1")
		if len(w.lines) != 1 {
			t.Errorf("after %s: lines %q", after, w.lines)
		}
	}
}

// One try for each start: a message for a session that did not open is the user's.
func TestAMessageForASessionThatDidNotOpenInTimeIsUnclaimed(t *testing.T) {
	t.Parallel()
	w, id := stoppedNotes(t, time.Minute)
	w.names("n1", w.h.Clock.Now().Add(3*time.Minute))
	w.h.Advance(3*time.Minute - time.Second)
	if got := w.why(id); got != "" {
		t.Fatalf("in time: %s", got)
	}
	w.h.Advance(time.Second)
	if got := w.why(id); got != "session_gone" {
		t.Errorf("not open in time: %q", got)
	}
	if got := records.FirstSession(w.c, "notes"); got != "" {
		t.Errorf("it is named again: %q", got)
	}
}
