package extensions_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/extensions"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// asker is a module that asks about the extensions, also while it starts.
type asker struct {
	c     core.Core
	x     installed.Extensions
	first []string // the inbox extensions known at its start
}

func (*asker) Name() string { return "asker" }

func (*asker) Declare(*decl.Decl) {}

func (a *asker) Start(c core.Core) error {
	a.c, a.x = c, core.Extensions(c)
	for _, x := range a.x.Inboxes() {
		a.first = append(a.first, x.Name)
	}
	return nil
}

func save(t *testing.T, lay layout.Layout, name string, r extform.Record) {
	t.Helper()
	if err := coretest.SaveExtension(lay, name, r); err != nil {
		t.Fatal(err)
	}
}

func TestAModuleAsksAboutTheExtensionsByWhatWasReadLast(t *testing.T) {
	t.Parallel()
	on := manifest.ReportChoice{On: true, Every: time.Hour}
	carries := &extform.Sending{Credential: "x", Inbox: &manifest.Inbox{Schemes: []manifest.Scheme{{Scheme: manifest.SchemePerson, Names: []string{"person", "people"}}}}}
	a := &asker{}
	w := coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		for name, r := range map[string]extform.Record{"ship": {Report: &on}, "quiet": {Report: &manifest.ReportChoice{Every: time.Hour}}, "plain": {},
			"relay": {Messages: carries}, "mute": {Messages: &extform.Sending{}}} {
			save(t, lay, name, r)
		}
		if err := coretest.ChangeExtension(lay, "torn", func(r *extform.Row) { r.Unread = "its record x cannot be read" }); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(lay.Extension("removed"), "data"), 0o700); err != nil {
			t.Fatal(err)
		}
	}}, a, extensions.New())
	if !slices.Equal(a.first, []string{"relay"}) {
		t.Fatalf("at the start of a module before it: %q", a.first)
	}
	check := func(when string) {
		t.Helper()
		got, unread := a.x.Reporters()
		if len(got) != 1 || !reflect.DeepEqual(got["ship"], on) || !slices.Equal(unread, []string{"torn"}) {
			t.Errorf("%s: reports %+v, not read %v", when, got, unread)
		}
		for name, want := range map[string][2]bool{ // sends, gone
			"relay": {true, false}, "mute": {true, false}, "plain": {false, true}, "torn": {false, false}, "removed": {false, true}, "../x": {false, true}} {
			if _, sends := a.x.Sending(name); sends != want[0] || a.x.Gone(name) != want[1] {
				t.Errorf("%s: %s sends %v, is gone %v; want %v", when, name, sends, a.x.Gone(name), want)
			}
		}
	}
	check("at first")
	// No question goes to what is kept: it is as it was until it is read again.
	for _, name := range []string{"ship", "quiet", "plain", "relay", "mute", "torn"} {
		if err := coretest.RemoveExtension(w.Layout, name); err != nil {
			t.Fatal(err)
		}
	}
	check("the rows gone")
	then := false
	a.x.Fresh("relay", func() {
		then = true
		if _, ok := a.x.Sending("relay"); ok {
			t.Error("relay is still known")
		}
		if got, _ := a.x.Reporters(); len(got) != 1 {
			t.Error("another was forgotten with it")
		}
	})
	if then {
		t.Error("the files were read in the loop")
	}
	w.Settle()
	if !then {
		t.Error("no answer")
	}
	a.x.Changed("ship")
	if got, unread := a.x.Reporters(); len(got)+len(unread) != 0 {
		t.Errorf("after a change: %v %v", got, unread)
	}
}
