package inbox_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"nestbox/internal/inbox"
	"nestbox/internal/store"
)

func (w *world) inDB(query string, args ...any) {
	w.t.Helper()
	if err := w.c.Tx(func(tx *store.Tx) error { _, err := tx.Exec(query, args...); return err }); err != nil {
		w.t.Fatal(err)
	}
}

// stepsOf is what the database has of a message's history.
func (w *world) stepsOf(id string) (text string) {
	w.t.Helper()
	if err := w.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT steps FROM inbox_history WHERE msg_id = ?`, id).Scan(&text)
	}); err != nil {
		w.t.Fatal(err)
	}
	return text
}

// around has the extension claim the message and mark it unread, from times on, up to to.
func (x *contract) around(id string, from, to int) {
	x.w.t.Helper()
	for i := from; i < to; i++ {
		if a := x.ask(fmt.Sprint("c-", i), "inbox_claim", `{"message_id": "`+id+`"}`); a.Error != nil {
			x.w.t.Fatal(a.Error)
		}
		if a := x.ask(fmt.Sprint("m-", i), "inbox_mark", `{"message_id": "`+id+`", "state": "unread"}`); a.Error != nil {
			x.w.t.Fatal(a.Error)
		}
	}
}

// longSince gives the message as many rounds of around more as if they had been before the
// last one: each writes to the disk, so that many of them take seconds.
func (x *contract) longSince(id string, rounds int) {
	x.w.t.Helper()
	var steps []json.RawMessage
	if err := json.Unmarshal([]byte(x.w.stepsOf(id)), &steps); err != nil {
		x.w.t.Fatal(err)
	}
	last := steps[len(steps)-2:]
	for range rounds {
		steps = append(steps, last...)
	}
	b, err := json.Marshal(steps)
	if err != nil {
		x.w.t.Fatal(err)
	}
	x.w.inDB(`UPDATE inbox_history SET steps = ? WHERE msg_id = ?`, string(b), id)
}

// A program that claims its item and marks it unread, over and over, makes no round slower
// than the one before: the history that is written with each has an end. A request that comes
// again is still known.
func TestAnItemMarkedOverAndOverHasAHistoryWithAnEnd(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true, folders: toFirst})
	w.open("a", "notes", "1")
	x := w.sender("desk", "", "message")
	id := w.mustSend("a", "extension:desk", "one")
	x.around(id, 0, 1)
	x.longSince(id, 49) // it is at its end: the first step and 100 more
	x.around(id, 1, 5)
	early := len(w.stepsOf(id))
	x.around(id, 5, 15)
	if late := len(w.stepsOf(id)); late > early+300 {
		t.Errorf("the history takes %d bytes after 64 rounds, %d after 54", late, early)
	}
	x.ask("c-last", "inbox_claim", `{"message_id": "`+id+`"}`)
	x.ask("m-14", "inbox_mark", `{"message_id": "`+id+`", "state": "unread"}`)
	if s := w.state(id); s != "read" {
		t.Errorf("a request that comes again is carried out again: %s", s)
	}
	if r := w.read(id); len(r.Steps) != 101 || r.Steps[0].What != "written" || r.Steps[1].LeftOut != 29 {
		t.Errorf("%d steps, %+v", len(r.Steps), r.Steps[:2])
	}
}

// What a history of an earlier version holds beyond that stays readable, and goes with its
// next step.
func TestALongHistoryOfAnEarlierVersionIsReadAndGoesOn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.open("a", "notes", "1")
	id := w.mustSend("a", "web", "one")
	steps := []string{`{"at": "2026-12-01T00:00:00Z", "what": "written", "by": "box/notes/1", "state": "unread"}`}
	for i := range 3000 {
		steps = append(steps, fmt.Sprintf(`{"at": "2026-12-01T00:00:00Z", "what": "state", "by": "terminal", "state": "%s"}`, []string{"read", "unread"}[i%2]))
	}
	w.inDB(`UPDATE inbox_history SET steps = ? WHERE msg_id = ?`, "["+strings.Join(steps, ",")+"]", id)
	if r := w.read(id); len(r.Steps) != 3001 || r.Steps[1].LeftOut != 0 {
		t.Errorf("%d steps are read", len(r.Steps))
	}
	w.mark(id, "read")
	if r := w.read(id); len(r.Steps) != 101 || r.Steps[0].What != "written" || r.Steps[1].LeftOut != 2901 || r.Steps[100].State != "read" {
		t.Errorf("after one more: %d steps, %+v", len(r.Steps), r.Steps[1])
	}
}

// An answer handed over to an extension is a message for it, however long ago that was and
// though what it answers is gone.
func TestAnAnswerHandedOverLongAgoIsStillAMessage(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true, folders: toFirst})
	w.open("a", "notes", "1")
	x := w.sender("desk", "", "message", "reply")
	first := w.mustSend("a", "notes", "question")
	id := w.mustSend("a", "notes", "answer")
	w.inDB(`UPDATE inbox_messages SET kind = 'reply', reply_to = ? WHERE id = ?`, first, id)
	if _, e := w.tool("notes", "a", "inbox_reassign", inbox.ReassignArgs{ID: id, To: "extension:desk"}); e != nil {
		t.Fatal(e)
	}
	w.inDB(`DELETE FROM inbox_messages WHERE id = ?`, first)
	x.around(id, 0, 1)
	x.longSince(id, 50)
	x.around(id, 1, 2)
	if _, l := x.list(`{}`); len(l.Rows) != 1 || l.Rows[0].Kind != "message" {
		t.Errorf("listed as %+v", l.Rows)
	}
}
