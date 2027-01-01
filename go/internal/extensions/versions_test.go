package extensions_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extensions"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

const (
	goes  = `{"name": "go", "kind": "query", "brief": "go", "run": ["./go.sh"]}`
	adds  = `{"name": "add", "kind": "action", "brief": "add a note", "run": ["./go.sh"]}`
	drops = `{"name": "drop", "kind": "action", "brief": "drop a note", "run": ["./go.sh"]}`
)

// hangs is how long a worker takes that is not to get through.
const hangs = 10 * time.Hour

// newVersions is a warden whose changes are cut off once as many of their workers are
// through as through says; goesOn has the next one start.
func newVersions(t *testing.T, through int, before func(layout.Layout)) (w *world, goesOn func()) {
	t.Helper()
	return newVersionsWith(t, ownGitPath(t), through, before)
}

// newVersionsWith is newVersions with another PATH.
func newVersionsWith(t *testing.T, path string, through int, before func(layout.Layout)) (w *world, goesOn func()) {
	t.Helper()
	return newVersionsOn(t, "", path, through, before)
}

// newVersionsOn is newVersionsWith under this version of nestbox.
func newVersionsOn(t *testing.T, version, path string, through int, before func(layout.Layout)) (w *world, goesOn func()) {
	t.Helper()
	w = &world{t: t, plugin: "1.0.0", claude: "/opt/claude", path: path, mod: extensions.New()}
	w.Harness = coretest.New(t, coretest.Options{Version: version, Folders: []string{"web", "docs"}, Before: before, WorkerTakes: func(worker string) time.Duration {
		if worker != "extensions.change_files" && worker != "extensions.setup" {
			return w.takes[worker]
		}
		if left := w.through; left != nil {
			if *left--; *left < 0 {
				return hangs
			}
			return 0
		}
		if through--; through < 0 {
			return hangs
		}
		return 0
	}}, w, w.mod)
	w.Settle()
	return w, func() {
		through = 1 << 30
		w.Restart()
		w.Settle()
	}
}

// must confirms a proposal of the entry and gives its id.
func (w *world) must(kind, content string) string {
	w.t.Helper()
	p, e := w.propose(kind, content)
	if e != nil {
		w.t.Fatalf("%s %s: %+v", kind, content, e)
	}
	w.Confirm("e", p.ID)
	return p.ID
}

func (w *world) put(text string) {
	w.t.Helper()
	dir := w.Layout.ExtensionData("notes")
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "is"), []byte(text), 0o600)); err != nil {
		w.t.Fatal(err)
	}
}

func fileIn(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "nothing"
	}
	return string(b)
}

// left are the folders of the extensions beside what is to be there.
func (w *world) left(name string) []string {
	w.t.Helper()
	var out []string
	for _, dir := range []string{w.Layout.Extensions(), w.Layout.Extension(name), w.Layout.ExtensionVersion(name, "")} {
		found, _ := os.ReadDir(dir)
		for _, e := range found {
			if strings.HasPrefix(e.Name(), ".") && e.Name() != ".shared" || strings.HasPrefix(e.Name(), "data.") && e.Name() != "data.prev" {
				out = append(out, e.Name())
			}
		}
	}
	return out
}

//gate:slow it fetches a repository with git and runs the programs it brings; macOS checks a new file at its first start
func TestAnExtensionIsAddedInTheEntryAfterAYes(t *testing.T) {
	t.Parallel()
	r := newGitRepo(t)
	ran := filepath.Join(t.TempDir(), "ran")
	r.tag("1.0.0", `, "docs": "https://example.com/notes", "needs": {"programs": ["sh"]}, "settings": [{"key": "dir", "ask": "Where to keep the notes", "type": "path", "default": "~/notes"},
		{"key": "token", "ask": "Token", "secret": true}], "commands": [`+goes+`, `+adds+`, `+drops+`],
		"environment": [{"name": "plain", "setup": ["sh", "-c", "echo setting up; echo ran >> `+ran+`"]}],
		"report": {"every": "6h", "run": ["./go.sh"]}, "service": {"run": ["sh", "-c", "sleep 1000"]}`)
	w, _ := newVersionsWith(t, os.Getenv("PATH"), 1<<30, nil)
	ask := func() change.Proposed {
		t.Helper()
		p, e := w.propose(extform.KindAdd, `{"source":"`+r.address()+`","choices":{"sessions":{"add":{"folders":["web"]}},"report":{"on":false}}}`)
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	p := ask()
	address := r.address()
	want := `Add notes 1.0.0 from ` + address + `, whose programs run as your user; its background service runs all the time.

What it is: Keep short notes
From: ` + address + `, tag v1.0.0
Runs: go.sh, sh, as your user
Needs: sh
Docs: https://example.com/notes
Prepares: plain, running sh -c echo setting up; echo ran >> ` + ran + `
Commands: notes go, notes add, notes drop
`
	rest := `Permission: A background service runs all the time and starts with nestbox.
Where to keep the notes: ~/notes
Token: a secret; it is given at a terminal only: nestbox extensions set notes
Claude can add a note: only in web
Claude can drop a note: yes
Gets a report of this host: no
Runs its background service: yes
Applies once it is prepared.`
	if !strings.HasPrefix(p.Statement, want) || !strings.HasSuffix(p.Statement, rest) || !strings.Contains(p.Statement, "\nPermission: Gets a report every 6h") {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	if p.Output != "" || fileIn(filepath.Dir(ran), "ran") != "nothing" || len(coretest.ExtensionNames(w.Layout)) != 0 {
		t.Fatal("something of it ran, or is there, before the yes")
	}
	if len(disk.Copies(w.Layout)) != 1 {
		t.Fatalf("fetched: %v", disk.Copies(w.Layout))
	}
	// Declined, nothing of it stays; so does one that another takes the place of.
	w.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: p.ID})
	ask()
	p = ask()
	if w.Settle(); len(disk.Copies(w.Layout)) != 1 {
		t.Errorf("of a proposal that ended there stays: %v", disk.Copies(w.Layout))
	}
	w.Confirm("e", p.ID)
	s := w.state(p.ID)
	if s.State != "applied" || s.Outcome != `notes was added; run 'nestbox help notes' to see its commands. It cannot be used yet: the setting "token" has no value; run 'nestbox extensions set notes'.` {
		t.Errorf("%s %s %s", s.State, s.Outcome, s.Reason)
	}
	if s.Output != w.Layout.SetupLog(p.ID) || fileIn(filepath.Dir(s.Output), p.ID+".log") != "Preparing notes in "+strings.Replace(w.Layout.ExtensionVersion("notes", "1.0.0"), w.Layout.Home, "~", 1)+":\nsetting up\nPrepared with plain.\n" {
		t.Errorf("its output in %s: %q", s.Output, fileIn(filepath.Dir(s.Output), p.ID+".log"))
	}
	var printed change.StateReply
	from := int64(len("Preparing"))
	w.Decode(w.Call(coretest.Terminal(), true, coredecl.OpStatus, change.StatusArgs{ID: p.ID, Offset: &from}), &printed)
	if !strings.HasPrefix(printed.Printed, " notes in ") || printed.Offset != from+int64(len(printed.Printed)) {
		t.Errorf("from there on: %q, %d", printed.Printed, printed.Offset)
	}
	row := w.row("notes")
	if row.Version != "1.0.0" || row.Environment != "plain" || row.Source.Address != address || !row.Allowed["drop"].All || row.Allowed["add"].All || row.Report.On || row.Added.IsZero() || len(row.Settings) != 0 {
		t.Errorf("%+v", row.Record)
	}
	if len(w.left("notes")) != 0 || fileIn(filepath.Dir(ran), "ran") != "ran\n" {
		t.Errorf("beside it: %v, set up %q", w.left("notes"), fileIn(filepath.Dir(ran), "ran"))
	}
	if _, e := w.revert(p.ID); e == nil || !strings.HasSuffix(e.Message, "Run 'nestbox extensions remove notes' to remove it.") {
		t.Errorf("undone: %+v", e)
	}
	if _, e := w.propose(extform.KindAdd, `{"source":"`+address+`"}`); e == nil || e.Message != `An extension named "notes" is already installed.` {
		t.Errorf("the same again: %+v", e)
	}
	if _, e := w.propose(extform.KindAdd, `{"source":"`+address+`","name":"status-2"}`); e != nil {
		t.Errorf("under another name: %+v", e)
	}
}

func TestWhatCannotBeAddedIsRefusedAndLeavesNothing(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tag("1.0.0", `, "settings": [{"key": "port", "ask": "Port", "type": "number"}, {"key": "token", "ask": "Token", "secret": true}], "commands": [`+goes+`]`)
	w, _ := newVersions(t, 1<<30, func(lay layout.Layout) {
		if err := errors.Join(os.MkdirAll(filepath.Join(lay.Home, "bad"), 0o700), os.WriteFile(filepath.Join(lay.Home, "bad", manifest.File), []byte(extdir.Head("bad", "1.0.0", "b")+`, "commands": [`+goes+`]}`), 0o600)); err != nil {
			t.Fatal(err)
		}
	})
	for content, want := range map[string]string{
		`{}`:                               `Adding an extension needs source`,
		`{"source":"bad/x"}`:               `The path of a folder begins with / or ~/, not "bad/x".`,
		`{"source":"nothing-listed"}`:      `no extension named "nothing-listed" is listed`,
		`{"source":"~/bad"}`:               `Bad 1.0.0 cannot be installed: go.sh is missing.`,
		`{"source":"~/none"}`:              `~/none cannot be installed: there is no nestbox-extension.json`,
		`{"source":"file:///nowhere"}`:     `File:///nowhere cannot be installed: git ls-remote failed: `,
		`{"source":"` + r.address() + `"}`: `Notes needs a value for the setting "port" (Port).`,
		`{"source":"` + r.address() + `","name":"extensions"}`:                                `"extensions" is a word of nestbox's own.`,
		`{"source":"` + r.address() + `","name":"UP"}`:                                        `"UP" is not a name for an extension`,
		`{"source":"` + r.address() + `","look":"x"}`:                                         `A change of kind extension_add has no field "look"`,
		`{"source":"` + r.address() + `","choices":{"settings":{"port":1,"token":"hush-5"}}}`: `The setting "token" of notes is a secret`,
		`{"source":"` + r.address() + `","choices":{"service":{"on":true}}}`:                  `Notes has no background service`,
	} {
		if _, e := w.propose(extform.KindAdd, content); e == nil || !strings.HasPrefix(e.Message, want) {
			t.Errorf("%s: %+v", content, e)
		}
	}
	if w.Settle(); len(disk.Copies(w.Layout)) != 0 {
		t.Errorf("there stays %v", disk.Copies(w.Layout))
	}
	w.everywhere("hush-5")
	coretest.CheckContentFields(t, w.Harness, extform.KindAdd)
	coretest.CheckContentFields(t, w.Harness, extform.KindUpdate)
	for _, op := range []string{extform.OpLook, extform.OpLookEnd, extform.KindAdd, extform.KindUpdate} {
		for _, c := range []core.Caller{coretest.Other(), coretest.ToolOf("web", "s"), coretest.ToolOf(core.EntryFolder, "e")} {
			if r := w.Call(c, true, op, map[string]string{"extension": "notes", "source": r.address()}); r.OK || r.Error.Exit != api.ExitNotAllowed {
				t.Errorf("%s by %s: %+v", op, c, r)
			}
		}
	}
}

// A command looks first and shows its menu; the change is made of what it looked at.
func TestACommandAddsWhatItsMenuShowed(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tag("1.0.0", `, "settings": [{"key": "token", "ask": "Token", "secret": true}], "commands": [`+goes+`],
		"environment": [{"name": "plain", "setup": ["sh", "-c", "echo $ONLY_HERE"]}]`)
	w, _ := newVersions(t, 1<<30, nil)
	look := func() (l extform.LookReply) {
		t.Helper()
		w.Decode(w.Call(coretest.Terminal(), true, extform.OpLook, extform.LookArgs{Source: api.Text(r.address()),
			Environ: []api.Text{api.Text("PATH=" + w.path), "ONLY_HERE=from-the-terminal"}}), &l)
		return l
	}
	l := look()
	if l.Name != "notes" || l.Version != "1.0.0" || l.Look == "" || l.Environment != "plain" || !strings.Contains(l.New, `"keep short notes"`) {
		t.Fatalf("%+v", l)
	}
	w.Call(coretest.Terminal(), true, extform.OpLookEnd, extform.LookEndArgs{Look: l.Look})
	if w.Settle(); len(disk.Copies(w.Layout)) != 0 {
		t.Error("the copy of a menu that was left stays")
	}
	if _, e := w.atTerminal(extform.KindAdd, extform.AddContent{Source: r.address(), Name: "notes", Look: l.Look}); e == nil || !strings.Contains(e.Message, "no longer there") {
		t.Errorf("one that was left: %+v", e)
	}
	l = look()
	r.tag("2.0.0", `, "commands": [`+goes+`]`) // not what the menu showed
	p, e := w.atTerminal(extform.KindAdd, extform.AddContent{Source: r.address(), Name: "notes", Look: l.Look, Secrets: []string{"token"}})
	if e != nil {
		t.Fatal(e)
	}
	if e := w.Call(coretest.Terminal(), true, extform.OpSecrets, extform.SecretsArgs{ID: p.ID, Values: map[string]string{"token": "hush-6"}}).Error; e != nil {
		t.Fatal(e)
	}
	w.yes(p.ID)
	if s := w.state(p.ID); s.State != "applied" || w.row("notes").Version != "1.0.0" {
		t.Fatalf("%+v", s)
	}
	if fileIn(w.Layout.ExtensionSecrets("notes"), "token") != "hush-6" {
		t.Error("the secret is not there")
	}
	if out := fileIn(filepath.Dir(w.Layout.SetupLog(p.ID)), p.ID+".log"); !strings.Contains(out, "\nfrom-the-terminal\n") {
		t.Errorf("the preparation saw another environment: %q", out)
	}
	w.everywhere("hush-6")
	for _, rec := range w.Logs.Records() {
		if b, _ := json.Marshal(rec); strings.Contains(string(b), "from-the-terminal") {
			t.Errorf("the environment is in the log: %s", b)
		}
	}
	all, _ := w.c.Changes().Records()
	if strings.Contains(all[0].Details+all[0].Content, "from-the-terminal") {
		t.Error("the environment is in the record")
	}
}

func TestAPreparationThatFailsInstallsNothing(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tag("1.0.0", `, "commands": [`+goes+`], "environment": [{"name": "uv", "needs": ["no-such-program"]}, {"name": "pip", "setup": ["sh", "-c", "echo one; echo two; exit 3"]}]`)
	w, _ := newVersions(t, 1<<30, nil)
	id := w.must(extform.KindAdd, `{"source":"`+r.address()+`"}`)
	const why = "notes cannot be installed: no environment could be prepared:\n  uv: needs the program \"no-such-program\", which is not in PATH\n  pip: setup failed (exit 3)\n    one\n    two"
	if s := w.state(id); s.State != "failed" || s.Reason != why || s.Output == "" {
		t.Errorf("%s: %s", s.State, s.Reason)
	}
	if _, err := os.Stat(w.Layout.Extension("notes")); !os.IsNotExist(err) || len(w.left("notes")) != 0 || w.row("notes").Revision != 0 {
		t.Errorf("something of it stays: %v %v", err, w.left("notes"))
	}
	w.Advance(time.Hour) // and nothing is tried again
	if s := w.state(id); s.State != "failed" {
		t.Errorf("later: %+v", s)
	}
}

// The warden ends at each step of an add: nothing is installed by half, and what it had
// prepared whole is taken up.
func TestAnAddThatIsCutOffIsWholeOrNotThere(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tag("1.0.0", `, "commands": [`+goes+`], "environment": [{"name": "plain", "setup": ["true"]}]`)
	for through, installed := range []bool{true, false, false, true, true} {
		w, goesOn := newVersions(t, through, nil)
		id := w.must(extform.KindAdd, `{"source":"`+r.address()+`"}`)
		if s := w.state(id); s.State != "applying" && through < 4 {
			t.Fatalf("%d: %+v", through, s)
		}
		goesOn()
		s, row := w.state(id), w.row("notes")
		if (row.Revision != 0) != installed || (s.State == "applied") != installed || !installed && (s.State != "failed" || s.Reason != "notes was not added: nestbox was stopped while it was being prepared; add it again") {
			t.Errorf("%d: %s %s, revision %d", through, s.State, s.Reason, row.Revision)
		}
		if len(w.left("notes")) != 0 {
			t.Errorf("%d: there stays %v", through, w.left("notes"))
		}
		_, err := os.Stat(filepath.Join(w.Layout.ExtensionVersion("notes", "1.0.0"), "go.sh"))
		if (err == nil) != installed {
			t.Errorf("%d: its code: %v", through, err)
		}
		if !installed { // it can be added again
			if id := w.must(extform.KindAdd, `{"source":"`+r.address()+`"}`); w.state(id).State != "applied" {
				t.Errorf("%d: again: %+v", through, w.state(id))
			}
		}
	}
}

const twoCommands = `, "commands": [` + goes + `, ` + adds + `], "service": {"run": ["sh", "-c", "sleep 1000"]}`

// installedOne installs version 1.0.0 of notes from r.
func installedOne(t *testing.T, r repo) func(layout.Layout) {
	return func(lay layout.Layout) {
		t.Helper()
		r.place(lay, "1.0.0")
		save(t, lay, "notes", extform.Record{Source: extform.Source{Kind: extform.FromGit, Address: r.address()}, Version: "1.0.0", ServiceAsked: true,
			Allowed: map[string]extform.Allowed{"add": {Folders: []string{"web"}}}})
	}
}

func TestAnUpdateAsksForWhatIsNewAndIsUndone(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tag("1.0.0", `, "commands": [`+goes+`, `+adds+`]`)
	w, _ := newVersions(t, 1<<30, func(lay layout.Layout) {
		installedOne(t, r)(lay)
		if err := coretest.ChangeExtension(lay, "notes", func(r *extform.Row) { r.ServiceAsked = false }); err != nil {
			t.Fatal(err)
		}
	})
	cred := extform.Credential(w.Layout, "notes")
	w.put("one")
	if _, e := w.propose(extform.KindUpdate, `{"extension":"notes"}`); e == nil || e.Message != "notes is up to date (version 1.0.0)." {
		t.Errorf("nothing newer: %+v", e)
	}
	r.tag("1.1.0", `, "commands": [`+adds+`, `+drops+`], "service": {"run": ["sh", "-c", "sleep 1000"]}`)
	p, e := w.propose(extform.KindUpdate, `{"extension":"notes","choices":{"sessions":{"drop":{}}}}`)
	if e != nil {
		t.Fatal(e)
	}
	want := `Update notes from version 1.0.0 to 1.1.0; its background service runs.

Claude can drop a note: no
Runs its background service: yes
Permission: A background service runs all the time and starts with nestbox.
Without its background service: choices with service {on: false} updates it and leaves the service off
Commands that go: notes go
From: ` + r.address() + `, tag v1.1.0
Data: copied first, so that 'nestbox extensions update notes --back' goes back
Applies at once.`
	if p.Statement != want {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	if _, e := w.propose(extform.KindUpdate, `{"extension":"notes","choices":{"sessions":{"add":{"all":true}}}}`); e == nil || !strings.HasPrefix(e.Message, `"Claude can add a note" is chosen for notes already`) {
		t.Errorf("a choice that is not new: %+v", e)
	}
	id := w.must(extform.KindUpdate, `{"extension":"notes","choices":{"sessions":{"drop":{}}}}`)
	if s := w.state(id); s.State != "applied" || s.Outcome != "notes was updated from version 1.0.0 to 1.1.0; 'nestbox extensions update notes --back' goes back." {
		t.Fatalf("%+v", s)
	}
	row := w.row("notes")
	if row.Version != "1.1.0" || row.Previous != "1.0.0" || !row.Allowed["add"].In("web") || row.Allowed["drop"].All || !row.ServiceAsked || w.Keeper.PIDOf(ipc.Extension("notes")) == 0 {
		t.Errorf("%+v", row.Record)
	}
	w.put("two")
	back, e := w.revert(id)
	if e != nil || !strings.HasPrefix(back.Statement, "Take notes back from version 1.1.0 to 1.0.0, with its data as it was then, undoing "+id+".\n") {
		t.Fatalf("%+v\n%s", e, back.Statement)
	}
	w.yes(back.ID)
	if s := w.state(back.ID); s.State != "applied" || s.Outcome != "notes went back from version 1.1.0 to 1.0.0, with its data as it was." || fileIn(w.Layout.ExtensionData("notes"), "is") != "one" ||
		fileIn(w.Layout.ExtensionDataPrev("notes"), "is") != "two" || w.Keeper.PIDOf(ipc.Extension("notes")) != 0 {
		t.Errorf("%+v, data %s", s, fileIn(w.Layout.ExtensionData("notes"), "is"))
	}
	if now := extform.Credential(w.Layout, "notes"); now == "" || now != cred || !w.row("notes").Known(cred) {
		t.Errorf("its credential was %q and is %q", cred, now)
	}
	if _, e := w.revert(id); e == nil {
		t.Error("undone twice")
	}
	if again, e := w.revert(back.ID); e != nil {
		t.Error(e)
	} else if w.yes(again.ID); w.row("notes").Version != "1.1.0" || fileIn(w.Layout.ExtensionData("notes"), "is") != "two" {
		t.Errorf("forward again: %s, %s", w.row("notes").Version, fileIn(w.Layout.ExtensionData("notes"), "is"))
	}
	// Two versions on, the first change cannot be undone any more.
	r.tag("1.2.0", `, "commands": [`+adds+`]`)
	w.must(extform.KindUpdate, `{"extension":"notes"}`)
	if _, e := w.revert(id); e == nil || !strings.Contains(e.Message, "is at version 1.2.0 now") {
		t.Errorf("%+v", e)
	}
	if _, err := os.Stat(w.Layout.ExtensionVersion("notes", "1.0.0")); !os.IsNotExist(err) {
		t.Errorf("a third version is kept: %v", err)
	}
	if w.Settle(); len(w.left("notes")) != 0 {
		t.Errorf("there stays %v", w.left("notes"))
	}
}

// What an extension says of itself after an update that went well is shown and acted on by
// nobody: the user goes back.
func TestAnUpdatedExtensionThatSaysItDoesNotWorkStaysAtItsNewVersion(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	tag := func(version, says string) {
		t.Helper()
		r.tag(version, `, "commands": [`+goes+`, `+adds+`], "health": {"run": ["sh", "-c", "echo '{`+strings.ReplaceAll(says, `"`, `\"`)+`}'"]}`)
	}
	tag("1.0.0", `"state": "ok", "message": "connected"`)
	w, _ := newVersions(t, 1<<30, installedOne(t, r))
	stands := func(when, version, state, reason, data string) {
		t.Helper()
		var l extform.Listing
		w.Decode(w.Call(coretest.Terminal(), true, extform.OpList, extform.ListArgs{Extension: "notes", Look: true}), &l)
		if len(l.Rows) != 1 {
			t.Fatalf("%s: %+v", when, l.Rows)
		}
		x, is := l.Rows[0], fileIn(w.Layout.ExtensionData("notes"), "is")
		if x.Version != version || x.State != state || x.Reason != reason || is != data {
			t.Errorf("%s: version %s, %s %q, with the data %s", when, x.Version, x.State, x.Reason, is)
		}
	}
	w.put("one")
	stands("before", "1.0.0", "ok", "", "one")
	tag("1.1.0", `"state": "problem", "message": "the share is asleep"`)
	if s := w.state(w.must(extform.KindUpdate, `{"extension":"notes"}`)); s.State != "applied" {
		t.Fatalf("%+v", s)
	}
	w.put("two")
	stands("updated", "1.1.0", "problem", "the share is asleep", "two")
	w.Advance(time.Hour)
	stands("an hour later", "1.1.0", "problem", "the share is asleep", "two")
	if s := w.state(w.must(extform.KindUpdate, `{"extension":"notes","back":true}`)); s.State != "applied" {
		t.Fatalf("%+v", s)
	}
	stands("taken back", "1.0.0", "ok", "", "one")
}

func TestAnUpdateWithoutItsServiceLeavesItOff(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tag("1.0.0", `, "commands": [`+goes+`, `+adds+`]`)
	w, _ := newVersions(t, 1<<30, func(lay layout.Layout) {
		installedOne(t, r)(lay)
		if err := coretest.ChangeExtension(lay, "notes", func(r *extform.Row) { r.ServiceAsked = false }); err != nil {
			t.Fatal(err)
		}
	})
	r.tag("1.1.0", twoCommands)
	id := w.must(extform.KindUpdate, `{"extension":"notes","choices":{"service":{"on":false}}}`)
	if s := w.state(id); s.State != "applied" || s.Outcome != "notes is updated to 1.1.0; its service is off; run 'nestbox extensions start notes' to turn it on." {
		t.Errorf("%+v", s)
	}
	if w.listOfHeld("notes") != "off" || w.Keeper.PIDOf(ipc.Extension("notes")) != 0 {
		t.Errorf("its service is %s", w.listOfHeld("notes"))
	}
}

// The warden ends at each step of an update and of a way back: after the next start the
// version in use has its data, and so has the one kept beside it.
func TestAVersionAndItsDataAreSwitchedTogetherWhereverItIsCutOff(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tag("1.0.0", twoCommands)
	r.tag("1.1.0", strings.Replace(twoCommands, "sleep 1000", "sleep 1001", 1)+`, "environment": [{"name": "plain", "setup": ["true"]}]`)
	settled := func(w *world, step string, id string) {
		t.Helper()
		row := w.row("notes")
		data, prev := fileIn(w.Layout.ExtensionData("notes"), "is"), fileIn(w.Layout.ExtensionDataPrev("notes"), "is")
		if want := map[string]string{"1.0.0": "one", "1.1.0": "two"}[row.Version]; data != want && !(row.Version == "1.1.0" && data == "one") {
			t.Errorf("%s: version %s has the data %s", step, row.Version, data)
		}
		if row.Previous != "" && prev == "nothing" {
			t.Errorf("%s: %s is offered without its data", step, row.Previous)
		}
		for _, v := range []string{row.Version, row.Previous} {
			if v != "" && !strings.Contains(fileIn(w.Layout.ExtensionVersion("notes", v), "go.sh"), v) {
				t.Errorf("%s: the code of %s: %q", step, v, fileIn(w.Layout.ExtensionVersion("notes", v), "go.sh"))
			}
		}
		if row.Moving != "" || len(w.left("notes")) != 0 {
			t.Errorf("%s: moving %q, there stays %v", step, row.Moving, w.left("notes"))
		}
		if _, e := w.run(coretest.Terminal(), true, extrun.RunArgs{Extension: "notes", Command: "go"}); e != nil {
			t.Errorf("%s: a command: %+v", step, e)
		}
		if w.Keeper.PIDOf(ipc.Extension("notes")) == 0 {
			t.Errorf("%s: its service does not run", step)
		}
		if s := w.state(id); s.State != "applied" && s.State != "failed" {
			t.Errorf("%s: %+v", step, s)
		}
	}
	states := map[string]int{}
	for through := range 12 {
		w, goesOn := newVersions(t, through, installedOne(t, r))
		w.put("one")
		id := w.must(extform.KindUpdate, `{"extension":"notes"}`)
		during := w.state(id).State
		goesOn()
		settled(w, "update "+string(rune('a'+through)), id)
		s := w.state(id)
		states[s.State]++
		if v := w.row("notes").Version; (v == "1.1.0") != (s.State == "applied") {
			t.Errorf("%d: %s at %s: %s", through, s.State, v, s.Reason)
		}
		if during == "applied" {
			break
		}
	}
	if states["failed"] != 2 || states["applied"] < 5 {
		t.Errorf("the ends were %v", states)
	}
	for through := range 9 {
		w, goesOn := newVersions(t, 0, installedOne(t, r))
		goesOn()
		w.put("one")
		w.must(extform.KindUpdate, `{"extension":"notes"}`)
		w.put("two")
		left := through
		w.limit(&left)
		id := w.must(extform.KindUpdate, `{"extension":"notes","back":true}`)
		during := w.state(id).State
		w.limit(nil)
		w.Restart()
		w.Settle()
		settled(w, "back "+string(rune('a'+through)), id)
		if row := w.row("notes"); row.Version != "1.0.0" || w.state(id).State != "applied" || fileIn(w.Layout.ExtensionDataPrev("notes"), "is") != "two" {
			t.Errorf("back %d: %s, %+v", through, row.Version, w.state(id))
		}
		if during == "applied" {
			break
		}
	}
}

// limit cuts the changes of the world off once as many of their workers are through.
func (w *world) limit(left *int) { w.through = left }

// Two changes of one extension, a running command, and the end asked for by a person.
func TestAnExtensionIsChangedByOneChangeAtATime(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tag("1.0.0", twoCommands)
	w, goesOn := newVersions(t, 1<<30, installedOne(t, r))
	_ = goesOn
	r.tag("1.1.0", twoCommands+`, "environment": [{"name": "plain", "setup": ["true"]}]`)
	left := 2 // the preparation hangs
	w.limit(&left)
	p, e := w.propose(extform.KindUpdate, `{"extension":"notes"}`)
	if e != nil {
		t.Fatal(e)
	}
	r2 := w.Confirm("e", p.ID)
	if s := w.state(p.ID); s.State != "applying" || !strings.HasPrefix(s.Outcome, "notes is being prepared; its output is in ~/") || !strings.Contains(s.Outcome, "'nestbox changes show "+p.ID+"' tells how it ended.") {
		t.Fatalf("%+v, %+v", s, r2)
	}
	for kind, content := range map[string]string{extform.KindSet: `{"extension":"notes","choices":{"service":{"on":false}}}`, extform.KindRemove: `{"extension":"notes"}`,
		extform.KindUpdate: `{"extension":"notes"}`} {
		if _, e := w.propose(kind, content); e == nil || e.Message != "Notes is being prepared; try again when it is done." {
			t.Errorf("%s meanwhile: %+v", kind, e)
		}
	}
	if _, e := w.run(coretest.Terminal(), true, extrun.RunArgs{Extension: "notes", Command: "go"}); e != nil {
		t.Errorf("the old version while the new one is prepared: %+v", e)
	}
	if r := w.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: p.ID}); !r.OK {
		t.Fatal(r.Error)
	}
	w.limit(nil)
	w.Advance(hangs)
	if s := w.state(p.ID); s.State != "failed" || s.Reason != "notes stays at version 1.0.0: version 1.1.0: its preparation was ended" || w.row("notes").Version != "1.0.0" {
		t.Errorf("%+v", s)
	}
	if len(w.left("notes")) != 0 {
		t.Errorf("there stays %v", w.left("notes"))
	}
	// A command that does not end keeps the version in use.
	tool := coretest.ToolOf("web", "s")
	tool.PID = os.Getpid()
	if _, e := w.run(tool, false, extrun.RunArgs{Extension: "notes", Command: "go"}); e != nil {
		t.Fatal(e)
	}
	id := w.must(extform.KindUpdate, `{"extension":"notes"}`)
	w.Advance(5 * time.Minute)
	if s := w.state(id); s.State != "failed" || s.Reason != "notes stays at version 1.0.0: 'nestbox notes go' still runs" || w.Keeper.PIDOf(ipc.Extension("notes")) == 0 {
		t.Errorf("beside a command: %s: %s; its service runs as %d", s.State, s.Reason, w.Keeper.PIDOf(ipc.Extension("notes")))
	}
	if len(w.left("notes")) != 0 {
		t.Errorf("there stays %v", w.left("notes"))
	}
}

// A program that the manifest names is gone, though no newer version is there.
func TestAnUpdateSaysWhatIsMissingOfTheVersionInUse(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tag("1.0.0", twoCommands)
	w, _ := newVersions(t, 1<<30, installedOne(t, r))
	if err := os.Remove(filepath.Join(w.Layout.ExtensionVersion("notes", "1.0.0"), "go.sh")); err != nil {
		t.Fatal(err)
	}
	if _, e := w.propose(extform.KindUpdate, `{"extension":"notes"}`); e == nil || e.Message != "notes is up to date (version 1.0.0) but has a problem: go.sh is missing" {
		t.Errorf("%+v", e)
	}
	put(t, w.Layout, "here", extdir.Head("here", "1.0.0", "b")+`, "commands": [`+goes+`]}`, extform.Record{})
	core.Extensions(w.c).Changed("here")
	w.Settle()
	if _, e := w.propose(extform.KindUpdate, `{"extension":"here"}`); e == nil || e.Message != "here cannot be used: go.sh is missing" {
		t.Errorf("in place: %+v", e)
	}
	if err := os.WriteFile(filepath.Join(w.Layout.Home, "here", "go.sh"), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, e := w.propose(extform.KindUpdate, `{"extension":"here"}`); e == nil || e.Message != "here runs in place from ~/here; a change there takes effect at once." {
		t.Errorf("in place, whole: %+v", e)
	}
	if _, e := w.propose(extform.KindUpdate, `{"extension":"here","back":true}`); e == nil || !strings.Contains(e.Message, "has no previous version") {
		t.Errorf("in place, back: %+v", e)
	}
}

// What a warden left that no change goes on with is cleared at the next start.
func TestWhatNoChangeGoesOnWithIsSettledAtTheStart(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tag("1.0.0", twoCommands)
	w, _ := newVersions(t, 1<<30, func(lay layout.Layout) {
		installedOne(t, r)(lay)
		if err := errors.Join(coretest.ChangeExtension(lay, "notes", func(r *extform.Row) { r.Moving = disk.MoveBack }),
			os.MkdirAll(filepath.Join(lay.Extension("notes"), "data.copy"), 0o700), os.WriteFile(filepath.Join(lay.Extension("notes"), "data.copy", "is"), []byte("one"), 0o600),
			os.MkdirAll(filepath.Join(lay.Extensions(), ".fetch-1", "code"), 0o700)); err != nil {
			t.Fatal(err)
		}
	})
	if row := w.row("notes"); row.Moving != "" || fileIn(w.Layout.ExtensionData("notes"), "is") != "one" || len(w.left("notes")) != 0 || w.Keeper.PIDOf(ipc.Extension("notes")) == 0 {
		t.Errorf("moving %q, data %s, there stays %v", row.Moving, fileIn(w.Layout.ExtensionData("notes"), "is"), w.left("notes"))
	}
	if !slices.Equal(coretest.ExtensionNames(w.Layout), []string{"notes"}) {
		t.Error(coretest.ExtensionNames(w.Layout))
	}
}

// moved installs 1.1.0 of notes, with 1.0.0 beside it, as a way back left it that was
// ended in the middle.
func moved(t *testing.T, r repo) func(layout.Layout) {
	return func(lay layout.Layout) {
		t.Helper()
		installedOne(t, r)(lay)
		r.place(lay, "1.1.0")
		if err := coretest.ChangeExtension(lay, "notes", func(r *extform.Row) { r.Version, r.Previous, r.Moving = "1.1.0", "1.0.0", disk.MoveBack }); err != nil {
			t.Fatal(err)
		}
		for dir, text := range map[string]string{"data.copy": "two", "data.prev": "one"} {
			dir = filepath.Join(lay.Extension("notes"), dir)
			if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "is"), []byte(text), 0o600)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// both is a repository with two versions of notes.
func both(t *testing.T) repo {
	t.Helper()
	r := newRepo(t)
	r.tag("1.0.0", twoCommands)
	r.tag("1.1.0", strings.Replace(twoCommands, "sleep 1000", "sleep 1001", 1))
	return r
}

// shut keeps the folders of notes from being moved until the function it gives is called.
func (w *world) shut() (open func()) {
	w.t.Helper()
	dir := w.Layout.Extension("notes")
	if err := os.Chmod(dir, 0o500); err != nil {
		w.t.Fatal(err)
	}
	open = func() { _ = os.Chmod(dir, 0o700) }
	w.t.Cleanup(open)
	return open
}

func notRoot(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root moves the folders all the same")
	}
}

// Data that cannot be put in its place is tried again, and until then a removal waits:
// it would not know which folder holds it.
func TestDataThatIsStillToBeMovedIsNeverLostWithItsExtension(t *testing.T) {
	t.Parallel()
	notRoot(t)
	r := both(t)
	w, _ := newVersions(t, 1<<30, func(lay layout.Layout) {
		moved(t, r)(lay)
		if err := os.Chmod(lay.Extension("notes"), 0o500); err != nil {
			t.Fatal(err)
		}
	})
	open := w.shut()
	if w.row("notes").Moving == "" {
		t.Fatal("the move is through")
	}
	p, e := w.propose(extform.KindRemove, `{"extension":"notes"}`)
	if e != nil || !strings.Contains(p.Statement, "keep its data in ~/") || strings.Contains(p.Statement, "data.copy") {
		t.Fatalf("%+v %s", e, p.Statement)
	}
	w.Confirm("e", p.ID)
	if s := w.state(p.ID); s.State != "applying" || w.row("notes").Revision == 0 {
		t.Fatalf("%+v", s)
	}
	open()
	w.Advance(time.Hour)
	if s := w.state(p.ID); s.State != "applied" || fileIn(w.Layout.ExtensionData("notes"), "is") != "two" {
		t.Errorf("%+v, its data is %s", s, fileIn(w.Layout.ExtensionData("notes"), "is"))
	}
}

func TestDataThatCouldNotBeMovedIsMovedOnceItCan(t *testing.T) {
	t.Parallel()
	notRoot(t)
	r := both(t)
	w, _ := newVersions(t, 1<<30, func(lay layout.Layout) {
		moved(t, r)(lay)
		if err := os.Chmod(lay.Extension("notes"), 0o500); err != nil {
			t.Fatal(err)
		}
	})
	w.shut()()
	w.Advance(2 * time.Minute)
	if _, e := w.run(coretest.Terminal(), true, extrun.RunArgs{Extension: "notes", Command: "go"}); e != nil || fileIn(w.Layout.ExtensionData("notes"), "is") != "two" ||
		w.Keeper.PIDOf(ipc.Extension("notes")) == 0 || w.row("notes").Moving != "" {
		t.Errorf("%+v, moving %q", e, w.row("notes").Moving)
	}
}

// An update that stalls after its version was switched and is given up leaves the
// extension whole: its data is moved, and it runs again.
func TestAnUpdateThatIsGivenUpLeavesTheExtensionToRun(t *testing.T) {
	t.Parallel()
	notRoot(t)
	r := both(t)
	w, _ := newVersions(t, 1<<30, installedOne(t, r))
	w.put("one")
	left := 4 // free, place, begin the move, switch; settling it hangs
	w.limit(&left)
	id := w.must(extform.KindUpdate, `{"extension":"notes"}`)
	if row := w.row("notes"); row.Moving != disk.Switched(disk.MoveUpdate) {
		t.Fatalf("it is at %q", row.Moving)
	}
	open := w.shut()
	w.limit(nil)
	w.Restart()
	w.Settle()
	w.Advance(time.Hour)
	if r := w.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: id}); !r.OK {
		t.Fatal(r.Error)
	}
	if s := w.state(id); s.State != "rejected" {
		t.Fatalf("%+v", s)
	}
	open()
	w.Advance(5 * time.Minute)
	if _, e := w.run(coretest.Terminal(), true, extrun.RunArgs{Extension: "notes", Command: "go"}); e != nil || w.row("notes").Moving != "" || len(w.left("notes")) != 0 ||
		w.Keeper.PIDOf(ipc.Extension("notes")) == 0 || fileIn(w.Layout.ExtensionDataPrev("notes"), "is") != "one" {
		t.Errorf("%+v, %+v, there stays %v", e, w.row("notes"), w.left("notes"))
	}
}

// The warden ends just after the code of a version that is not taken up was deleted: the
// update ends as it was to, and does not begin again without it.
func TestAnUpdateThatKeepsTheVersionInUseDoesNotBeginAgain(t *testing.T) {
	t.Parallel()
	r := both(t)
	w, _ := newVersions(t, 1<<30, installedOne(t, r))
	tool := coretest.ToolOf("web", "s")
	tool.PID = os.Getpid()
	if _, e := w.run(tool, false, extrun.RunArgs{Extension: "notes", Command: "go"}); e != nil {
		t.Fatal(e)
	}
	left := 2 // free, place; to take it back hangs
	w.limit(&left)
	id := w.must(extform.KindUpdate, `{"extension":"notes"}`)
	w.Advance(2 * time.Minute)
	if s := w.state(id); s.State != "applying" {
		t.Fatalf("%+v", s)
	}
	for _, copied := range disk.Copies(w.Layout) {
		if err := disk.UndoPlace(w.Layout, "notes", "1.1.0", "1.0.0", copied); err != nil {
			t.Fatal(err)
		}
	}
	w.limit(nil)
	w.Restart()
	w.Settle()
	if s := w.state(id); s.State != "failed" || s.Reason != "notes stays at version 1.0.0: 'nestbox notes go' still runs" || w.row("notes").Version != "1.0.0" || w.Keeper.PIDOf(ipc.Extension("notes")) == 0 {
		t.Errorf("%+v", s)
	}
}

// What an update may do from then on stands in its one sentence.
func TestTheSentenceOfAnUpdateNamesAnInbox(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	const takes = `, "messages": {"subscribe": [{"kind": "message", "run": ["./go.sh"]}`
	r.tag("1.0.0", takes+`]}`)
	w, _ := newVersions(t, 1<<30, func(lay layout.Layout) {
		installedOne(t, r)(lay)
		if err := coretest.ChangeExtension(lay, "notes", func(r *extform.Row) {
			r.Messages = &extform.Sending{From: extform.Everywhere, Handling: extform.HandlingData, Subscribe: []manifest.Take{{Kind: "message", Run: []string{"./go.sh"}}}}
		}); err != nil {
			t.Fatal(err)
		}
	})
	r.tag("1.1.0", takes+`, {"kind": "reply", "run": ["./go.sh"]}]}`)
	p, e := w.propose(extform.KindUpdate, `{"extension":"notes"}`)
	if e != nil || !strings.HasPrefix(p.Statement, "Update notes from version 1.0.0 to 1.1.0; it gets more of the inbox.\n") {
		t.Errorf("%+v\n%s", e, p.Statement)
	}
}

// No version is deleted for nobody needing it while an update of the extension is under
// way, which has placed one that the row does not name yet, and none is placed beside a
// deletion.
func TestAnUpdateAndTheSweepOfVersionsKeepOutOfEachOthersWay(t *testing.T) {
	t.Parallel()
	r := both(t)
	w, _ := newVersions(t, 1<<30, installedOne(t, r))
	lock := func() (release func(), busy bool) {
		t.Helper()
		for _, v := range core.Extensions(w.c).Versions() {
			if v.Name == "notes" {
				release, busy, err := v.Lock()
				if err != nil {
					t.Fatal(err)
				}
				return release, busy
			}
		}
		t.Fatal("it is not there")
		return nil, false
	}
	release, busy := lock()
	if busy {
		t.Fatal("busy with nothing under way")
	}
	if _, again := lock(); !again {
		t.Error("two sweeps at once")
	}
	id := w.must(extform.KindUpdate, `{"extension":"notes"}`)
	w.Advance(time.Minute)
	if s := w.state(id); s.State != "applying" || fileIn(w.Layout.ExtensionVersion("notes", "1.1.0"), "go.sh") != "nothing" {
		t.Fatalf("beside a sweep: %+v", s)
	}
	release()
	left := 2 // free, place
	w.limit(&left)
	w.Advance(time.Second)
	if fileIn(w.Layout.ExtensionVersion("notes", "1.1.0"), "go.sh") == "nothing" {
		t.Fatal("it is not placed")
	}
	if _, busy := lock(); !busy {
		t.Error("the version that was just placed can be deleted")
	}
	left = 0
	w.Restart()
	if _, busy := lock(); !busy {
		t.Error("after a restart it can")
	}
	w.limit(nil)
	w.Restart()
	w.Settle()
	if s := w.state(id); s.State != "applied" {
		t.Fatalf("%+v", s)
	}
	release, busy = lock()
	if busy {
		t.Fatal("busy after it")
	}
	// Removed and added again beside a deletion, it waits too.
	w.must(extform.KindRemove, `{"extension":"notes"}`)
	id = w.must(extform.KindAdd, `{"source":"`+r.address()+`"}`)
	w.Advance(time.Minute)
	if s := w.state(id); s.State != "applying" || w.row("notes").Revision != 0 {
		t.Fatalf("added beside a sweep: %+v", s)
	}
	release()
	if w.Advance(time.Second); w.state(id).State != "applied" {
		t.Errorf("%+v", w.state(id))
	}
}

// An extension that this nestbox cannot run rests with all that it has, and runs again
// once it can.
func TestAnExtensionThatThisNestboxCannotRunRests(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tag("1.0.0", twoCommands)
	w, _ := newVersions(t, 1<<30, installedOne(t, r))
	w.put("one")
	file := filepath.Join(w.Layout.ExtensionVersion("notes", "1.0.0"), manifest.File)
	whole, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	goes := func() *api.Error {
		_, e := w.run(coretest.Terminal(), true, extrun.RunArgs{Extension: "notes", Command: "go"})
		return e
	}
	for what, c := range map[string][2]string{
		"a newer nestbox": {`"brief"`, `"needs": {"nestbox": "9.0.0"}, "brief"`},
		"a newer field":   {`"brief"`, `"zebra": 1, "brief"`},
		"its interface":   {extdir.Interface, `"interface": 99`},
	} {
		if err := os.WriteFile(file, []byte(strings.Replace(string(whole), c[0], c[1], 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		core.Extensions(w.c).Changed("notes")
		w.Settle()
		if e := goes(); e == nil || w.Keeper.PIDOf(ipc.Extension("notes")) != 0 {
			t.Errorf("%s: %+v, its service runs as %d", what, e, w.Keeper.PIDOf(ipc.Extension("notes")))
		}
		if row := w.row("notes"); !row.Allowed["add"].In("web") || fileIn(w.Layout.ExtensionData("notes"), "is") != "one" {
			t.Errorf("%s: %+v", what, row.Record)
		}
		if x := listOf(w.Harness, "notes")[0]; x.State != "problem" || x.Version != "1.0.0" || x.Description != "keep short notes" || x.Reads() {
			t.Errorf("%s: the list has %+v", what, x)
		}
		if err := os.WriteFile(file, whole, 0o600); err != nil {
			t.Fatal(err)
		}
		core.Extensions(w.c).Changed("notes")
		w.Settle()
		if e := goes(); e != nil || w.Keeper.PIDOf(ipc.Extension("notes")) == 0 {
			t.Errorf("%s, no more: %+v", what, e)
		}
	}
}

// Whatever became of its files, the list has the version of the record, and what the
// extension is for by the manifest that the user took up, but nothing of a record that does
// not read.
func TestTheListKnowsTheVersionOfAnExtensionWhoseManifestIsGone(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tag("1.0.0", twoCommands)
	w, _ := newVersions(t, 1<<30, installedOne(t, r))
	dir := w.Layout.ExtensionVersion("notes", "1.0.0")
	for _, c := range []struct {
		what    string
		do      func() error
		version string
		about   string
	}{
		{"it is torn", func() error {
			return os.WriteFile(filepath.Join(dir, manifest.File), []byte(`{"version": "3.0.0", "brief": `), 0o600)
		}, "1.0.0", "keep short notes"},
		{"it names another version", func() error {
			return os.WriteFile(filepath.Join(dir, manifest.File), []byte(`{"interface": 99, "version": "3.0.0", "brief": "another"}`), 0o600)
		}, "1.0.0", "another"},
		{"its folder is gone", func() error { return os.RemoveAll(dir) }, "1.0.0", "keep short notes"},
		{"its record does not read", func() error {
			return coretest.ChangeExtension(w.Layout, "notes", func(r *extform.Row) { r.Unread = "its record x cannot be read" })
		}, "", ""},
	} {
		if err := c.do(); err != nil {
			t.Fatal(err)
		}
		core.Extensions(w.c).Changed("notes")
		w.Settle()
		if x := listOf(w.Harness, "notes")[0]; x.State != "problem" || x.Version != c.version || x.Description != c.about || x.Reads() {
			t.Errorf("%s: %+v", c.what, x)
		}
	}
}

// The author of one that runs in place saves it with a mistake, and corrects it: nobody is
// told, and its service runs again.
func TestAServiceThatRestedForAMistakeRunsAgainOnceItIsCorrected(t *testing.T) {
	t.Parallel()
	whole := extdir.Head("here", "1.0.0", "b") + `, "service": {"run": ["sh", "-c", "sleep 1000"]}}`
	w, _ := newVersions(t, 1<<30, func(lay layout.Layout) { put(t, lay, "here", whole, extform.Record{ServiceAsked: true}) })
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(w.Layout.Home, "here", manifest.File), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if w.Keeper.PIDOf(ipc.Extension("here")) == 0 {
		t.Fatal("it does not run")
	}
	write(strings.Replace(whole, `"service"`, `"zebra": 1, "service"`, 1))
	core.Extensions(w.c).Changed("here")
	if w.Advance(2 * time.Minute); w.Keeper.PIDOf(ipc.Extension("here")) != 0 {
		t.Fatal("it does not rest")
	}
	write(whole)
	if w.Advance(time.Minute); w.Keeper.PIDOf(ipc.Extension("here")) == 0 {
		t.Error("it rests on")
	}
}

// One that has the name of a command of nestbox's own rests, which is told until it is
// removed.
func TestAnExtensionNamedAsACommandOfNestboxsRestsAndIsTold(t *testing.T) {
	t.Parallel()
	const word = "extensions"
	w, _ := newVersions(t, 1<<30, func(lay layout.Layout) {
		put(t, lay, word, extdir.Head(word, "1.0.0", "b")+`, "commands": [`+strings.ReplaceAll(goes, "./go.sh", "sh")+`], "service": {"run": ["sh", "-c", "sleep 1000"]}}`, extform.Record{ServiceAsked: true})
	})
	open := func() (out []string) {
		for _, e := range w.Events(false) {
			if e.Code == "extension_name_clash" {
				out = append(out, e.Text())
			}
		}
		return out
	}
	const says = "nestbox now has commands with the same name as these extensions, so they cannot run (extensions): for each, run 'nestbox extensions remove <name>', then add it again with --as <another name>."
	if got := open(); len(got) != 1 || got[0] != says {
		t.Fatalf("%q", got)
	}
	_, e := w.run(coretest.Terminal(), true, extrun.RunArgs{Extension: word, Command: "go"})
	if e == nil || !strings.Contains(e.Message, "nestbox has a command of this name; run 'nestbox extensions remove extensions', then add it again with --as <another name>") || w.Keeper.PIDOf(ipc.Extension(word)) != 0 {
		t.Errorf("%+v", e)
	}
	if l := listOf(w.Harness, word); len(l) != 1 || l[0].State != "problem" || !strings.HasPrefix(l[0].Reason, "nestbox has a command of this name; run ") {
		t.Errorf("listed as %+v", l)
	}
	if got := core.Extensions(w.c).Hand(t.Context(), extform.Handing{Extension: word, Entry: func(*manifest.Manifest) ([]string, time.Duration, string) {
		return []string{"true"}, time.Minute, ""
	}}, gitEnv); got.End != extform.Later || got.Reason != manifest.NameTaken {
		t.Errorf("handed to it: %+v", got)
	}
	if id := w.must(extform.KindSet, `{"extension":"`+word+`","choices":{"service":{"on":false}}}`); w.state(id).State != "applied" {
		t.Errorf("set: %+v", w.state(id))
	}
	w.Restart()
	w.Settle()
	if got := open(); len(got) != 1 {
		t.Errorf("after a restart: %q", got)
	}
	if id := w.must(extform.KindRemove, `{"extension":"`+word+`"}`); w.state(id).State != "applied" || len(open()) != 0 {
		t.Errorf("removed: %+v, %q", w.state(id), open())
	}
	// One that a nestbox before told of a version that waited is closed at the start, and
	// what rests now is told by one of its own.
	extensions.TellFormer(w.c, word)
	put(t, w.Layout, word, extdir.Head(word, "1.0.0", "b")+"}", extform.Record{})
	w.Restart()
	w.Settle()
	if got, all := open(), w.EventsOf("extension_name_clash"); len(got) != 1 || got[0] != says || len(all) != 3 {
		t.Errorf("with one of before: %q of %d", got, len(all))
	}
	if err := coretest.RemoveExtension(w.Layout, word); err != nil {
		t.Fatal(err)
	}
	core.Extensions(w.c).Changed(word)
	w.Settle()
	// One of an extension that went meanwhile is closed.
	put(t, w.Layout, word, "", extform.Record{})
	core.Extensions(w.c).Changed(word)
	w.Settle()
	if len(open()) != 1 {
		t.Fatal("not told again")
	}
	if err := coretest.RemoveExtension(w.Layout, word); err != nil {
		t.Fatal(err)
	}
	w.Restart()
	w.Settle()
	if got := open(); len(got) != 0 {
		t.Errorf("open at the start with no such extension: %q", got)
	}
}

// A command that was the user's to run, or to allow, and is a query now is asked for: in the
// entry as a permission, and once agreed to not again.
func TestACommandThatBecameAQueryIsAskedFor(t *testing.T) {
	t.Parallel()
	const service = `"service": {"run": ["sh", "-c", "sleep 1000"]}`
	command := func(kind string) string {
		return `, "commands": [` + goes + `, {"name": "wipe", "kind": "` + kind + `", "brief": "delete all notes", "run": ["./go.sh"]}], ` + service
	}
	const line = "\nPermission: Claude can run \"wipe\" in every conversation; until now it was yours to allow\n"
	for kind, drops := range map[string]string{"action": "\nDropped: what was chosen for the action \"wipe\", which is a query now\n", "change": ""} {
		r := newRepo(t)
		r.tag("1.0.0", command(kind))
		w, _ := newVersions(t, 1<<30, func(lay layout.Layout) {
			r.place(lay, "1.0.0")
			rec := extform.Record{Source: extform.Source{Kind: extform.FromGit, Address: r.address()}, Version: "1.0.0", ServiceAsked: true}
			if kind == "action" {
				rec.Allowed = map[string]extform.Allowed{"wipe": {}} // the user said no
			}
			save(t, lay, "notes", rec)
		})
		r.tag("1.1.0", command("query"))
		p, e := w.propose(extform.KindUpdate, `{"extension":"notes"}`)
		if e != nil || !strings.Contains(p.Statement, line) || !strings.Contains(p.Statement, drops) || kind == "change" && strings.Contains(p.Statement, "Dropped") {
			t.Fatalf("%s: %+v\n%s", kind, e, p.Statement)
		}
		w.Confirm("e", p.ID)
		if row := w.row("notes"); row.Version != "1.1.0" {
			t.Fatalf("%s: %+v", kind, w.state(p.ID))
		}
		r.tag("1.2.0", command("query"))
		if p, e := w.propose(extform.KindUpdate, `{"extension":"notes"}`); e != nil || strings.Contains(p.Statement, "Permission:") {
			t.Errorf("%s, the update after it: %+v\n%s", kind, e, p.Statement)
		}
	}
}

// What is taken up is the manifest that was agreed to: one that the preparation, or somebody
// meanwhile, changed is not, and nothing of it is installed. The same said in another form is
// the same.
func TestAManifestThatChangesDuringThePreparationIsNotTakenUp(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		put   func(text string) string // what the preparation puts in the place of the manifest
		taken bool
	}{
		"another": {func(text string) string { return strings.Replace(text, `"brief": "go"`, `"brief": "go on"`, 1) }, false},
		"the same in another form": {func(text string) string {
			var says map[string]json.RawMessage
			if err := json.Unmarshal([]byte(text), &says); err != nil {
				t.Fatal(err)
			}
			b, _ := json.MarshalIndent(says, "", "    ") // its fields sorted by their names
			return strings.ReplaceAll(string(b), "\n", "\r\n") + "\r\n"
		}, true},
		"none": {func(string) string { return "" }, false},
	} {
		other := filepath.Join(t.TempDir(), "other")
		prepares := `, "commands": [` + goes + `], "environment": [{"name": "plain", "setup": ["cp", "` + other + `", "nestbox-extension.json"]}]`
		put := func(text string) {
			t.Helper()
			if err := os.WriteFile(other, []byte(c.put(text)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		r := newRepo(t)
		r.tag("1.0.0", prepares)
		put(r.versions["1.0.0"][manifest.File])
		w, _ := newVersions(t, 1<<30, nil)
		id := w.must(extform.KindAdd, `{"source":"`+r.address()+`"}`)
		if s := w.state(id); c.taken != (s.State == "applied") || !c.taken && s.Reason != "notes was not added: nestbox-extension.json changed since the question; add it again" {
			t.Errorf("%s, added: %+v", name, s)
		}
		if _, err := os.Stat(w.Layout.Extension("notes")); c.taken != (err == nil) || c.taken != (w.row("notes").Revision != 0) || len(w.left("notes")) != 0 {
			t.Errorf("%s: what is installed: %v, %+v, %v", name, err, w.row("notes"), w.left("notes"))
		}

		r = newRepo(t)
		r.tag("1.0.0", twoCommands)
		w, _ = newVersions(t, 1<<30, installedOne(t, r))
		r.tag("1.1.0", prepares)
		put(r.versions["1.1.0"][manifest.File])
		id = w.must(extform.KindUpdate, `{"extension":"notes"}`)
		if s, row := w.state(id), w.row("notes"); c.taken != (s.State == "applied") || !c.taken &&
			(s.Reason != "notes stays at version 1.0.0: nestbox-extension.json changed since the question; update it again" || row.Version != "1.0.0" || row.Previous != "") {
			t.Errorf("%s, updated: %+v, %+v", name, s, row)
		}

		dir, text := t.TempDir(), extdir.Head("local", "1.0.0", "b")+prepares+"}"
		for file, text := range map[string]string{manifest.File: text, "go.sh": "#!/bin/sh\n"} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		put(text)
		id = w.must(extform.KindAdd, `{"source":"`+dir+`"}`)
		if s := w.state(id); c.taken != (s.State == "applied") || c.taken != (w.row("local").Revision != 0) {
			t.Errorf("%s, a folder: %+v", name, s)
		}
		if _, err := os.Stat(filepath.Join(dir, "go.sh")); err != nil {
			t.Errorf("%s: the author's folder: %v", name, err)
		}
	}
}

// A folder that is edited while it is prepared again is not taken up by that.
func TestAFolderEditedDuringItsUpdateIsNotTakenUp(t *testing.T) {
	t.Parallel()
	dir, other := t.TempDir(), filepath.Join(t.TempDir(), "other")
	write := func(file, text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	text := extdir.Head("local", "1.0.0", "b") + `, "commands": [` + goes + `], "environment": [{"name": "plain", "setup": ["cp", "` + other + `", "nestbox-extension.json"]}]}`
	write(other, text)
	write(filepath.Join(dir, manifest.File), text)
	write(filepath.Join(dir, "go.sh"), "#!/bin/sh\n")
	w, _ := newVersions(t, 1<<30, nil)
	w.must(extform.KindAdd, `{"source":"`+dir+`"}`)
	was := w.row("local")
	write(other, strings.Replace(text, goes, goes+", "+adds, 1))
	id := w.must(extform.KindUpdate, `{"extension":"local"}`)
	if s, row := w.state(id), w.row("local"); s.State != "failed" || s.Reason != "local stays at version 1.0.0: nestbox-extension.json changed since the question; update it again" ||
		row.Revision != was.Revision || row.Manifest != was.Manifest {
		t.Errorf("%+v, %+v", s, row)
	}
}
