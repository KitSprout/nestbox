package extensions_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/decl"
	"nestbox/internal/extensions"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// beside stands in for the modules that the list asks: the environment of the login
// shell, what the services take, and who counts the targets.
type beside struct {
	c   core.Core
	env []string
}

func (*beside) Name() string         { return "beside" }
func (*beside) Declare(d *decl.Decl) {}

func (b *beside) Start(c core.Core) error {
	b.c = c
	if b.env != nil {
		c.Publish(facts.SetEnviron(b.env))
	}
	core.Extensions(c).ServicesTake(func(name string) (int64, int64) { return map[string]int64{"pinger": 24}[name], -1 })
	return c.Tx(func(tx *store.Tx) error {
		var people []extform.Target
		for _, n := range []string{"amy", "bo", "cy"} {
			people = append(people, extform.Target{Scheme: "person", Name: n})
		}
		return core.Extensions(c).SetTargets(tx, "relay", "person", people)
	})
}

// put writes an extension's folder with its manifest, "" for none, and its record.
func put(t *testing.T, lay layout.Layout, name, text string, r extform.Record) string {
	t.Helper()
	dir := filepath.Join(lay.Home, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if text != "" {
		if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.Source = extform.Source{Kind: extform.FromFolder, Address: dir}
	save(t, lay, name, r)
	return dir
}

func listOf(w *coretest.Harness, name string) []extform.Listed {
	w.T.Helper()
	var l extform.Listing
	w.Decode(w.Call(coretest.Terminal(), true, extform.OpList, extform.ListArgs{Extension: name}), &l)
	return l.Rows
}

const query = `, "commands": [{"name": "list", "kind": "query", "brief": "list", "run": ["sh"]}`

// Whatever is wrong with an extension, it has its row and hides no other.
func TestTheListHasARowForEachExtension(t *testing.T) {
	t.Parallel()
	w := coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		put(t, lay, "notes", extdir.Head("notes", "1.0.0", "keep notes")+query+`]}`, extform.Record{})
		put(t, lay, "broken", `{"interface": 1,`, extform.Record{})
		put(t, lay, "bare", "", extform.Record{})
		put(t, lay, "newer", `{"interface": 2, "name": "newer", "version": "1.0.0", "brief": "b", "messages": {"send": "s"}, "fetch": {"timing": {"every": "1h"}, "run": ["sh"]}}`, extform.Record{})
		put(t, lay, "passes", `{"interface": 2, "name": "passes", "version": "1.0.0", "brief": "b", "optional": ["fetch"], "messages": {"send": "s"}, "fetch": {"timing": {"every": "1h"}, "run": ["sh"]}`+query+`]}`, extform.Record{})
		if err := os.RemoveAll(put(t, lay, "moved", "", extform.Record{})); err != nil {
			t.Fatal(err)
		}
		if err := coretest.ChangeExtension(lay, "torn", func(r *extform.Row) { r.Unread = "its record x cannot be read" }); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(lay.ExtensionData("removed"), 0o700); err != nil {
			t.Fatal(err)
		}
	}}, extensions.New(), &beside{})
	rows := listOf(w, "")
	var names []string
	for _, x := range rows {
		names = append(names, x.Name)
		want := map[string]string{"notes": "ok ", "passes": "ok ", "newer": "problem it asks for fetch, which this version of nestbox does not run yet", "bare": "problem there is no nestbox-extension.json in ",
			"broken": "problem nestbox-extension.json", "moved": "problem its folder ", "torn": "problem its record "}[x.Name]
		if got := x.State + " " + x.Reason; want == "" || !strings.HasPrefix(got, want) {
			t.Errorf("%s: %q, want %q", x.Name, got, want)
		}
		if whole := x.Name == "notes" || x.Name == "passes"; x.Reads() != whole || len(x.Commands) == 0 && whole {
			t.Errorf("%s: %+v", x.Name, x)
		}
		// Of one that rests its manifest still says the two; of a broken one nothing does.
		if known := x.Reads() || x.Name == "newer"; (x.Version == "1.0.0") != known || (x.Description != "") != known {
			t.Errorf("%s: version %q, %q", x.Name, x.Version, x.Description)
		}
		if x.Name == "passes" && !slices.Equal(x.Skipped, []string{"fetch"}) {
			t.Errorf("passed over: %q", x.Skipped)
		}
	}
	if !slices.Equal(names, []string{"bare", "broken", "moved", "newer", "notes", "passes", "torn"}) {
		t.Errorf("the rows: %q", names)
	}
	if one := listOf(w, "broken"); len(one) != 1 || one[0].Name != "broken" {
		t.Errorf("one alone: %+v", one)
	}
	for _, none := range []string{"removed", "nope", "../notes"} {
		if rows := listOf(w, none); len(rows) != 0 {
			t.Errorf("%s: %+v", none, rows)
		}
	}
}

// Nobody tells of an edit by hand: the next question sees it.
func TestAnExtensionChangedByHandIsSeenWithoutANotice(t *testing.T) {
	t.Parallel()
	head := extdir.Head("notes", "1.0.0", "keep notes")
	var dir string
	w := coretest.New(t, coretest.Options{Folders: []string{"web"}, Before: func(lay layout.Layout) {
		dir = put(t, lay, "notes", head+query+`]}`, extform.Record{})
	}}, extensions.New(), &beside{})
	tools := func() (names []string) {
		var r extform.ToolsListReply
		w.Decode(w.Call(coretest.ToolOf("web", "a"), false, extform.OpToolsList, extform.ToolsListArgs{}), &r)
		for _, x := range r.Tools {
			if strings.HasPrefix(x.Name, manifest.ToolPrefix) {
				names = append(names, x.Name)
			}
		}
		return names
	}
	if got := tools(); !slices.Equal(got, []string{"ext_notes_list"}) {
		t.Fatalf("tools: %q", got)
	}
	const add = `, {"name": "add", "kind": "action", "brief": "add", "run": ["sh"]}]}`
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(head+query+add), 0o600); err != nil {
		t.Fatal(err)
	}
	if x := listOf(w, "notes")[0]; len(x.Commands) != 2 || x.Choices.Sessions["add"].All || len(x.Choices.Sessions["add"].Folders) != 0 {
		t.Errorf("the list after an edit: %+v %+v", x.Commands, x.Choices)
	}
	// The record too, as by a command of a version that could not tell of it.
	save(t, w.Layout, "notes", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir}, Allowed: map[string]extform.Allowed{"add": {Folders: []string{"web"}}}})
	if got := tools(); !slices.Equal(got, []string{"ext_notes_list", "ext_notes_add"}) {
		t.Errorf("tools after it was ticked: %q", got)
	}
	save(t, w.Layout, "notes", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir}})
	if r := w.Call(coretest.ToolOf("web", "a"), false, extrun.OpRun, extrun.RunArgs{Extension: "notes", Command: "add"}); r.OK || r.Error.Code != "not_allowed" {
		t.Errorf("a call after the tick was taken: %+v", r)
	}
	if err := coretest.RemoveExtension(w.Layout, "notes"); err != nil {
		t.Fatal(err)
	}
	if got := tools(); len(got) != 0 || len(listOf(w, "")) != 0 {
		t.Errorf("after it was removed: %q", got)
	}
}

// What an extension needs is looked for where its programs will find it: in the PATH
// of the login shell, not in the warden's own.
func TestTheListLooksForProgramsInTheLoginShellsPath(t *testing.T) {
	t.Parallel()
	text := extdir.Head("notes", "1.0.0", "keep notes") + `, "needs": {"programs": ["only-in-the-shell"]}` + query + `]}`
	for name, c := range map[string]struct {
		there, known bool
		state        string
	}{"there": {true, true, "ok"}, "not there": {false, true, "problem"}, "the shell not read yet": {false, false, "ok"}} {
		bin := t.TempDir()
		if c.there {
			if err := os.WriteFile(filepath.Join(bin, "only-in-the-shell"), []byte("#!/bin/sh\n"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		b := &beside{}
		if c.known {
			b.env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
		}
		w := coretest.New(t, coretest.Options{Before: func(lay layout.Layout) { put(t, lay, "notes", text, extform.Record{}) }}, extensions.New(), b)
		if x := listOf(w, "")[0]; x.State != c.state {
			t.Errorf("%s: %s, %s", name, x.State, x.Reason)
		}
	}
}

// The list has what the user chose in one object, by the type of each setting, and
// what only the warden knows.
func TestTheListSaysWhatTheUserChoseAndHowEachPartStands(t *testing.T) {
	t.Parallel()
	text := strings.NewReplacer("\n", "", "\t", "").Replace(extdir.Head("pinger", "1.0.0", "keep in touch") + `,
		"settings": [{"key": "dir", "ask": "Dir", "type": "path", "default": "~/x"}, {"key": "port", "ask": "Port", "type": "number", "default": 80},
			{"key": "odd", "ask": "Odd", "type": "number"}, {"key": "lan", "ask": "Open", "type": "switch"}, {"key": "mode", "ask": "Mode", "optional": true},
			{"key": "token", "ask": "Token", "secret": true, "optional": true}],
		"commands": [{"name": "add", "kind": "action", "brief": "add", "run": ["sh"], "examples": ["add x"]}, {"name": "drop", "kind": "action", "brief": "drop", "run": ["sh"]}],
		"service": {"run": ["sh"]}, "report": {"every": "1h", "run": ["sh"]}}`)
	relay := extdir.Head("relay", "1.0.0", "carry") + `, "messages": {"send": "what people write", "subscribe": [{"kind": "message", "run": ["sh"]}, {"kind": "reply", "run": ["sh"]}]},
		"inbox": {"kinds": ["person"], "max_text_kb": 16, "sender": ["title"]}}`
	b := &beside{env: []string{"PATH=/usr/bin:/bin"}}
	w := coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		put(t, lay, "pinger", text, extform.Record{ServiceAsked: true, Previous: "0.9.0", Settings: map[string]string{"port": "8080", "odd": "007", "lan": "1"},
			Allowed: map[string]extform.Allowed{"add": {Folders: []string{"web"}}}, Report: &manifest.ReportChoice{On: true, Live: true}})
		put(t, lay, "relay", relay, extform.Record{Messages: &extform.Sending{Credential: "x", Folders: []string{"web"}, Handling: extform.HandlingTask, Task: "find out", From: extform.Allowed{All: true}}})
	}}, extensions.New(), b)
	pinger, carries := listOf(w, "pinger")[0], listOf(w, "relay")[0]
	asJSON := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	for what, c := range map[string][2]string{
		"pinger's choices": {asJSON(pinger.Choices), `{"settings":{"dir":"` + w.Layout.Home + `/x","lan":true,"mode":null,"odd":7,"port":8080,"token":{"set":false}},"sessions":{"add":{"all":false,"folders":["web"]},"drop":{"all":false,"folders":[]}},` +
			`"messages":null,"service":{"on":true},"health":null,"fetch":null,"report":{"on":true,"every":"live"}}`},
		"relay's choices":                  {asJSON(carries.Choices), `{"settings":null,"sessions":null,"messages":{"folders":["web"],"deliver":null,"handling":"task","task":"find out","senders":{"all":true,"folders":[]},"events":null},"service":null,"health":null,"fetch":null,"report":null}`},
		"relay's inbox":                    {asJSON(carries.Inbox), `{"schemes":[{"scheme":"person","targets":3}],"max_text_kb":16,"sender":["title"]}`},
		"relay's messages":                 {asJSON(carries.Messages), `{"send":"what people write"}`},
		"the version before, the examples": {pinger.Previous + " " + strings.Join(pinger.Commands[0].Examples, ","), "0.9.0 add x"},
	} {
		if c[0] != c[1] {
			t.Errorf("%s:\n%s\nwant\n%s", what, c[0], c[1])
		}
	}
	s := pinger.Service
	if s == nil || s.State != ipc.StateRunning || s.Since == nil || s.MemoryMB == nil || *s.MemoryMB != 24 || s.LogsMB != nil || !slices.Equal(s.NotRead, []string{"logs_mb"}) ||
		s.Log != w.Layout.ServiceLog(ipc.Extension("pinger").Parts()) || s.Restarts != 0 {
		t.Fatalf("its service: %s", asJSON(s))
	}
	w.Keeper.ExitOf(ipc.Extension("pinger"), 3)
	w.Settle()
	if s := listOf(w, "pinger")[0].Service; s.Restarts != 1 || s.LastEnd == nil || *s.LastEnd.ExitCode != 3 {
		t.Errorf("after it ended by itself: %s", asJSON(s))
	}
}

// An extension of interface 2 that is given items is listed with the kinds of its targets.
func TestAnInboxExtensionOfInterface2IsListedWithItsSchemes(t *testing.T) {
	t.Parallel()
	w := coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		put(t, lay, "desk", `{"interface": 2, "name": "desk", "version": "1.0.0", "brief": "b", "messages": {"subscribe": [{"kind": "message", "run": ["sh"]}]},
			"inbox": {"schemes": [{"scheme": "ticket", "names": ["ticket", "tickets"]}, {"scheme": "person", "names": ["person", "people"]}]}}`,
			extform.Record{Messages: &extform.Sending{Credential: "x", From: extform.Allowed{All: true}}})
	}}, extensions.New(), &beside{env: []string{"PATH=/usr/bin:/bin"}})
	desk := listOf(w, "desk")[0]
	if b, _ := json.Marshal(desk.Inbox); desk.State != "ok" || string(b) != `{"schemes":[{"scheme":"ticket","targets":0},{"scheme":"person","targets":0}],"max_text_kb":null,"sender":[]}` {
		t.Errorf("%s %s: %s", desk.State, desk.Reason, b)
	}
}

// Rows that cannot be read for a moment, as when the database is busy, say nothing: no
// extension is taken for removed.
func TestRowsThatCannotBeReadTakeNoExtensionAway(t *testing.T) {
	t.Parallel()
	a := &asker{}
	w := coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		put(t, lay, "relay", extdir.Head("relay", "1.0.0", "b")+query+`]}`, extform.Record{Messages: &extform.Sending{Credential: "x"}})
	}}, a, extensions.New())
	table := func(from, to string) {
		t.Helper()
		if err := a.c.Tx(func(tx *store.Tx) error {
			_, err := tx.Exec("ALTER TABLE " + from + " RENAME TO " + to)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	table("extensions_installed", "away")
	a.x.Changed("relay")
	a.x.Fresh("", func() {})
	w.Settle()
	if _, sends := a.x.Sending("relay"); !sends || a.x.Gone("relay") {
		t.Errorf("it sends %v, is gone %v", sends, a.x.Gone("relay"))
	}
	if r := w.Call(coretest.Terminal(), true, extform.OpList, extform.ListArgs{}); r.OK || !strings.Contains(r.Error.Message, "could not be read") {
		t.Errorf("the list: %+v", r)
	}
	w.Restart() // nothing was read yet: nothing is known to be gone
	if a.x.Gone("relay") {
		t.Error("gone after a restart")
	}
	table("away", "extensions_installed")
	a.x.Fresh("", func() {})
	w.Settle()
	if _, sends := a.x.Sending("relay"); !sends || !a.x.Gone("nope") {
		t.Error("it is not known once the rows can be read")
	}
}

// problems are the extensions that the status names, and whether they could be read.
func problems(c core.Core) statusdoc.Value { return c.Status().Host["extensions.problem"] }

// The status has what was found when somebody looked last, and none before.
func TestTheStatusNamesTheExtensionsInProblem(t *testing.T) {
	t.Parallel()
	b := &beside{}
	w := coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		put(t, lay, "notes", extdir.Head("notes", "1.0.0", "keep notes")+query+`]}`, extform.Record{})
		put(t, lay, "broken", `{"interface": 1,`, extform.Record{})
		put(t, lay, "bare", "", extform.Record{})
	}}, extensions.New(), b)
	if v := problems(b.c); v.Value != nil || v.Unread {
		t.Errorf("before anybody looked: %+v", v)
	}
	listOf(w, "broken") // of one alone nothing is said of the others
	if v := problems(b.c); v.Value != nil {
		t.Errorf("after a look at one: %+v", v)
	}
	listOf(w, "")
	looked := w.Clock.Now()
	w.Advance(10 * time.Second)
	if v := problems(b.c); !slices.Equal(v.Value.([]string), []string{"bare", "broken"}) || v.Source == "" || !v.At.Equal(looked) {
		t.Errorf("after a look: %+v", v)
	}
	table := func(from, to string) {
		t.Helper()
		if err := b.c.Tx(func(tx *store.Tx) error {
			_, err := tx.Exec("ALTER TABLE " + from + " RENAME TO " + to)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	table("extensions_installed", "away")
	core.Extensions(b.c).Listed("", func([]extform.Listed, error) {})
	w.Settle()
	if v := problems(b.c); v.Value != nil || !v.Unread {
		t.Errorf("rows that cannot be read: %+v", v)
	}
	table("away", "extensions_installed")
}
