package settings_test

import (
	"slices"
	"strings"
	"testing"

	"nestbox/internal/settings"
)

const (
	turn = `way = "next_turn"`
	ask  = `way = "ask_first"`
	line = `content = "one_line", `
)

// Each kind of item that the first form took, alone and beside others: what it is
// for stays, the first that matches gives the most that any of them gave, and none
// stays that an earlier one covers.
func TestAListOfWhatComesInIsWrittenAsItemsOfWhichTheFirstDecides(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ in, want string }{
		"nothing":                       {`[]`, `[]`},
		"the word direct":               {`["direct"]`, `[{ ` + turn + ` }]`},
		"the word messages":             {`["messages"]`, `[{ ` + turn + ` }]`},
		"both words":                    {`["direct", "messages"]`, `[{ ` + turn + ` }]`},
		"the word events":               {`["events"]`, `[]`},
		"a table that names nothing":    {`[{}]`, `[{ ` + turn + ` }]`},
		"when and do as they are":       {`[{when = "turn", do = "deliver"}]`, `[{ ` + turn + ` }]`},
		"at a session's start":          {`[{when = "start"}]`, `[{ ` + turn + ` }]`},
		"a notice":                      {`[{do = "notice"}]`, `[{ ` + line + turn + ` }]`},
		"what it is for":                {`[{from = "docs", kind = "message", label = "build"}]`, `[{ from = "docs", kind = "message", label = "build", ` + turn + ` }]`},
		"several of each":               {`[{from = ["docs", "box/web/2"], kind = ["message", "reply"], label = ["a", "b"]}]`, `[{ from = ["docs", "box/web/2"], kind = ["message", "reply"], label = ["a", "b"], ` + turn + ` }]`},
		"an extension":                  {`[{from = "extension:relay"}]`, `[{ from = "extension:relay", ` + turn + ` }]`},
		"for events":                    {`[{kind = "event"}, {code = "disk_low"}, {kind = "event", code = ["a", "b"], when = "start"}]`, `[]`},
		"for events and messages":       {`[{kind = ["event", "message"]}]`, `[{ kind = "message", ` + turn + ` }]`},
		"a time":                        {`[{from = "docs", at = "18:00"}]`, `[{ from = "docs", ` + turn + ` }]`},
		"the narrow before the wide":    {`["messages", {from = "docs"}]`, `[{ from = "docs", ` + turn + ` }, { ` + turn + ` }]`},
		"whole before one line":         {`[{from = "docs", do = "notice"}, "messages"]`, `[{ ` + turn + ` }]`},
		"one line for the rest":         {`[{do = "notice"}, {from = "docs"}]`, `[{ from = "docs", ` + turn + ` }, { ` + line + turn + ` }]`},
		"one line for some of the rest": {`[{from = "web", do = "notice"}, {kind = "reply"}]`, `[{ kind = "reply", ` + turn + ` }, { ` + line + `from = "web", ` + turn + ` }]`},
		"covered by an earlier":         {`[{from = ["docs", "web"]}, {from = "docs", label = "x"}, {from = "web/3"}, {from = "api"}]`, `[{ from = ["docs", "web"], ` + turn + ` }, { from = "api", ` + turn + ` }]`},
		"covered as both kinds":         {`[{kind = ["reply", "message"]}, "messages"]`, `[{ kind = ["reply", "message"], ` + turn + ` }]`},
		"the same twice":                {`[{from = "docs"}, {from = "docs"}]`, `[{ from = "docs", ` + turn + ` }]`},
	} {
		got, _, err := settings.Convert(settings.HostFile, []byte("schema = 1\n[defaults]\nsubscribe = "+c.in+" # mine\n"), 1)
		if want := "schema = 2\n[defaults]\ndeliver = " + c.want + " # mine\n"; err != nil || string(got) != want {
			t.Errorf("%s:\n%s\nwant\n%s\n%v", name, got, want, err)
		}
		if got := settings.NowWritten("folder.subscribe", c.in, 1); got != c.want {
			t.Errorf("%s, in a change: %s, want %s", name, got, c.want)
		}
	}
}

func TestWhereTheUserWasAskedAnItemAsksFirst(t *testing.T) {
	t.Parallel()
	const in = "schema = 1\n[defaults]\nsubscribe = [\"messages\", {from = \"docs\", do = \"notice\"}, \"events\"]\n[inbox]\n# as I like it\n" +
		"waiting_notice_after = %s # twice a day\nclaim_warn_after = \"6h\"\ncapacity = 5\n"
	for value, way := range map[string]string{`"12h"`: ask, `"off"`: turn} {
		got, notes, err := settings.Convert(settings.HostFile, []byte(strings.Replace(in, "%s", value, 1)), 1)
		want := "schema = 2\n[defaults]\ndeliver = [{ " + way + " }]\n[inbox]\n# as I like it\n# waiting_notice_after = " + value +
			" # twice a day\n# claim_warn_after = \"6h\"\ncapacity = 5\n"
		if err != nil || string(got) != want {
			t.Errorf("%s:\n%s\nwant\n%s\n%v", value, got, want, err)
		}
		for _, n := range notes {
			if !n.Quiet || strings.Contains(n.Bare, "h\"") {
				t.Errorf("noted %+v", n)
			}
		}
	}
	// One line was never asked about.
	w := settings.Former{Form: 1, Asks: true}
	if got := w.Written("folder.subscribe", "docs", `[{do = "notice"}, {from = "docs"}]`); got != `[{ from = "docs", `+ask+` }, { `+line+turn+` }]` {
		t.Errorf("%s", got)
	}
}

func TestTheCommentsInAListAreKept(t *testing.T) {
	t.Parallel()
	const in = "schema = 1\n\n[[folder]]\nshort = \"web\"\nsubscribe = [ # all of it\n  \"messages\", # the \"most\"\n  {from = \"a#b\"},\n] # end\n"
	const want = "schema = 2\n\n[[folder]]\nshort = \"web\"\ndeliver = [\n  # all of it\n  # the \"most\"\n  { from = \"a#b\", " + turn + " }, { " + turn + " }\n] # end\n"
	if got, _, err := settings.Convert(settings.FoldersFile, []byte(in), 1); err != nil || string(got) != want {
		t.Errorf("%s\nwant\n%s\n%v", got, want, err)
	}
}

// What the sessions had of their own goes before the list of their folder, each for
// that session; a folder that followed the host's list has a copy of it then.
func TestTheItemsOfASessionGoIntoTheListOfItsFolder(t *testing.T) {
	t.Parallel()
	const folders = "schema = 1\n[[folder]]\nshort = \"web\"\nsubscribe = [{from = \"api\"}]\n[[folder]]\nshort = \"docs\"\n[[folder]]\nshort = \"notes\"\n"
	hosts := map[string]string{"narrow": `[{from = "api"}]`, "wide": `["messages"]`, "one line": `[{do = "notice"}]`, "none": `[]`}
	for name, c := range map[string]struct {
		host      string
		own       []settings.OwnList
		web, docs string // their lists afterwards, "" for none
	}{
		"direct, where the list has it not": {"wide", []settings.OwnList{{Folder: "web", Session: "web/1", Items: []any{"direct"}}},
			`[{ from = "api", ` + turn + ` }, { ` + turn + ` }]`, ""},
		"direct, where the host's list has it": {"wide", []settings.OwnList{{Folder: "docs", Session: "docs/1", Items: []any{"direct"}}}, "", ""},
		"direct, where the host's list lacks it": {"narrow", []settings.OwnList{{Folder: "docs", Session: "docs/1", Items: []any{"direct"}}}, "",
			`[{ from = "api", ` + turn + ` }, { ` + turn + ` }]`},
		"direct, where one line tells of it": {"one line", []settings.OwnList{{Folder: "docs", Session: "docs/1", Items: []any{"direct"}}}, "", ""},
		"messages": {"none", []settings.OwnList{{Folder: "docs", Session: "docs/1", Items: []any{"messages"}}}, "",
			`[{ session = "docs/1", ` + turn + ` }]`},
		"tables of two sessions": {"wide", []settings.OwnList{
			{Folder: "docs", Session: "docs/1", Items: []any{map[string]any{"from": "web", "when": "start"}}},
			{Folder: "docs", Session: "docs/2", Items: []any{map[string]any{"from": "api", "do": "notice"}, "events"}}}, "",
			`[{ from = "web", session = "docs/1", ` + turn + ` }, { ` + turn + ` }]`},
		"a folder that is gone": {"wide", []settings.OwnList{{Folder: "gone", Session: "gone/1", Items: []any{"messages"}}}, "", ""},
	} {
		host := "schema = 1\n[defaults]\nsubscribe = " + hosts[c.host] + "\n"
		w, _ := settings.FormerHost(map[settings.File][]byte{settings.HostFile: []byte(host), settings.FoldersFile: []byte(folders)}, c.own, nil)
		got, _, err := w.Convert(settings.FoldersFile, []byte(folders))
		web := c.web
		if web == "" {
			web = `[{ from = "api", ` + turn + ` }]`
		}
		want := "schema = 2\n[[folder]]\nshort = \"web\"\ndeliver = " + web + "\n[[folder]]\nshort = \"docs\"\n"
		if c.docs != "" {
			want += "deliver = " + c.docs + "\n"
		}
		if want += "[[folder]]\nshort = \"notes\"\n"; err != nil || string(got) != want {
			t.Errorf("%s:\n%s\nwant\n%s\n%v", name, got, want, err)
		}
	}
	// The entry's stand in the host's file.
	w, _ := settings.FormerHost(map[settings.File][]byte{settings.HostFile: []byte("schema = 1\ndefaults.subscribe = [\"messages\"]\n")},
		[]settings.OwnList{{Folder: "entry", Session: "entry/2", Items: []any{map[string]any{"kind": "reply"}}}}, nil)
	got, _, err := w.Convert(settings.HostFile, []byte("schema = 1\ndefaults.subscribe = [\"messages\"]\n"))
	const want = "schema = 2\ndefaults.deliver = [{ " + turn + " }]\n\n[entry]\ndeliver = [{ kind = \"reply\", session = \"entry/2\", " + turn + " }, { " + turn + " }]\n"
	if err != nil || string(got) != want {
		t.Errorf("%s\nwant\n%s\n%v", got, want, err)
	}
}

func TestASenderGetsTheNameItHasNow(t *testing.T) {
	t.Parallel()
	w := settings.Former{Form: 1, Sender: func(n string) string { return map[string]string{"cse_1": "docs/1", "web": "web"}[n] }}
	got, notes, err := w.Convert(settings.HostFile, []byte("schema = 1\n[entry]\nsubscribe = [{from = [\"cse_1\", \"cse_gone\"]}, {from = \"cse_lost\", at = \"09:00\"}, {from = \"web\", at = [\"09:00\", \"18:00\"]}]\n"))
	const want = "schema = 2\n[entry]\ndeliver = [{ from = \"docs/1\", " + turn + " }, { from = \"web\", " + turn + " }]\n"
	if err != nil || string(got) != want {
		t.Errorf("%s\nwant\n%s\n%v", got, want, err)
	}
	var told []string
	for _, n := range notes {
		if !n.Quiet {
			told = append(told, n.Text)
			if strings.Contains(n.Bare, "cse_") || n.Key != "entry.deliver" {
				t.Errorf("%+v", n)
			}
		}
	}
	if len(told) != 4 || !strings.Contains(told[0], "the sender cse_gone") || !strings.Contains(told[2], "the sender cse_lost") ||
		!strings.Contains(told[3], "In entry.deliver (entry) the times 09:00 and 18:00 no longer count, and messages no longer wait for them.") {
		t.Errorf("told %q", told)
	}
}

func TestTheNoticeOfEventsTakesThePlaceOfTheItemsForThem(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		host, folders string
		own           []settings.OwnList
		want          string
	}{
		"none": {"[defaults]\nsubscribe = [\"messages\"]\n", "[[folder]]\nshort = \"web\"\n", nil, ""},
		"the host's, for all that follow it": {"[defaults]\nsubscribe = [\"events\"]\n", "[[folder]]\nshort = \"web\"\n[[folder]]\nshort = \"docs\"\nsubscribe = []\n", nil,
			`folders = ["entry", "web"]` + "\n"},
		"codes alone": {"[entry]\nsubscribe = [{code = \"disk_low\"}]\n", "[[folder]]\nshort = \"web\"\nsubscribe = [{kind = \"event\", code = [\"folder_down\", \"disk_low\"]}]\n", nil,
			`folders = ["entry", "web"]` + "\n" + `codes = ["disk_low", "folder_down"]` + "\n"},
		"no kind, so events too": {"[defaults]\nsubscribe = [\"messages\"]\n[entry]\nsubscribe = [\"messages\", {when = \"start\"}]\n",
			"[[folder]]\nshort = \"web\"\nsubscribe = [{do = \"notice\"}]\n", nil, `folders = ["entry", "web"]` + "\n"},
		"a sender, a label or another kind, so none": {"[defaults]\nsubscribe = [{from = \"docs\"}, {label = \"ci\"}, {kind = \"reply\"}]\n",
			"[[folder]]\nshort = \"web\"\n", nil, ""},
		"a session's own": {"", "[[folder]]\nshort = \"web\"\n", []settings.OwnList{{Folder: "web", Session: "web/1", Items: []any{"events"}}}, `folders = ["web"]` + "\n"},
	} {
		files := map[settings.File][]byte{settings.HostFile: []byte("schema = 1\n" + c.host), settings.FoldersFile: []byte("schema = 1\n" + c.folders)}
		w, notes := settings.FormerHost(files, c.own, nil)
		got, _, err := w.Convert(settings.HostFile, files[settings.HostFile])
		_, notice, has := strings.Cut(string(got), "\n[events.notice]\n")
		want := c.want
		if want != "" {
			want = "way = \"next_turn\"\nrepeat = \"once\"\n" + want
		}
		if err != nil || notice != want || has != (want != "") {
			t.Errorf("%s:\n%s\nwant\n%s\n%v", name, got, want, err)
		}
		if told := slices.ContainsFunc(notes, func(n settings.Note) bool { return n.Key == "events.notice" }); told != has {
			t.Errorf("%s: told %+v", name, notes)
		}
	}
}

// The folders whose messages came into whichever session spoke first are named; a
// list that had only the messages sent to a session itself loses nothing.
func TestTheFoldersWhoseMessagesWaitForASessionAreNamed(t *testing.T) {
	t.Parallel()
	w, notes := settings.FormerHost(map[settings.File][]byte{
		settings.HostFile:    []byte("[defaults]\nsubscribe = [\"messages\"]\n[entry]\nsubscribe = [\"direct\", \"events\"]\n[inbox]\nwaiting_notice_after = \"12h\"\n"),
		settings.FoldersFile: []byte("[[folder]]\nshort = \"web\"\n[[folder]]\nshort = \"docs\"\nsubscribe = [\"direct\"]\n[[folder]]\nshort = \"api\"\nsubscribe = [{from = \"web\"}]\n[[folder]]\nshort = \"ops\"\n"),
	}, []settings.OwnList{{Folder: "ops", Session: "ops/2", Items: []any{"messages"}}, {Folder: "web", Session: "web/1", Items: []any{"direct", map[string]any{"from": "docs"}}}}, nil)
	if !w.Asks || len(notes) != 4 || !strings.Contains(notes[1].Text, "had asked for all of it: ops/2.") || !strings.Contains(notes[0].Text, "In web and api they wait in the inbox now until an item names a session: ") ||
		!strings.Contains(notes[2].Text, "no longer after 12h ") || !strings.Contains(notes[3].Text, "shows them to you in your turns in the entry, each once") {
		t.Errorf("%+v", notes)
	}
}

func TestAKeyThatIsGoneSaysWhy(t *testing.T) {
	t.Parallel()
	for name, gone := range map[string]bool{"inbox.waiting_notice_after": true, "inbox.claim_warn_after": true, "inbox.capacity": false, "folder.subscribe": false} {
		if got := settings.GoneNow(name); (got != "") != gone {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// Where a table of the host's file is written in one line, what is added to it still is.
func TestATableInOneLineTakesWhatIsAdded(t *testing.T) {
	t.Parallel()
	const host = "schema = 1\nentry = { capacity = 5 }\nevents = { }\ndefaults = { subscribe = [\"direct\", \"events\"] }\n"
	files := map[settings.File][]byte{settings.HostFile: []byte(host)}
	w, _ := settings.FormerHost(files, []settings.OwnList{{Folder: "entry", Session: "entry/2", Items: []any{"messages"}}}, nil)
	got, notes, err := w.Convert(settings.HostFile, files[settings.HostFile])
	const want = "schema = 2\n# entry = { capacity = 5 }\n# events = { }\ndefaults = { deliver = [{ " + turn + " }] }\n\n[entry]\ncapacity = 5\ndeliver = [{ session = \"entry/2\", " + turn + " }, { " + turn + " }]\n\n" +
		"[events.notice]\nway = \"next_turn\"\nrepeat = \"once\"\nfolders = [\"entry\"]\n"
	if err != nil || string(got) != want {
		t.Errorf("%s\nwant\n%s\n%v %+v", got, want, err, notes)
	}
}

// Empty lists narrowed nothing.
func TestAnEmptyListOfAnItemIsNone(t *testing.T) {
	t.Parallel()
	if got := settings.NowWritten("folder.subscribe", `[{from = [], kind = [], label = [], code = []}]`, 1); got != `[{ `+turn+` }]` {
		t.Error(got)
	}
}
