package items_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/decl"
	. "nestbox/internal/inbox/items"
)

type table = map[string]any

var hosts = []string{"studio", "old-studio"}

func one(t *testing.T, folder string, item any) Item {
	t.Helper()
	return Read(folder, []any{item}, hosts).Items[0]
}

func TestTheDeclaredWaysAreWellFormed(t *testing.T) {
	d := decl.New("inbox")
	d.DeliveryWay(Ways...)
	for _, err := range decl.Check(d) {
		t.Error(err)
	}
	type is struct{ turn, alone, opens, content, timing bool }
	want := map[string]is{
		Manual: {}, NextTurn: {content: true}, AskFirst: {turn: true},
		Automatic: {turn: true, alone: true, opens: true, content: true},
		Scheduled: {turn: true, alone: true, opens: true, content: true, timing: true},
	}
	if len(Ways) != len(want) {
		t.Errorf("%d ways", len(Ways))
	}
	for _, w := range Ways {
		_, content := w.Takes("content")
		timing, _ := w.Takes("timing")
		_, session := w.Takes("session")
		if got := (is{w.Turn, w.Alone, w.New != "", content, timing.Required}); got != want[w.Name] || !session {
			t.Errorf("%s is declared as %+v", w.Name, got)
		}
	}
	if _, ok := WayOf("run"); ok {
		t.Error("a way that is not built is declared")
	}
}

// Each field with one value and with a list, against messages it is for and
// messages it is not for.
func TestAnItemIsForTheMessagesItsFieldsName(t *testing.T) {
	git := Message{From: Sender{Folder: "git", Session: "git/3"}, Folder: "docs"}
	byHand := Message{From: Sender{Folder: "git"}, Folder: "docs"}
	kim := Message{From: Sender{Extension: "pigeon", Target: "person:kim"}, Labels: []string{"home", "urgent"}}
	amy := Message{From: Sender{Extension: "pigeon", Target: "person:amy"}, Group: "frontend"}
	backup := Message{From: Sender{Extension: "backup"}, Folder: "docs"}
	own := Message{From: Sender{}, Folder: "docs"}
	reply := Message{From: Sender{Folder: "docs", Session: "docs/1"}, Reply: true, Folder: "git", Session: "git/3"}
	all := map[string]Message{"git/3": git, "by hand": byHand, "kim": kim, "amy": amy, "backup": backup, "nestbox": own, "reply": reply}
	for _, c := range []struct {
		item table
		want string
	}{
		{table{}, "amy, backup, by hand, git/3, kim, nestbox, reply"},
		{table{"from": "git"}, "by hand, git/3"},
		{table{"from": "studio/git"}, "by hand, git/3"},
		{table{"from": "git/3"}, "git/3"},
		{table{"from": "studio/git/3"}, "git/3"},
		{table{"from": "old-studio/git/3"}, "git/3"},
		{table{"from": "git/33"}, ""},
		{table{"from": "extension:pigeon"}, "amy, kim"},
		{table{"from": "extension:backup"}, "backup"},
		{table{"from": "person:kim"}, "kim"},
		{table{"from": []any{"person:kim", "docs/1", "extension:backup"}}, "backup, kim, reply"},
		{table{"to": "me"}, "backup, by hand, git/3, kim, nestbox, reply"},
		{table{"to": "group:frontend"}, "amy"},
		{table{"to": "group:backend"}, ""},
		{table{"to": []any{"me", "group:frontend"}}, "amy, backup, by hand, git/3, kim, nestbox, reply"},
		{table{"kind": "reply"}, "reply"},
		{table{"kind": "message"}, "amy, backup, by hand, git/3, kim, nestbox"},
		{table{"kind": []any{"message", "reply"}}, "amy, backup, by hand, git/3, kim, nestbox, reply"},
		{table{"label": "urgent"}, "kim"},
		{table{"label": []any{"work", "home"}}, "kim"},
		{table{"label": "work"}, ""},
		{table{"from": "extension:pigeon", "to": "me"}, "kim"},
		{table{"from": "extension:pigeon", "kind": "reply"}, ""},
	} {
		it := one(t, "", c.item)
		var got []string
		for name, m := range all {
			if it.Matches(m) {
				got = append(got, name)
			}
		}
		slices.Sort(got)
		if s := strings.Join(got, ", "); s != c.want || it.Held != "" || it.ReadOnly() {
			t.Errorf("%v is for %q, want %q (%q, %q)", c.item, s, c.want, it.Held, it.Unknown)
		}
	}
}

// An item that names a session is for that session's own messages and for
// those without a certain one that may come in there.
func TestAnItemWithASessionIsForThatSessionAlone(t *testing.T) {
	msgs := map[string]Message{
		"none":        {},
		"git":         {Folder: "git"},
		"docs":        {Folder: "docs"},
		"git/3":       {Folder: "git", Session: "git/3"},
		"git/4":       {Folder: "git", Session: "git/4"},
		"git/7 new":   {Folder: "git", Session: "git/7", Opened: true},
		"docs/2 new":  {Folder: "docs", Session: "docs/2", Opened: true},
		"git/3's own": {Folder: "git", From: Sender{Folder: "git", Session: "git/3"}},
	}
	for _, c := range []struct{ session, want string }{
		{"git/3", "git, git/3, none"},
		{"studio/git/3", "git, git/3, none"},
		{"git/new", "git, git/3's own, git/7 new, none"},
		{"studio/git/new", "git, git/3's own, git/7 new, none"},
		{"new", "docs, docs/2 new, git, git/3's own, git/7 new, none"},
	} {
		it := one(t, "", table{"way": "automatic", "session": c.session})
		var got []string
		for name, m := range msgs {
			if it.Matches(m) {
				got = append(got, name)
			}
		}
		slices.Sort(got)
		if s := strings.Join(got, ", "); s != c.want || it.Held != "" {
			t.Errorf("%s is for %q, want %q (%q)", c.session, s, c.want, it.Held)
		}
	}
}

// What a command refuses is told with the valid values, none of them unbuilt;
// the same in a list that stands spoils neither the list nor the other items.
func TestAnItemOfAnotherVersionTakesItselfOutAlone(t *testing.T) {
	const ways = "it is one of manual, next_turn, automatic, scheduled, ask_first"
	const fieldsAre = "(the fields are from, to, kind, label, way, content, timing, session)"
	const senders = "it is a folder, a session such as git/3, extension:<name> or the address of an extension's target"
	kim := Message{From: Sender{Extension: "pigeon", Target: "person:kim"}}
	for _, c := range []struct {
		item    any
		refused string
		held    bool // it keeps what it matches, else it matches kim's by its known values or not at all
		matches bool
	}{
		{table{"from": "person:kim", "way": "run"}, `way "run" is not known: ` + ways, true, true},
		{table{"from": "person:kim", "way": "sometimes"}, `way "sometimes" is not known: ` + ways, true, true},
		{table{"way": 5}, `way "5" is not known: ` + ways, true, true},
		{table{"way": "next_turn", "timing": table{"at": "18:00"}}, "timing goes with way scheduled, not with next_turn", true, true},
		{table{"way": "scheduled"}, "way scheduled needs timing", true, true},
		{table{"way": "scheduled", "timing": "18:00"}, `timing is a table, such as {at = "18:00"} or {every = "30m"}`, true, true},
		{table{"way": "scheduled", "timing": table{"at": "25:00"}}, `timing: at "25:00" is no time of day; write it as HH:MM, such as "09:00"`, true, true},
		{table{"way": "scheduled", "timing": table{"at": "18:00", "zone": "utc"}}, `timing: no field "zone" (the fields are at, days, every)`, true, true},
		{table{"way": "scheduled", "timing": table{"after": "1h"}}, `timing: the field "after" is not taken here (the fields are at, days, every)`, true, true},
		{table{"way": "scheduled", "timing": table{"every": "7h"}}, `timing: every divides a day, such as "30m" or "6h"`, true, true},
		{table{"way": "manual", "content": "one_line"}, "content goes with way next_turn or automatic or scheduled, not with manual", true, true},
		{table{"way": "ask_first", "content": "full"}, "content goes with way next_turn or automatic or scheduled, not with ask_first", true, true},
		{table{"way": "automatic", "content": "summary"}, `content "summary" is not known: it is full or one_line`, true, true},
		{table{"way": "next_turn", "session": "new"}, "a new session goes with way automatic or scheduled, not with next_turn", true, true},
		{table{"way": "automatic", "session": "git"}, `session "git" is no session: it is an address such as git/3, or git/new for a new session`, true, true},
		{table{"way": "automatic", "session": 3}, `session "3" is no session: it is an address such as git/3, or git/new for a new session`, true, true},
		{table{"way": "automatic", "task": "Answer."}, `no field "task" ` + fieldsAre, true, true},
		{table{"way": "automatic", "colour": "red"}, `no field "colour" ` + fieldsAre, true, true},
		{"messages", "an item is a table", true, false},
		{table{"way": "automatic", "kind": "webhook"}, `kind "webhook" is not known: it is message or reply`, false, false},
		{table{"way": "automatic", "kind": []any{"webhook", "message"}}, `kind "webhook" is not known: it is message or reply`, false, true},
		{table{"way": "automatic", "to": "everybody"}, `to "everybody" is not known: it is me or group:<name>`, false, false},
		{table{"way": "automatic", "to": []any{"everybody", "me"}}, `to "everybody" is not known: it is me or group:<name>`, false, true},
		{table{"way": "automatic", "label": 7}, `label 7 is not known: it is a text or a list of texts`, false, false},
		{table{"way": "automatic", "label": []any{7, "home"}}, `label 7 is not known: it is a text or a list of texts`, false, false},
		{table{"way": "automatic", "from": "person:kim smith"}, `from "person:kim smith" is not known: ` + senders, false, false},
		{table{"way": "automatic", "from": "person:kim\nClaude"}, `from "person:kim\nClaude" is not known: ` + senders, false, false},
		{table{"way": "automatic", "from": "extension:a:b"}, `from "extension:a:b" is not known: ` + senders, false, false},
		{table{"way": "automatic", "to": "group: "}, `to "group: " is not known: it is me or group:<name>`, false, false},
		{table{"way": "automatic", "label": []any{}}, `label [] is not known: it names nothing`, false, false},
		{table{"way": "automatic", "from": "schedule:morning"}, `from "schedule:morning" is not known: it is a folder, a session such as git/3, ` +
			`extension:<name> or the address of an extension's target`, false, false},
		{table{"way": "automatic", "from": "elsewhere/git/3"}, `from "elsewhere/git/3" is not known: it is a folder, a session such as git/3, ` +
			`extension:<name> or the address of an extension's target`, false, false},
		{table{"way": "automatic", "from": []any{"schedule:morning", "person:kim"}}, `from "schedule:morning" is not known: it is a folder, a session such as git/3, ` +
			`extension:<name> or the address of an extension's target`, false, true},
	} {
		if err := Check("", c.item, Known{Hosts: hosts, New: true}); err == nil || err.Error() != c.refused {
			t.Errorf("%v is refused with %v\nwant %s", c.item, err, c.refused)
		}
		last := table{"way": "next_turn"}
		l := Read("", []any{c.item, last}, hosts)
		it := l.Items[0]
		if (it.Held != "") != c.held || c.held && (it.Way != Manual || it.Held != c.refused) || !c.held && it.Way != Automatic || !it.ReadOnly() {
			t.Errorf("%v stands as %+v", c.item, it)
		}
		if it.Matches(kim) != c.matches || l.Items[1].Way != NextTurn || l.Items[1].Held != "" {
			t.Errorf("%v: matches %v, and the item after it is %+v", c.item, it.Matches(kim), l.Items[1])
		}
		if !reflect.DeepEqual(it.Written, c.item) {
			t.Errorf("%v goes back as %v", c.item, it.Written)
		}
	}
}

func TestAnItemNamesASessionThatIsThere(t *testing.T) {
	k := Known{Hosts: hosts, Folders: []string{"git", "docs", "entry"}, Sessions: []string{"git/1", "git/3", "docs/1"}, Away: []string{"git/2"}, New: true}
	for _, c := range []struct{ folder, session, refused string }{
		{"", "git/3", ""},
		{"", "studio/docs/1", ""},
		{"", "docs/new", ""},
		{"", "new", ""},
		{"git", "git/1", ""},
		{"git", "git/new", ""},
		{"git", "new", ""},
		{"git", "git/99", "there is no session git/99; it is one of git/1, git/3, git/new"},
		{"", "docs/99", "there is no session docs/99; it is one of docs/1, docs/new"},
		{"git", "docs/1", "session names one of docs; the list of git takes its own alone: it is one of git/1, git/3, git/new"},
		{"git", "docs/new", "session names one of docs; the list of git takes its own alone: it is one of git/1, git/3, git/new"},
		{"", "notes/1", `session names the folder "notes", which is not listed`},
		{"", "notes/new", `session names the folder "notes", which is not listed`},
		{"", "git/2", "the session git/2 belongs to another account, which is not in use"},
	} {
		err := Check(c.folder, table{"way": "automatic", "session": c.session}, k)
		if got := errText(err); got != c.refused {
			t.Errorf("%s in the list %q: %q, want %q", c.session, c.folder, got, c.refused)
		}
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// Two items for one extension, the group's before the user's: each message goes
// by the first that is for it.
func TestTheFirstItemThatMatchesDecides(t *testing.T) {
	l := Read("", []any{
		table{"from": "extension:pigeon", "to": "group:frontend", "way": "scheduled", "timing": table{"at": "18:00"}, "session": "git/3"},
		table{"from": "extension:pigeon", "to": "me", "way": "automatic", "session": "git/3"},
		table{"from": "extension:pigeon", "way": "next_turn"},
	}, hosts)
	kim := Sender{Extension: "pigeon", Target: "person:kim"}
	for _, c := range []struct {
		m    Message
		want int
	}{
		{Message{From: kim, Group: "frontend"}, 0},
		{Message{From: kim}, 1},
		{Message{From: kim, Group: "backend"}, 2},
		{Message{From: kim, Folder: "git", Session: "git/1"}, 2},
		{Message{From: Sender{Extension: "backup"}}, -1},
	} {
		if got := l.Decides(c.m); got != c.want {
			t.Errorf("%+v: item %d, want %d", c.m, got, c.want)
		}
	}
}

func TestAnItemThatCanNeverDecideNamesTheOneBeforeIt(t *testing.T) {
	carriers := func(target string) []string {
		return map[string][]string{"person:kim": {"pigeon"}, "person:amy": {"pigeon", "relay"}}[target]
	}
	auto := func(kv ...any) table {
		t := table{"way": "automatic"}
		for i := 0; i < len(kv); i += 2 {
			t[kv[i].(string)] = kv[i+1]
		}
		return t
	}
	for _, c := range []struct {
		what   string
		folder string
		list   []any
		want   []Idle
	}{
		{"all before one", "", []any{auto(), auto("from", "git")}, []Idle{{1, 0}}},
		{"one before all", "", []any{auto("from", "git"), auto()}, nil},
		{"a folder before its session", "", []any{auto("from", "git"), auto("from", "git/3")}, []Idle{{1, 0}}},
		{"a session before its folder", "", []any{auto("from", "git/3"), auto("from", "git")}, nil},
		{"a list before a part of it", "", []any{auto("from", []any{"git", "docs"}), auto("from", "docs")}, []Idle{{1, 0}}},
		{"a part before the list", "", []any{auto("from", "docs"), auto("from", []any{"git", "docs"})}, nil},
		{"an extension before a target only it brings in", "", []any{auto("from", "extension:pigeon"), auto("from", "person:kim")}, []Idle{{1, 0}}},
		{"an extension before a target of two", "", []any{auto("from", "extension:pigeon"), auto("from", "person:amy")}, nil},
		{"an extension before a target nobody registered", "", []any{auto("from", "extension:pigeon"), auto("from", "person:zoe")}, nil},
		{"both kinds before none given", "", []any{auto("kind", []any{"message", "reply"}), auto()}, []Idle{{1, 0}}},
		{"one kind before none given", "", []any{auto("kind", "message"), auto()}, nil},
		{"me before none given", "", []any{auto("to", "me"), auto()}, nil},
		{"none given before me", "", []any{auto(), auto("to", "me")}, []Idle{{1, 0}}},
		{"labels", "", []any{auto("label", []any{"a", "b"}), auto("label", "b"), auto("label", "c")}, []Idle{{1, 0}}},
		{"no session before one", "", []any{auto(), auto("session", "git/3")}, []Idle{{1, 0}}},
		{"a session before none", "", []any{auto("session", "git/3"), auto()}, nil},
		{"the same session", "", []any{auto("session", "git/3"), auto("session", "studio/git/3", "from", "docs")}, []Idle{{1, 0}}},
		{"another session of the folder has its own messages", "", []any{auto("session", "git/1"), auto("session", "git/3")}, nil},
		{"a new session anywhere before one in a folder", "", []any{auto("session", "new"), auto("session", "git/new")}, []Idle{{1, 0}}},
		{"a new session in a folder before one anywhere", "", []any{auto("session", "git/new"), auto("session", "new")}, nil},
		{"a new session before an open one, which has its own messages", "", []any{auto("session", "new"), auto("session", "git/3")}, nil},
		{"both extensions of a target before it", "", []any{auto("from", []any{"extension:pigeon", "extension:relay"}), auto("from", "person:amy")}, []Idle{{1, 0}}},
		{"a folder's messages for me before all of the folder's", "", []any{auto("from", "git", "to", "me"), auto("from", "git")}, []Idle{{1, 0}}},
		{"an extension's for me before all of it", "", []any{auto("from", "extension:pigeon", "to", "me"), auto("from", "extension:pigeon")}, nil},
		{"a folder's messages for a group", "", []any{auto("from", "git", "to", "group:frontend")}, []Idle{{0, Nothing}}},
		{"a new session before one that is written wrongly", "", []any{auto("session", "new"), auto("session", "docs/latest")}, []Idle{{1, 0}}},
		{"an open session before a new one", "", []any{auto("session", "git/3"), auto("session", "git/new")}, nil},
		{"the same in that folder's own list", "git", []any{auto("session", "git/new"), auto("session", "new")}, []Idle{{1, 0}}},
		{"a session of another folder in a folder's list", "git", []any{auto("session", "docs/1")}, []Idle{{0, Nothing}}},
		{"values of another version alone", "", []any{auto("kind", "webhook")}, []Idle{{0, Nothing}}},
		{"an item of another version before what it holds", "", []any{table{"way": "sometimes"}, auto()}, []Idle{{1, 0}}},
		{"manual keeps from the items after it", "", []any{table{"from": "git"}, auto("from", "git")}, []Idle{{1, 0}}},
	} {
		if got := Read(c.folder, c.list, hosts).Idle(carriers); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.what, got, c.want)
		}
	}
}

func TestAnItemInWords(t *testing.T) {
	for _, c := range []struct {
		item            table
		statement, line string
	}{
		{table{"from": "person:kim", "way": "automatic", "session": "git/2"},
			"Messages from person:kim start a turn in git/2 as soon as they arrive.", "Messages from kim · Automatic · git/2"},
		{table{"from": "person:kim", "way": "scheduled", "timing": table{"at": "18:00"}, "session": "git/2"},
			"Messages from person:kim start a turn in git/2 every day at 18:00.", "Messages from kim · Scheduled · every day at 18:00 · git/2"},
		{table{"from": "person:kim", "way": "next_turn", "session": "git/2"},
			"Messages from person:kim come into git/2 with your next message there.", "Messages from kim · Next turn · git/2"},
		{table{"from": "person:kim", "way": "ask_first", "session": "git/2"},
			"git/2 asks you before messages from person:kim come in.", "Messages from kim · Ask first · git/2"},
		{table{"from": "person:kim", "way": "manual", "session": "git/2"},
			"Messages from person:kim wait in the inbox until you ask for them.", "Messages from kim · Manual · git/2"},
		{table{"from": "person:kim", "way": "automatic"},
			"Messages from person:kim start a turn in the session each is for as soon as they arrive.", "Messages from kim · Automatic"},
		{table{"way": "ask_first"}, "The session each is for asks you before messages from anyone come in.", "Messages from anyone · Ask first"},
		{table{"from": "person:kim", "way": "automatic", "session": "git/new"},
			"Messages from person:kim each open a new session in git as soon as they arrive.", "Messages from kim · Automatic · a new session in git"},
		{table{"from": "person:kim", "way": "scheduled", "timing": table{"at": "18:00"}, "session": "git/new"},
			"Messages from person:kim open a new session in git every day at 18:00.", "Messages from kim · Scheduled · every day at 18:00 · a new session in git"},
		{table{"way": "automatic", "session": "new"},
			"Messages from anyone each open a new session in the folder each is for as soon as they arrive.", "Messages from anyone · Automatic · a new session"},
		{table{"from": []any{"extension:pigeon", "docs", "git/3"}, "kind": "reply", "way": "next_turn"},
			"Replies from extension:pigeon, docs and git/3 come into the session each is for with your next message there.", "Replies from pigeon, docs and git/3 · Next turn"},
		{table{"kind": "message", "to": "group:frontend", "label": []any{"a", "b"}},
			`Messages, not replies, from anyone sent to the group frontend with the label "a" or "b" wait in the inbox until you ask for them.`,
			`Messages, not replies, from anyone sent to the group frontend with the label "a" or "b" · Manual`},
		{table{"to": "me", "way": "scheduled", "timing": table{"every": "30m"}},
			"Messages from anyone sent to me start a turn in the session each is for every 30 minutes.", "Messages from anyone sent to me · Scheduled · every 30 minutes"},
		{table{"way": "scheduled", "timing": table{"every": "1h"}, "session": "git/2"}, "Messages from anyone start a turn in git/2 every hour.", "Messages from anyone · Scheduled · every hour · git/2"},
		{table{"way": "scheduled", "timing": table{"every": "6h"}, "session": "git/2"}, "Messages from anyone start a turn in git/2 every 6 hours.", "Messages from anyone · Scheduled · every 6 hours · git/2"},
		{table{"way": "scheduled", "timing": table{"at": []any{"09:00", "18:00"}, "days": []any{"fri", "mon"}}, "session": "git/2"},
			"Messages from anyone start a turn in git/2 every Monday and Friday at 09:00 and 18:00.", "Messages from anyone · Scheduled · every Monday and Friday at 09:00 and 18:00 · git/2"},
	} {
		it := one(t, "", c.item)
		if got := it.Statement(); got != c.statement {
			t.Errorf("%v\n got %s\nwant %s", c.item, got, c.statement)
		}
		if got := it.Line(); got != c.line {
			t.Errorf("%v\n got %s\nwant %s", c.item, got, c.line)
		}
	}
}

// Nobody needs to give the extensions of a target.
func TestWithoutCarriersNoExtensionTakesATarget(t *testing.T) {
	if got := Read("", []any{table{"from": "extension:pigeon"}, table{"from": "person:kim"}}, hosts).Idle(nil); got != nil {
		t.Errorf("%v", got)
	}
}

func TestAKnownLabelBesideAnUnknownStillCounts(t *testing.T) {
	it := one(t, "", table{"way": "automatic", "label": []any{7, "home"}})
	if !it.Matches(Message{Labels: []string{"home"}}) || it.Matches(Message{Labels: []string{"work"}}) {
		t.Errorf("%+v", it)
	}
}

func TestTheContentAndTheRowsOfAWay(t *testing.T) {
	for content, line := range map[string]bool{"full": false, "one_line": true} {
		if it := one(t, "", table{"way": "next_turn", "content": content}); it.OneLine != line || it.Held != "" {
			t.Errorf("%s: %+v", content, it)
		}
	}
	rows := func(way string) (out []string) {
		w, _ := WayOf(way)
		for _, f := range w.Fields {
			if f.Row != "" {
				out = append(out, f.Row)
			}
		}
		slices.Sort(out)
		return out
	}
	for way, want := range map[string][]string{Manual: nil, NextTurn: {"Content", "Session"}, Automatic: {"Content", "Session"},
		Scheduled: {"Content", "Delivery timing", "Session"}, AskFirst: {"Session"}} {
		if got := rows(way); !slices.Equal(got, want) {
			t.Errorf("%s has the rows %v", way, got)
		}
	}
}

// An item whose session does not exist keeps what it matches and says so; one
// of an account that is not in use stands and counts.
func TestAListHeldAgainstTheSessionsThereAre(t *testing.T) {
	k := Known{Hosts: hosts, Folders: []string{"git"}, Sessions: []string{"git/1"}, Away: []string{"git/2"}, New: true}
	l := Read("git", []any{
		table{"way": "automatic", "content": "one_line", "session": "git/99"},
		table{"way": "automatic", "session": "git/2"},
		table{"way": "automatic", "session": "git/1"},
		table{"way": "automatic", "session": "git/new"},
	}, hosts)
	got := l.Against(k)
	if it := got.Items[0]; it.Way != Manual || it.OneLine || it.Held != "there is no session git/99; it is one of git/1, git/new" || !it.ReadOnly() ||
		!it.Matches(Message{Folder: "git"}) {
		t.Errorf("%+v", it)
	}
	if it := got.Items[1]; it.Way != Automatic || it.Held != "" || !it.Away || !it.ReadOnly() {
		t.Errorf("%+v", it)
	}
	for _, it := range got.Items[2:] {
		if it.Way != Automatic || it.ReadOnly() {
			t.Errorf("%+v", it)
		}
	}
	if l.Items[0].Held != "" {
		t.Error("the list that was read is changed")
	}
	if it := Read("", []any{table{"way": "automatic", "session": "notes/new"}}, hosts).Against(k).Items[0]; it.Held != `session names the folder "notes", which is not listed` {
		t.Errorf("%+v", it)
	}
}

// While nestbox opens no session for messages, none can be named, no text offers it,
// and an item that names one keeps its messages.
func TestANewSessionIsNoneWhereNestboxOpensNone(t *testing.T) {
	k := Known{Hosts: hosts, Folders: []string{"git", "docs"}, Sessions: []string{"git/1"}}
	for _, c := range []struct{ folder, session, refused string }{
		{"", "git/new", "the Claude Code in use opens no new session for messages"},
		{"git", "new", "the Claude Code in use opens no new session for messages"},
		{"", "git/99", "there is no session git/99; it is one of git/1"},
		{"", "docs/1", "there is no session docs/1; docs has none yet"},
		{"docs", "git/1", "session names one of git; the list of docs takes its own alone: docs has none yet"},
	} {
		for _, way := range []string{"automatic", "next_turn"} {
			if way == "next_turn" && strings.HasSuffix(c.session, "new") {
				continue // no such item is one of a new session
			}
			item := table{"way": way, "session": c.session}
			if err := Check(c.folder, item, k); err == nil || err.Error() != c.refused {
				t.Errorf("%s with %s: %v", c.session, way, err)
			}
		}
		if it := Read(c.folder, []any{table{"way": "automatic", "session": c.session}}, hosts).Against(k).Items[0]; it.Way != Manual || it.Held != c.refused {
			t.Errorf("%s, written by hand: %+v", c.session, it)
		}
	}
}
