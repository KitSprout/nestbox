package plan_test

import (
	"testing"
	"time"

	. "nestbox/internal/inbox/plan"
)

func TestWhichSessionIsToBeOpenFirst(t *testing.T) {
	t.Parallel()
	gitOpen := func(in *Input) {
		for _, a := range []string{"git/1", "git/3"} {
			s := at(in, a)
			s.Open, s.AtStop, s.Stopped = false, true, noon.Add(-time.Minute)
		}
	}
	names := func(way, session string) table { return table{"way": way, "session": session} }
	for _, c := range []struct {
		what  string
		items []any
		set   func(*Input)
		want  string
	}{
		{"no item", nil, nil, ""},
		{"one that names it", []any{names("automatic", "git/3")}, nil, "git/3"},
		{"at a time", []any{table{"way": "scheduled", "timing": table{"at": "18:00"}, "session": "git/3"}}, nil, "git/3"},
		{"after the user's word", []any{names("ask_first", "git/3")}, nil, "git/3"},
		{"by the user's own turn", []any{names("next_turn", "git/3")}, nil, ""},
		{"by hand", []any{names("manual", "git/3")}, nil, ""},
		{"a session of another folder", []any{names("automatic", "docs/1")}, nil, ""},
		{"a new session", []any{names("automatic", "git/new")}, nil, ""},
		{"the first of several", []any{names("next_turn", "git/1"), names("automatic", "git/3"), names("automatic", "git/1")}, nil, "git/3"},
		{"the folder's own list before the host's", []any{names("automatic", "git/3")}, func(in *Input) {
			in.Lists["git"] = listOf("git", names("automatic", "git/1"))
		}, "git/1"},
		{"one with a message before the first of the list", []any{table{"from": "person:kim", "way": "automatic"}, names("automatic", "git/3")}, func(in *Input) {
			in.Messages = []Message{msg("m", "git/1", clock("11:00"))}
		}, "git/1"},
		{"the longest waiting message", []any{table{"way": "automatic"}}, func(in *Input) {
			in.Messages = []Message{msg("old", "git/3", clock("10:00")), msg("new", "git/1", clock("11:00"))}
		}, "git/3"},
		{"a message that waits for the user's turn", []any{names("next_turn", "git/3")}, func(in *Input) {
			in.Messages = []Message{msg("m", "git/3", clock("10:00"))}
		}, ""},
		{"more than four hours after its end", []any{names("automatic", "git/3")}, func(in *Input) {
			s := at(in, "git/3")
			s.Ended, s.Stopped = true, noon.Add(-9*time.Hour)
			in.Messages = []Message{msg("m", "git/3", clock("11:00"))}
		}, "git/3"},
		{"while the service runs", []any{names("automatic", "git/3")}, func(in *Input) { at(in, "git/3").Open = true }, "git/3"},
		{"one that ended before the stop", []any{names("automatic", "git/3")}, func(in *Input) { at(in, "git/3").AtStop = false }, ""},
		{"an archived one", []any{names("automatic", "git/3")}, func(in *Input) { at(in, "git/3").Archived = true }, ""},
		{"one of another account", []any{names("automatic", "git/3")}, func(in *Input) { at(in, "git/3").Account = "B" }, ""},
		{"one that nestbox opened", []any{names("automatic", "git/3")}, func(in *Input) { at(in, "git/3").Opened = true }, ""},
		{"one that is not there", []any{names("automatic", "git/9")}, nil, ""},
		{"one that was named and is still to open", []any{names("automatic", "git/3")}, func(in *Input) {
			s := at(in, "git/3")
			s.Awaited, s.AwaitedUntil = true, clock("12:01")
		}, "git/3"},
		{"one that was named and did not open, then the next", []any{names("automatic", "git/3"), names("automatic", "git/1")}, func(in *Input) {
			s := at(in, "git/3")
			s.Awaited, s.AwaitedUntil = true, noon
		}, "git/1"},
		{"a notice in a turn of its own", nil, func(in *Input) { in.Notices.Events = Notice{Automatic: true, ShowIn: "git/3"} }, "git/3"},
		{"a notice in the user's turn", nil, func(in *Input) { in.Notices.Inbox = Notice{Turn: true, ShowIn: "git/3"} }, ""},
		{"an item before a notice", []any{names("automatic", "git/1")}, func(in *Input) {
			in.Notices.Inbox = Notice{Scheduled: true, ShowIn: "git/3"}
		}, "git/1"},
	} {
		in := world(c.items...)
		gitOpen(&in)
		if c.set != nil {
			c.set(&in)
		}
		want(t, c.what, New(in).First("git"), c.want)
	}
}
