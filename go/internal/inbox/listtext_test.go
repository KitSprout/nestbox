package inbox

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// The list's TEXT is a message's body on one line, cut to its first inboxTextChars characters: the cut is the row's
// content, in the JSON, the plain form and a session's tool list alike;
// inbox read gives the body whole.
func TestAListRowCarriesAMessagesFirstCharacters(t *testing.T) {
	t.Parallel()
	if inboxTextChars != 200 {
		t.Fatalf("inbox_text_chars is %d", inboxTextChars)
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
}
