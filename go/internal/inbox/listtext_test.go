package inbox

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"nestbox/internal/events"
)

// The list's TEXT is an event's sentence whole and a message's body on one
// line, cut to its first inboxTextChars characters: the cut is the row's
// content, in the JSON, the plain form and a session's tool list alike;
// inbox read gives the body whole.
func TestAListRowCarriesAnEventWholeAndAMessagesFirstCharacters(t *testing.T) {
	t.Parallel()
	if inboxTextChars != 200 {
		t.Fatalf("inbox_text_chars is %d", inboxTextChars)
	}
	ev := eventRow(events.Event{ID: 3, Code: "folder_down", Started: time.Date(2026, 12, 17, 10, 8, 0, 0, time.UTC),
		What: "A new conversation in journal could not start.", ToDo: "Run 'nestbox logs --folder journal' to see why."}, "studio")
	if want := "folder_down: A new conversation in journal could not start: run 'nestbox logs --folder journal' to see why."; ev.Text != want {
		t.Errorf("the event's row text %q, want %q", ev.Text, want)
	}
	short := "a short body\non two lines"
	if row := listRow(record{Message: Message{ID: "msg-1", Body: short}}); row.Text != "a short body on two lines" {
		t.Errorf("a short message's row text %q", row.Text)
	}
	body := strings.Repeat("word ", 60) + "\nand a second line"
	msg := listRow(record{Message: Message{ID: "msg-2", Body: body}})
	if n := utf8.RuneCountInString(strings.TrimSuffix(msg.Text, "...")); n > inboxTextChars || n < inboxTextChars-5 ||
		!strings.HasSuffix(msg.Text, "word...") || strings.Contains(msg.Text, "second") {
		t.Errorf("a long message's row text (%d characters) %q", n, msg.Text)
	}
	if msg.Body != body {
		t.Error("the row's body is cut")
	}
	text := listText(ListReply{Messages: []Row{ev, msg}})
	if !strings.Contains(text, ev.Text) || !strings.Contains(text, msg.Text) {
		t.Errorf("the tool's list does not give the rows' text:\n%s", text)
	}
}
