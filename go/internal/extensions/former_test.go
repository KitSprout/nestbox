package extensions_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/switchlog"
)

const notServed = "interface 1 is not served by this version"

// An installed extension that is written for interface 1 rests, with its choices and its
// data, until a version of it for the next one is there. The update to that asks for what is
// new alone, and nothing leads back.
func TestAnExtensionOfInterface1GoesOnOnceAVersionForTheNextIsThere(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tagFor(extdir.Former, "1.0.0", twoCommands)
	w, _ := newVersions(t, 1<<30, installedOne(t, r))
	w.put("one")
	if x := listOf(w.Harness, "notes")[0]; x.State != "problem" || x.Reason != notServed+"; run 'nestbox extensions update notes'" || x.Version != "1.0.0" ||
		x.Description != "keep short notes" {
		t.Errorf("the list has %+v", x)
	}
	refused := func(what, kind, content, want string) {
		t.Helper()
		if _, e := w.propose(kind, content); e == nil || e.Message != want {
			t.Errorf("%s: %+v", what, e)
		}
	}
	const update = `{"extension":"notes"}`
	refused("set", extform.KindSet, `{"extension":"notes","choices":{"sessions":{"add":{"all":true}}}}`,
		"Notes cannot be used: "+notServed+"; run 'nestbox extensions update notes'.")
	refused("nothing newer", extform.KindUpdate, update,
		"notes is up to date (version 1.0.0) but cannot be used: "+notServed+", and its repository has no version yet that is written for interface 2")
	r.tagFor(extdir.Former, "1.1.0", twoCommands)
	refused("the newest is written for it too", extform.KindUpdate, update,
		"notes stays at version 1.0.0: version 1.1.0, the newest, cannot be used: "+notServed)

	r.tag("2.0.0", strings.Replace(twoCommands, adds, adds+", "+drops, 1))
	p, e := w.propose(extform.KindUpdate, `{"extension":"notes","choices":{"sessions":{"drop":{}}}}`)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(p.Statement, "\nClaude can drop a note: no\n") || strings.Contains(p.Statement, "add a note") || strings.Contains(p.Statement, "background service") ||
		!strings.Contains(p.Statement, "there is no way back to 1.0.0, which is written for interface 1") || strings.Contains(p.Statement, "goes back") {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	w.yes(p.ID)
	if s := w.state(p.ID); s.State != "applied" || s.Outcome != "notes was updated from version 1.0.0 to 2.0.0; there is no way back to 1.0.0, which is written for interface 1." {
		t.Fatalf("%+v", s)
	}
	if row := w.row("notes"); row.Version != "2.0.0" || !row.Allowed["add"].In("web") || row.Allowed["drop"].All || !row.ServiceAsked || fileIn(w.Layout.ExtensionData("notes"), "is") != "one" {
		t.Errorf("%+v", row.Record)
	}
	if x := listOf(w.Harness, "notes")[0]; x.State != "ok" {
		t.Errorf("the list has %+v", x)
	}
	if _, e := w.revert(p.ID); e == nil || !strings.HasSuffix(e.Message, "there is no way back to version 1.0.0, which is written for interface 1.") {
		t.Errorf("undoing the update: %+v", e)
	}
	refused("--back", extform.KindUpdate, `{"extension":"notes","back":true}`, "notes stays at version 2.0.0: version 1.0.0 cannot be used: "+notServed)
}

// The yes to the switch brings it up by itself where that asks for nothing.
func TestAnExtensionOfInterface1IsUpdatedAfterTheSwitchThatWasAskedFor(t *testing.T) {
	r := newRepo(t)
	r.tagFor(extdir.Former, "1.0.0", twoCommands)
	w, _ := newVersionsOn(t, "0.5.0", ownGitPath(t), 1<<30, installedOne(t, r))
	r.tag("2.0.0", twoCommands)
	w.switched("sw-1", switchlog.CallerUpdate, switchlog.OutcomeDone, "notes")
	if a := w.after(); len(a.Rows) != 1 || a.Rows[0] != (extform.Brought{Name: "notes", Runs: true, Text: "notes was updated from version 1.0.0 to 2.0.0 and runs again."}) {
		t.Errorf("%+v", a)
	}
}

// One that runs in place, with commands alone: its author writes it for interface 2 in its
// folder, and it runs from then on; what it was allowed stays, and an update of files that
// are still written for the one before says what to do. It is not added anew, and it is removed.
func TestAnExtensionInPlaceOfInterface1GoesOnOnceItsFilesAreWrittenForTheNext(t *testing.T) {
	t.Parallel()
	text := func(number string) string {
		return strings.Replace(extdir.Head("here", "1.0.0", "b"), extdir.Interface, number, 1) + `, "commands": [` + goes + `, ` + adds + `]}`
	}
	w, _ := newVersions(t, 1<<30, func(lay layout.Layout) {
		put(t, lay, "here", text(extdir.Former), extform.Record{Allowed: map[string]extform.Allowed{"add": {Folders: []string{"web"}}}})
	})
	dir := w.row("here").Source.Address
	if err := os.WriteFile(filepath.Join(dir, "go.sh"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if x := listOf(w.Harness, "here")[0]; x.State != "problem" || x.Reason != notServed+"; once it is written for interface 2, run 'nestbox extensions update here'" {
		t.Errorf("the list has %+v", x)
	}
	if _, e := w.atTerminal(extform.KindUpdate, extform.UpdateContent{Extension: "here"}); e == nil ||
		e.Message != "here cannot be used: "+notServed+"; its files in ~/here have to be written for interface 2 first" {
		t.Errorf("an update of its files: %+v", e)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(text(extdir.Interface)), 0o600); err != nil {
		t.Fatal(err)
	}
	core.Extensions(w.c).Changed("here")
	w.Settle()
	if x := listOf(w.Harness, "here")[0]; x.State != "ok" {
		t.Errorf("written for interface 2, the list has %+v", x)
	}
	p, e := w.atTerminal(extform.KindUpdate, extform.UpdateContent{Extension: "here"})
	if e != nil {
		t.Fatalf("the update: %+v", e)
	}
	w.yes(p.ID)
	if row := w.row("here"); !row.Allowed["add"].In("web") || !strings.Contains(row.Manifest, extdir.Interface) {
		t.Errorf("%+v", row)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(text(extdir.Former)), 0o600); err != nil {
		t.Fatal(err)
	}
	core.Extensions(w.c).Changed("here")
	w.Settle()
	w.must(extform.KindRemove, `{"extension":"here"}`)
	if w.Settle(); len(coretest.ExtensionNames(w.Layout)) != 0 {
		t.Errorf("still installed: %v", coretest.ExtensionNames(w.Layout))
	}
	if _, e := w.propose(extform.KindAdd, `{"source":"`+dir+`"}`); e == nil || !strings.Contains(e.Message, notServed+"; a version of it that is written for interface 2 is needed") {
		t.Errorf("added anew: %+v", e)
	}
}
