package form

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

func TestAMessageReadAtATerminalIsItsListsColumnsAsLabelValueLinesThenItsText(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	data := []byte(`{"id":"msg-1","kind":"message","state":"unread","from":"a/web/1","to":"a/entry/1",` +
		`"created_at":"2026-12-16T09:00:40Z","body":"hi","steps":[{"at":"2026-12-16T09:00:40Z","what":"written"}]}`)
	if err := RenderRead(answerOf(t, data), textfmt.New(&out, textfmt.Plain, 0)); err != nil {
		t.Fatal(err)
	}
	received := textfmt.Time(time.Date(2026, 12, 16, 9, 0, 40, 0, time.UTC), time.Local)
	want := "ID:        msg-1\nState:     unread\nFrom:      a/web/1\nTo:        a/entry/1\nReceived:  " + received + "\n\nhi\n"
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
		if err := RenderRead(answerOf(t, data), textfmt.New(&out, textfmt.Plain, 0)); err != nil {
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
	data := []byte(`{"id":"msg-1","kind":"message","state":"in_progress","from":"a/web/1","to":"a/entry/1",` +
		`"created_at":"2026-12-16T09:00:40Z","body":"hi","claimed_by":"cse_x","read_by":["cse_x","cse_y"],` +
		`"session_addresses":{"cse_x":"a/entry/1"},"history":[` +
		`{"at":"2026-12-16T09:00:40Z","what":"written","state":"unread","by":"a/web/1"},` +
		`{"at":"2026-12-16T09:01:00Z","what":"state","state":"read","by":"cse_x"},` +
		`{"at":"2026-12-16T09:02:00Z","what":"delivered","by":"cse_y"},` +
		`{"at":"2026-12-16T09:03:00Z","what":"state","state":"done","by":"terminal"}]}`)
	if err := RenderRead(answerOf(t, data), textfmt.New(&out, textfmt.Plain, 0)); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"Claimed by:  a/entry/1\n", "Read by:     a/entry/1, session cse_y\n",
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

// answerOf is the public answer of a message's reply, from which its text is laid
// out.
func answerOf(t *testing.T, reply []byte) json.RawMessage {
	t.Helper()
	b, err := decl.Command{Name: "inbox read", JSON: AnswerOne{}, Schema: 2, Answer: AnswerRead}.Public(reply, "a", decl.Pick{Verbose: true}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
