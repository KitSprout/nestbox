package stored

import (
	"strings"
	"testing"
	"unicode/utf8"

	"nestbox/internal/inbox/form"
)

// The list's TEXT is a message's body on one line, cut to its first TextChars characters: the cut is the row's
// content, in the JSON, the plain form and a session's tool list alike;
// inbox read gives the body whole.
func TestAListRowCarriesAMessagesFirstCharacters(t *testing.T) {
	t.Parallel()
	if TextChars != 200 {
		t.Fatalf("inbox_text_chars is %d", TextChars)
	}
	short := "a short body\non two lines"
	if row := ListRow(Record{Message: form.Message{ID: "msg-1", Body: short}}); row.Text != "a short body on two lines" {
		t.Errorf("a short message's row text %q", row.Text)
	}
	body := strings.Repeat("word ", 60) + "\nand a second line"
	msg := ListRow(Record{Message: form.Message{ID: "msg-2", Body: body}})
	if n := utf8.RuneCountInString(strings.TrimSuffix(msg.Text, "...")); n > TextChars || n < TextChars-5 ||
		!strings.HasSuffix(msg.Text, "word...") || strings.Contains(msg.Text, "second") {
		t.Errorf("a long message's row text (%d characters) %q", n, msg.Text)
	}
	if msg.Body != body {
		t.Error("the row's body is cut")
	}
}
