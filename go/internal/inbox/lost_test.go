package inbox_test

import (
	"testing"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/inbox"
)

// A session that the backend has no more is told as one that has ended, and nothing waits
// for it as for one that Claude Code can take up again.
func TestWhatWaitsForASessionThatTheBackendHasNoMoreIsUnclaimedAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: toFirst})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("s", "web", "1")
	had, done := w.mustSend("s", "notes", "in its turn"), w.mustSend("s", "notes", "answered")
	w.h.Signal("notes", "a", decl.HookUserPromptSubmit, map[string]string{"prompt": "hello"})
	for _, id := range []string{had, done} {
		w.claim("notes", "a", id)
	}
	mustReply(t, w, "notes", "a", done, "done")
	addressed, byItem := w.mustSend("s", "notes/1", "to it"), w.mustSend("s", "notes", "by the item")
	w.h.Advance(time.Second)
	w.lose("a")
	w.want("given in the turn that it left", had, "broken_off")
	if r := w.read(done); r.State != "answered" {
		t.Errorf("answered: %s", r.State)
	}
	since := w.mustSend("s", "notes/1", "sent since")
	for name, id := range map[string]string{"addressed to it": addressed, "kept for it": byItem, "sent since": since} {
		w.want(name, id, "session_gone")
	}
	if n := w.unclaimed(); n != 4 {
		t.Errorf("%d are unclaimed, want 4", n)
	}
	w.claim("notes", "b", addressed)
	if r := w.read(addressed); r.State != "read" || r.Session != "b" {
		t.Errorf("claimed by another: %+v", r)
	}
	if l := ids(w.list(inbox.ListArgs{Unclaimed: true})); len(l) != 3 {
		t.Errorf("listed as unclaimed: %v", l)
	}
}

// The question that stood in it is over, and nestbox writes no line to it.
func TestAQuestionAndALineForASessionThatTheBackendHasNoMoreAreOver(t *testing.T) {
	t.Parallel()
	w, asks := asked(t)
	w.lose("n1")
	w.want("asked about there", asks, "session_gone")
	w.h.Advance(5 * time.Hour)
	w.wantLines(1, "after the question's own")

	w = lineWorld(t, automatic)
	id := w.mustSend("w1", "n1", "to one that goes")
	w.lines = nil
	w.lose("n1")
	if w.state(id) != "unclaimed" || w.why(id) != "session_gone" || w.read(id).Session != "n1" {
		t.Fatalf("%s, %s", w.state(id), w.why(id))
	}
	w.h.Advance(5 * time.Hour)
	w.wantLines(0, "to a session that is gone")
	w.want("hours later", id, "session_gone")
}
