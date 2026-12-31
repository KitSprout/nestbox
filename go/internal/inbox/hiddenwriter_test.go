package inbox_test

import (
	"fmt"
	"testing"

	"nestbox/internal/inbox"
	"nestbox/internal/manifest/envelope"
)

// An extension that writes to a session of an account that is not in use is told so, with the
// answer, when it asks again and when the same request comes again; where nothing brings the
// message in, it is told that. Nobody else is told of the message, and once the account is in
// use it comes in as it would have.
func TestAnExtensionIsToldThatTheSessionItWritesToBelongsToAnotherAccount(t *testing.T) {
	t.Parallel()
	for way, c := range map[string]struct{ then, delivery, status string }{
		"next_turn": {"other_account", "subscribed", "unread other_account"},
		"automatic": {"other_account", "subscribed", "unread other_account"},
		"ask_first": {"other_account", "subscribed", "unread other_account"},
		"manual":    {"manual", "waits", "unread manual"},
	} {
		w := started(t, opt{keep: true, folders: folderOf("notes", `{way = "`+way+`"}`)})
		w.account("A")
		w.open("a", "notes", "1")
		w.of("a", "A")
		w.open("b", "notes", "2")
		w.of("b", "B")
		x, y := w.sender("relay", "", "message", "reply"), w.sender("backup", "")
		w.account("B")
		const body = `{"text": "hi", "to": "notes/1", "source_msg_id": "m-1"}`
		for _, request := range []string{"r-1", "r-1", "r-2"} { // as its answer was lost, and as it was forgotten
			a := x.sends(request, body)
			if got := fmt.Sprint(a.Delivery, " ", next(a.Next)); got != c.delivery+" "+c.then {
				t.Errorf("%s, %s: answered %q", way, request, got)
			}
		}
		id := x.sends("r-1", body).MessageID
		if got := x.status("message_id", id); got != c.status {
			t.Errorf("%s: it stands as %q", way, got)
		}
		if got := y.status("message_id", id); got != "not_found" {
			t.Errorf("%s: another extension is told %q", way, got)
		}
		if l := w.list(inbox.ListArgs{All: true, Folder: "*"}); len(l.Messages) != 0 {
			t.Errorf("%s: listed: %v", way, ids(l))
		}
		if _, e := w.tool("notes", "b", inbox.OpRead, inbox.IDArgs{ID: id}); e == nil || e.Code != "not_found" {
			t.Errorf("%s: read by a session of the other account: %+v", way, e)
		}
		w.account("A")
		if way == "next_turn" {
			if got := x.status("message_id", id); got != "unread next_turn" {
				t.Errorf("with its account in use: %q", got)
			}
			contains(t, w.turn("notes", "a"), id)
		}
	}
}

func next(n *envelope.Next) string {
	if n == nil {
		return "none"
	}
	return n.Action
}
