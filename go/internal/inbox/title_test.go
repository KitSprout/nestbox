package inbox_test

import (
	"errors"
	"strings"
	"testing"

	"nestbox/internal/inbox"
)

func titled(title string) func(*inbox.Draft) { return func(d *inbox.Draft) { d.Title = title } }

// A message's title stands wherever the message does: in what its session is given, in the
// lists, in what its sender sees, and in the answer to it, which names it by that.
func TestAMessagesTitleStandsWhereverTheMessageDoes(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	w.settings(w.h.Layout.FolderSettings, folderOf("notes", nextTurn)+folderOf("web", nextTurn))
	with := w.mustSend("s", "box/notes/1", "the third chapter\nis ready", titled(`Chapter "three"`))
	bare := w.mustSend("s", "box/notes/1", "and the fourth")
	text := w.turn("notes", "a")
	contains(t, text, "[nestbox message "+with+" from web/1 · type: request from a peer session · title: \"Chapter \\\"three\\\"\"]")
	contains(t, text, "[nestbox message "+bare+" from web/1 · type: request from a peer session]")
	w.ack("notes", "a")
	if r := w.read(with); r.Title != `Chapter "three"` || w.read(bare).Title != "" {
		t.Errorf("read: %q", r.Title)
	}
	status, _ := w.tool("web", "s", "inbox_sent_status", map[string]any{})
	contains(t, status, `"Chapter \"three\""`)
	contains(t, status, `"and the fourth"`)

	for id, names := range map[string]string{with: `Chapter \"three\"`, bare: "and the fourth"} {
		if _, err := w.tool("notes", "a", "inbox_reply", map[string]any{"id": id, "text": "thanks", "title": "Re"}); err != nil {
			t.Fatal(err)
		}
		contains(t, w.turn("web", "s"), `· title: "Re" · reply to `+id+` "`+names+`"]`)
		w.ack("web", "s")
	}
}

// A title is one line of at most 100 characters; another is refused as too large, whole, and
// nothing is written.
func TestATitleOfMoreThanALineOrTooLongIsRefused(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	for _, title := range []string{"two\nlines", "two\u2028lines", "two\rlines", strings.Repeat("\u4e09", 101)} {
		_, err := w.send("s", "box/notes/1", "x", titled(title))
		var why *inbox.Refusal
		if !errors.As(err, &why) || why.Reason != inbox.ReasonSize || !strings.Contains(why.Message, "title") {
			t.Errorf("%q: %v", title, err)
		}
	}
	if n := w.list(inbox.ListArgs{All: true}).Total; n != 0 {
		t.Errorf("%d messages were written", n)
	}
	w.mustSend("s", "box/notes/1", "x", titled(strings.Repeat("\u4e09", 100)))
	if _, err := w.tool("web", "s", "inbox_send", map[string]any{"to": []string{"notes", "entry"}, "text": "x", "title": "a\nb"}); err == nil {
		t.Error("the tool took a title of two lines")
	}
}
