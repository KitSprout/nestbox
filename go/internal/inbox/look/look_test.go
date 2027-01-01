package look

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/textfmt"
)

var (
	at   = time.Date(2026, 12, 30, 15, 53, 40, 0, time.UTC)
	rest = func(id string) string { return "whole: read " + id }
	most = Limits{Width: 40, Lines: 3, Chars: 60}
)

// wide is n wide characters.
func wide(n int) string { return strings.Repeat("\u6587", n) }

func TestAMessageWithEverythingThatCanStandThere(t *testing.T) {
	t.Parallel()
	m := Message{ID: "msg-1", Device: "laptop", Extension: "relay", Name: "Amy", Address: "person:amy", At: at, Group: "The\nteam\x07", Title: "Where the pictures go",
		Answers: "Layout of chapter three", Labels: []string{"docs", "very urgent"}, Text: "At three.\nOr later.\n"}
	want := "\U0001F4EC Inbox (laptop:relay)\nFrom: Amy\n  person:amy · 2026-12-30 15:53\nGroup: The team\nTitle: Where the pictures go\n" +
		"Reply: Layout of chapter three\n#docs #very-urgent\n\nAt three.\nOr later."
	if got := Whole(m, most, rest); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := strings.Join(Head(m, Limits{Bare: true}), "\n"); got != want[:strings.Index(want, "\nGroup")] || Whole(m, Limits{Width: 40, Bare: true}, rest) != got {
		t.Errorf("of one that is not told:\n%s", got)
	}
}

func TestALineStandsOnlyWhereItHasSomething(t *testing.T) {
	t.Parallel()
	for want, m := range map[string]Message{
		"\U0001F4EC Inbox\nFrom: docs/1\n  2026-12-30 15:53\n\nx":                         {Address: "docs/1", At: at, Text: "x"},
		"\U0001F4EC Inbox (studio)\nFrom: docs/1\n  2026-12-30 15:53\n\nx":                {Device: "studio", Name: "docs/1", Address: "docs/1", At: at, Text: "x"},
		"\U0001F4EC Inbox (relay)\nFrom: Setup\n  docs/1 · 2026-12-30 15:53\n\nx":         {Extension: "relay", Name: "docs/1 Setup", Address: "docs/1", At: at, Text: "x"},
		"\U0001F4EC Inbox\nFrom: docs/12 Setup\n  docs/1 · 2026-12-30 15:53\n\nx":         {Name: "docs/12 Setup", Address: "docs/1", At: at, Text: "x"},
		"\U0001F4EC Inbox\nFrom: Setup two\n  docs/1 · 2026-12-30 15:53\nTitle: A b\n\nx": {Name: "Setup\ntwo", Address: "docs/1", At: at, Title: "A\n\n b", Text: "x", Labels: []string{" "}},
	} {
		if got := Whole(m, most, rest); got != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}
	}
}

// No line of the head is wider than it may be, but for an address, which is never cut.
func TestTheHeadKeepsToItsWidth(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 60)
	m := Message{Name: wide(30), Address: "person:" + long, At: at, Title: wide(50), Answers: strings.Repeat("some words ", 20), AnswersWords: true,
		Labels: []string{wide(9), wide(9), wide(9)}}
	lines := Head(m, most)
	want := []string{"\U0001F4EC Inbox", "From: " + wide(16) + "…", "  person:" + long, "  2026-12-30 15:53", "Title: " + wide(16) + "…",
		"Reply: some words some words some words", "  some words some words some words some…", "#" + wide(9) + " #" + wide(9) + "…"}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	for _, l := range lines {
		if textfmt.DisplayWidth(l) > most.Width && !strings.Contains(l, long) {
			t.Errorf("%d columns: %s", textfmt.DisplayWidth(l), l)
		}
	}
	m.Answers, m.AnswersWords = wide(60), false // a title has one line
	if lines := Head(m, most); lines[5] != "Reply: "+wide(16)+"…" || len(lines) != 7 {
		t.Errorf("the title answered: %q", lines[5:])
	}
	m.Answers, m.AnswersWords = wide(60), true // words without a space between
	if lines := Head(m, most); lines[5] != "Reply: "+wide(16) || lines[6] != "  "+wide(18)+"…" {
		t.Errorf("the words answered: %q", lines[5:])
	}
	m.Group = wide(50)
	if lines := Head(m, most); lines[4] != "Group: "+wide(16)+"…" {
		t.Errorf("the group: %q", lines[4])
	}
	m.Group = ""
	if lines := Head(m, Limits{}); lines[1] != "From: "+wide(30) || len(lines) != 6 {
		t.Errorf("without a width: %q", lines)
	}
}

func TestALongTextIsCutAndSaysWhereTheRestIs(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"1\n2\n3":                     "1\n2\n3",
		"1\n2\n3\n\n":                 "1\n2\n3",
		"1\n2\n3\n4":                  "1\n2\n3\n… whole: read msg-1",
		strings.Repeat("x", 61):       strings.Repeat("x", 60) + "\n… whole: read msg-1",
		"a\r\nb\u2028c":               "a\nb\nc",
		"a\x1b[31m\x00b\u202ec\td":    "a[31mbc    d",
		"[a](http://x) **b** `c` <d>": "[a](http://x) **b** `c` <d>",
	} {
		got := Whole(Message{ID: "msg-1", Address: "a", At: at, Text: text}, most, rest)
		if _, body, _ := strings.Cut(got, "\n\n"); body != want {
			t.Errorf("%q is shown as %q, want %q", text, body, want)
		}
	}
}
