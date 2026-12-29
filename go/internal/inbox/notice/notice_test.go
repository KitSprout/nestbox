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
		if s := notice.Of(set, name, nil); s.Turn || s.Shows(true) || s.Shows(false) || !s.Repeat.Always || len(rep.Problems) > 0 {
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
		`way = "automatic"`:           `"automatic" is not one of ["off" "next_turn"]`,
		`way = ["off", "next_turn"]`:  "off stands alone",
		`way = 3`:                     "text or a list of texts",
		`format = "tabel"`:            `"tabel" is not one of ["folded"`,
		`format = "no words"`:         "a line with {count}, {senders} or {excerpt}",
		`format = "{count}\nmore"`:    "one line",
		`first = "{count}\u2028more"`: "one line",
		`repeat = "sometimes"`:        "always, once or a length of time",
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
	k := items.Known{Hosts: []string{"box"}, Folders: []string{"entry", "git"}}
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
	} {
		err := notice.Refused(c.key, c.now, k)
		if (err == nil) != (c.says == "") || err != nil && !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s = %s: %v, want %q", c.key, c.now, err, c.says)
		}
	}
}
