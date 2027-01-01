package notice_test

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/settings"
)

func read(t *testing.T, host string) (*settings.Set, settings.Report) {
	t.Helper()
	reg, err := settings.NewRegistry(append(notice.Keys(), settings.Keys()...)...)
	if err != nil {
		t.Fatal(err)
	}
	return reg.Parse(map[settings.File][]byte{settings.HostFile: []byte("schema = 2\n" + host), settings.FoldersFile: []byte("schema = 2\n"), settings.RulesFile: []byte("schema = 2\n")})
}

// A notice is off until it is set, and what the conversion of an earlier version writes is read.
func TestWhatIsSetForANotice(t *testing.T) {
	set, rep := read(t, "")
	for _, name := range notice.Names {
		if s := notice.Of(set, name, nil); s.Turn || s.Shows(true) || s.Shows(false) || s.Repeat != (plan.Repeat{}) || len(rep.Problems) > 0 {
			t.Errorf("%s without a setting: %+v %v", name, s, rep.Problems)
		}
	}
	if on, below := notice.In(set, "git"); on || below {
		t.Error("on in a folder without a setting")
	}
	set, rep = read(t, "[events.notice]\nway = \"next_turn\"\nrepeat = \"once\"\nfolders = [\"entry\", \"git\"]\ncodes = [\"disk_low\"]\n"+
		"[inbox.notice]\nway = [\"next_turn\"]\nrepeat = \"4h\"\nfirst = \"table\"\nformat = \"folded_line\"\nfrom = [\"box/git/2\", \"person:kim\", \"no such/thing/x\"]\n")
	ev, in := notice.Of(set, plan.NoticeEvents, nil), notice.Of(set, plan.NoticeInbox, []string{"box"})
	if len(rep.Problems)+len(rep.Unknown) > 0 || !ev.Turn || !ev.Repeat.Once || len(ev.Folders) != 2 || !ev.Codes.Given || ev.Codes.Values[0] != "disk_low" {
		t.Errorf("%+v %+v", ev, rep)
	}
	if !in.Turn || in.Repeat.Every != 4*time.Hour || in.Form(true) != "table" || in.Form(false) != "folded_line" || !in.Shows(true) || !in.Shows(false) ||
		len(in.From.Values) != 2 || in.From.Values[0] != (items.Sender{Session: "git/2"}) {
		t.Errorf("%+v", in)
	}
	if on, below := notice.In(set, "docs"); !on || !below {
		t.Error("the inbox's is on in every folder, and its first form stands below an answer")
	}
	set, _ = read(t, "[events.notice]\nway = \"next_turn\"\nfolders = \"git\"\nformat = \"quote\"\n")
	if _, below := notice.In(set, "docs"); below {
		t.Error("on in a folder that is not among them")
	}
	if end, below := notice.In(set, "git"); end || !below {
		t.Error("not below an answer alone in the one folder that is named")
	}
}

func TestAValueThatANoticeDoesNotTake(t *testing.T) {
	for line, says := range map[string]string{
		`way = "sometimes"`:           `"sometimes" is not one of ["off" "next_turn" "automatic" "scheduled"]`,
		`timing = {at = "25:00"}`:     "25:00",
		`timing = {after = "1h"}`:     "after",
		`timing = {every = "7h"}`:     "divides a day",
		`show_in = ""`:                "names nothing",
		`way = ["off", "next_turn"]`:  "off stands alone",
		`way = 3`:                     "text or a list of texts",
		`format = "tabel"`:            `"tabel" is not one of ["folded"`,
		`format = "no words"`:         "a line with {count}, {senders} or {excerpt}",
		`format = "{count}\nmore"`:    "one line",
		`first = "{count}\u2028more"`: "one line",
		`repeat = "sometimes"`:        "always, once or a length of time",
		`repeat = "1s"`:               "of a minute or more",
		`repeat = "-1h"`:              "always, once or a length of time",
		`folders = [""]`:              "names nothing",
	} {
		_, rep := read(t, "[inbox.notice]\n"+line+"\n")
		if len(rep.Problems) != 1 || !strings.Contains(rep.Problems[0].Reason, says) {
			t.Errorf("%s: %v, want %q", line, rep.Problems, says)
		}
	}
	for _, line := range []string{`format = "**{count}** left"`, `first = "count"`, `repeat = "7d"`, `way = "off"`, `from = []`} {
		if _, rep := read(t, "[inbox.notice]\n"+line+"\n"); len(rep.Problems) > 0 {
			t.Errorf("%s: %v", line, rep.Problems)
		}
	}
}

// What a host does not know is refused when it is set, and does no harm in a file.
func TestANoticeOfWhatTheHostDoesNotKnowIsRefusedWhenItIsSet(t *testing.T) {
	k := items.Known{Hosts: []string{"box"}, Folders: []string{"entry", "git"}, Sessions: []string{"entry/1", "entry/4", "git/2"}, Away: []string{"git/1"}}

	for _, c := range []struct{ key, now, says string }{
		{"inbox.notice.from", `["git", "box/git/1", "extension:backup", "person:kim"]`, ""},
		{"inbox.notice.from", `"other/git/1"`, "it is a folder, a session such as git/3"},
		{"inbox.notice.folders", `["entry", "git"]`, ""},
		{"inbox.notice.folders", `"docs"`, `"docs" is not listed`},
		{"events.notice.folders", `["docs"]`, `"docs" is not listed`},
		{"events.notice.codes", `"disk_low"`, ""},
		{"events.notice.codes", `["disk_full"]`, `there is no event "disk_full"`},
		{"events.notice.codes", `"message_rejected"`, "never needs you"},
		{"events.notice.codes", "", ""},
		{"inbox.capacity", `"docs"`, ""},
		{"inbox.notice.show_in", `"box/entry/1"`, ""},
		{"inbox.notice.show_in", `"entry/9"`, "there is no session entry/9; it is one of entry/1, entry/4"},
		{"inbox.notice.show_in", `"git/1"`, "another account"},
		{"inbox.notice.show_in", `"entry"`, "is no session"},
		{"inbox.notice.show_in", `"entry/new"`, "is no session"},
		{"inbox.notice.show_in", "", ""},
	} {
		err := notice.Refused(c.key, c.now, k)
		if (err == nil) != (c.says == "") || err != nil && !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s = %s: %v, want %q", c.key, c.now, err, c.says)
		}
	}
}

func TestAWayStandsOnlyWithWhatItNeeds(t *testing.T) {
	set, rep := read(t, "[inbox.notice]\nway = \"scheduled\"\nshow_in = \"box/entry/1\"\ntiming = {at = \"18:00\"}\nrepeat = \"always\"\n[events.notice]\nway = \"automatic\"\nshow_in = \"git/2\"\n")
	hosts := []string{"box"}
	in := notice.Of(set, plan.NoticeInbox, hosts)
	if len(rep.Problems) > 0 || !in.Scheduled || in.Automatic || in.Turn || in.ShowIn != "entry/1" || len(in.Timing.At) != 1 || !in.Timing.CatchUp {
		t.Fatalf("%+v %v", in, rep.Problems)
	}
	k := items.Known{Hosts: hosts, Folders: []string{"entry"}, Sessions: []string{"entry/1", "entry/4"}}
	for host, says := range map[string]string{
		`way = "automatic"`:                              `inbox.notice.way automatic needs a session that tells you: set any of yours, such as with nestbox settings set inbox.notice.show_in entry/1`,
		`way = ["next_turn", "scheduled"]`:               "set inbox.notice.show_in entry/1; and a time: set one with nestbox settings set inbox.notice.timing '{at = \"18:00\"}'",
		"way = \"scheduled\"\nshow_in = \"entry/1\"":     "needs a time: set one with nestbox settings set inbox.notice.timing '{at = \"18:00\"}'",
		"way = \"scheduled\"\ntiming = {every = \"6h\"}": `needs a session that tells you: set any of yours, such as with nestbox settings set inbox.notice.show_in entry/1`,
		"way = \"next_turn\"":                            "", "way = \"automatic\"\nshow_in = \"entry/1\"": "",
	} {
		next, _ := read(t, "[inbox.notice]\n"+host+"\n")
		note, err := notice.Next(next, []string{"inbox.notice.show_in"}, k)
		if (err == nil) != (says == "") || err != nil && !strings.Contains(err.Error(), says) || err == nil && strings.Contains(host, "automatic") != strings.Contains(note, "spends usage") {
			t.Errorf("%s: %q %v", host, note, err)
		}
		if _, err := notice.Next(next, []string{"inbox.notice.format", "events.notice.way", "inbox.capacity"}, k); err != nil {
			t.Errorf("%s, by a change of something else: %v", host, err)
		}
	}
	for folder, turns := range map[string]bool{"entry": true, "git": true, "docs": false} {
		if got := notice.Turns(set, folder, hosts); got != turns {
			t.Errorf("turns in %s: %v", folder, got)
		}
	}
	const says = "Nestbox begins a turn in entry/1 every day at 18:00, if there is something to tell: each one spends usage and reads that session's whole context."
	if got := notice.Says(set, "inbox.notice.way", hosts); got != says {
		t.Errorf("%q", got)
	}
	const noForm = "It has no part in scheduled, where Claude tells you in a line of its own; it counts once next_turn is among the ways of inbox.notice.way."
	if got := notice.Says(set, "inbox.notice.format", hosts); got != noForm {
		t.Errorf("a form that does not count: %q", got)
	}
	if got := notice.Says(set, "inbox.capacity", hosts); got != "" {
		t.Errorf("another setting: %q", got)
	}
	// A file without what the way needs is read, and begins no turn.
	set, rep = read(t, "[inbox.notice]\nway = [\"automatic\", \"scheduled\"]\n")
	if s := notice.Of(set, plan.NoticeInbox, hosts); len(rep.Problems) > 0 || s.ShowIn != "" || !s.Untimed || notice.Turns(set, "entry", hosts) {
		t.Errorf("%+v %v", s, rep.Problems)
	}
}
