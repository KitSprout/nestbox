package form

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/textfmt"
)

func TestAMessageReadAtATerminalIsItsListsColumnsAsLabelValueLinesThenItsText(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	data := []byte(`{"id":"msg-1","kind":"message","state":"unread","from":"a/web/1","to":"a/entry/1",` +
		`"created_at":"2026-12-16T09:00:40Z","body":"hi","steps":[{"at":"2026-12-16T09:00:40Z","what":"written"}]}`)
	if err := RenderRead(data, textfmt.New(&out, textfmt.Plain, 0)); err != nil {
		t.Fatal(err)
	}
	received := textfmt.Time(time.Date(2026, 12, 16, 9, 0, 40, 0, time.UTC), time.Local)
	want := "ID:        msg-1\nFrom:      a/web/1\nState:     unread\nTo:        a/entry/1\nReceived:  " + received + "\n\nhi\n"
	if got := out.String(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestAMessageReadShowsItsHistoryOnlyWhenItHoldsMoreThanTheWrite(t *testing.T) {
	t.Parallel()
	render := func(history string) string {
		var out strings.Builder
		data := []byte(`{"id":"msg-1","kind":"message","state":"read","from":"a/web/1","to":"a/entry/1",` +
			`"created_at":"2026-12-16T09:00:40Z","body":"hi","history":[` + history + `]}`)
		if err := RenderRead(data, textfmt.New(&out, textfmt.Plain, 0)); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	written := `{"at":"2026-12-16T09:00:40Z","what":"written","state":"unread","by":"a/web/1"}`
	if got := render(written); strings.Contains(got, "History") {
		t.Errorf("a history of only the write is shown:\n%s", got)
	}
	read := written + `,{"at":"2026-12-16T09:01:00Z","what":"state","state":"read","by":"a/entry/1"}`
	if got := render(read); !strings.Contains(got, "History") || !strings.Contains(got, "a/entry/1") {
		t.Errorf("a history with a read is not shown:\n%s", got)
	}
}

func TestAMessageReadNamesItsSessionsByAddressAndByIdOnlyWhenItHasNone(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	data := []byte(`{"id":"msg-1","kind":"message","state":"unclaimed","from":"a/web/1","to":"a/entry/1",` +
		`"created_at":"2026-12-16T09:00:40Z","body":"hi","session":"cse_x",` +
		`"unclaimed":{"reason":"broken_off","session":"cse_x","since":"2026-12-16T09:04:00Z"},` +
		`"looked":[{"session":"cse_x","at":"2026-12-16T09:02:00Z"},{"session":"cse_y","at":"2026-12-16T09:02:00Z"}],` +
		`"session_addresses":{"cse_x":"a/entry/1"},"history":[` +
		`{"at":"2026-12-16T09:00:40Z","what":"written","state":"unread","by":"a/web/1"},` +
		`{"at":"2026-12-16T09:01:00Z","what":"state","state":"read","by":"cse_x"},` +
		`{"at":"2026-12-16T09:02:00Z","what":"delivered","by":"cse_y"},` +
		`{"at":"2026-12-16T09:03:00Z","what":"state","state":"done","by":"terminal"}]}`)
	if err := RenderRead(data, textfmt.New(&out, textfmt.Plain, 0)); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	at := func(minute int) string {
		return textfmt.Time(time.Date(2026, 12, 16, 9, minute, 0, 0, time.UTC), time.Local)
	}
	for _, want := range []string{"Session:       a/entry/1\n", "Unclaimed:     broken off (a/entry/1), since " + at(4) + ". Ask in its session, or in another if it is archived.\n",
		"Looked at by:  a/entry/1 (" + at(2) + "), session cse_y (" + at(2) + ")\n",
		"  state read a/entry/1\n", "  delivered session cse_y\n", "  state done terminal\n", "  written unread a/web/1\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
}

func TestASenderOrTargetSessionWithoutAnAddressIsNamedAsASession(t *testing.T) {
	t.Parallel()
	m := Message{Source: Source{Type: sourceSession, ID: "cse_x"}, Target: Target{Type: "session", Session: "cse_y"}}
	if got := FromText(m); got != "session cse_x" {
		t.Errorf("from %q", got)
	}
	if got := ToText(m); got != "session cse_y" {
		t.Errorf("to %q", got)
	}
}
