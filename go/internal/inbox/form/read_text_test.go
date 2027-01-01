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
	for _, want := range []string{"Session:       a/entry/1\n", "Unclaimed:     broken off: its turn ended early; part of it may be done (a/entry/1, since " + at(4) + "). Ask in its session, or in another if it is archived or has ended.\n",
		"Looked at by:  a/entry/1 (" + at(2) + "), session cse_y (" + at(2) + ")\n",
		"  read by a/entry/1\n", "  given to session cse_y\n", "  done in a terminal\n", "  written by a/web/1\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
}

func TestAReadSaysWhatBecomesOfAMessageOnlyWhereItIsSo(t *testing.T) {
	t.Parallel()
	for next, want := range map[string]bool{"next_turn": true, "expires": false, "kept_out": false, "manual": false} {
		var out strings.Builder
		data := `{"id":"msg-1","kind":"message","state":"unclaimed","from":"person:amy","to":"a/web","created_at":"2026-12-16T09:00:40Z","body":"hi",` +
			`"next":{"what":"` + next + `","at":"2026-12-17T09:00:00Z"},"unclaimed":{"reason":"waiting","since":"2026-12-16T09:04:00Z"},"history":[` +
			`{"at":"2026-12-16T09:00:40Z","what":"written","state":"unread","by":"person:amy"},` +
			`{"at":"2026-12-16T09:01:00Z","what":"reassigned","by":"terminal","note":"a/docs -> a/web"},` +
			`{"at":"2026-12-16T09:01:00Z","what":"state","state":"unread","by":"terminal","note":"handed over"},` +
			`{"at":"2026-12-16T09:02:00Z","what":"state","state":"read","by":"person:amy","note":"answered with msg-2"}]}`
		if err := RenderRead([]byte(data), textfmt.New(&out, textfmt.Plain, 0)); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); strings.Contains(got, "It still comes in") != want || !strings.Contains(got, "waiting for long, so unclaimed since") {
			t.Errorf("%s:\n%s", next, got)
		}
		if got := out.String(); strings.Contains(got, "unread again") || !strings.Contains(got, "  read by person:amy: answered with msg-2\n") {
			t.Errorf("the history:\n%s", got)
		}
	}
}

func TestEachStepOfAMessagesHistoryIsASentence(t *testing.T) {
	t.Parallel()
	for want, s := range map[string]struct {
		step     Step
		by, note string
	}{
		"written by nestbox":                           {Step{What: StepWritten, State: StateUnread}, "nestbox", ""},
		"put into web (rule 2)":                        {Step{What: StepDispatched}, "", "web (rule 2)"},
		"given to entry/1":                             {Step{What: StepDelivered}, "entry/1", ""},
		"told to git/1 in one line, without its text":  {Step{What: StepNotice}, "git/1", ""},
		"read by web/1: answered with msg-2":           {Step{What: StepState, State: StateRead}, "web/1", "answered with msg-2"},
		"marked read in a terminal":                    {Step{What: StepState, State: StateRead}, "terminal", ""},
		"marked unread by web/1":                       {Step{What: StepState, State: StateUnread}, "web/1", ""},
		"unread again: the turn ended early":           {Step{What: StepState, State: StateUnread}, "nestbox", "the turn ended early"},
		"unread again: handed over":                    {Step{What: StepState, State: StateUnread}, "git/1", "handed over"},
		"handed over by git/1: docs -> web":            {Step{What: StepReassigned}, "git/1", "docs -> web"},
		"handed over in a terminal: docs -> web":       {Step{What: StepReassigned}, "terminal", "docs -> web"},
		"folder web was removed":                       {Step{What: StepRemoved}, "", "folder web was removed"},
		"expired: its validity passed":                 {Step{What: StepState, State: StateExpired}, "nestbox", "its validity passed"},
		"in progress by web/1":                         {Step{What: StepState, State: "in_progress"}, "web/1", ""},
		"failed: the extension answered with an error": {Step{What: StepState, State: StateFailed}, "nestbox", "the extension answered with an error"},
	} {
		if got := s.step.says(s.by, s.note); got != want {
			t.Errorf("%q, want %q", got, want)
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

// When a message was sent elsewhere stands as every other time does; what is no time stands
// as it was given.
func TestAReadShowsWhenAMessageWasSentLikeAnyOtherTime(t *testing.T) {
	t.Parallel()
	for given, want := range map[string]string{
		"2026-12-31T03:40:00Z": textfmt.Time(time.Date(2026, 12, 31, 3, 40, 0, 0, time.UTC), time.Local),
		"this morning":         "this morning",
	} {
		var out strings.Builder
		data := `{"id":"msg-1","kind":"message","state":"unread","from":"person:amy","to":"a/web","created_at":"2026-12-31T03:50:00Z","body":"hi",` +
			`"person":{"name":"amy","sent_at":"` + given + `"}}`
		if err := RenderRead([]byte(data), textfmt.New(&out, textfmt.Plain, 0)); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); !strings.Contains(got, "\nSent at:   "+want+"\n") || !strings.Contains(got, "\nReceived:  "+textfmt.Time(time.Date(2026, 12, 31, 3, 50, 0, 0, time.UTC), time.Local)+"\n") {
			t.Errorf("%s:\n%s", given, got)
		}
	}
}
