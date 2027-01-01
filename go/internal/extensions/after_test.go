package extensions_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// lacks is what keeps an extension from running on this nestbox.
const lacks = `, "needs": {"nestbox": "0.9.0"}`

// switched is a switch to the version that runs, which does not run these extensions: its
// journal as it begins and as it ends.
func (w *world) switched(id, caller, outcome string, rests ...string) {
	w.t.Helper()
	j := &switchlog.Journal{ID: id, Caller: caller, Kind: switchlog.KindRolling, From: "0.4.9", To: w.c.Version()}
	for _, name := range rests {
		j.Extensions = append(j.Extensions, switchlog.Extension{Name: name, Version: "1.0.0", Problems: []string{"x"}})
	}
	j.Begin(switchlog.StageServices, w.Clock.Now())
	w.SwitchGoesTo(j)
	j = j.Clone()
	j.End(outcome, "", "", w.Clock.Now())
	w.SwitchGoesTo(j)
	w.Settle()
}

func (w *world) after() extform.AfterSwitch {
	w.t.Helper()
	var a extform.AfterSwitch
	w.Decode(w.Call(coretest.Terminal(), true, extform.OpAfterSwitch, nil), &a)
	return a
}

// The yes to the switch is the one to the update of an extension that the version does not
// run: it is updated by itself, its data kept for the way back, and its service runs.
func TestARestingExtensionIsUpdatedAfterASwitchThatWasAskedFor(t *testing.T) {
	r := newRepo(t)
	r.tag("1.0.0", twoCommands+lacks)
	w, _ := newVersionsOn(t, "0.5.0", ownGitPath(t), 1<<30, installedOne(t, r))
	w.put("one")
	r.tag("1.1.0", twoCommands)
	if a := w.after(); a.Switch != "" || a.Over || len(a.Rows) != 0 {
		t.Errorf("before any switch: %+v", a)
	}
	w.switched("sw-1", switchlog.CallerAutomatic, switchlog.OutcomeDone, "notes")
	w.switched("sw-2", switchlog.CallerUpdate, switchlog.OutcomeReturned, "notes")
	if a := w.after(); a.Switch != "" || w.row("notes").Version != "1.0.0" {
		t.Errorf("after an update by itself and one that went back: %+v", a)
	}
	put(t, w.Layout, "fine", extdir.Head("fine", "1.0.0", "b")+`, "commands": [{"name": "go", "kind": "query", "brief": "go", "run": ["sh"]}]}`, extform.Record{})
	core.Extensions(w.c).Changed("fine")
	w.Settle()
	w.switched("sw-3", switchlog.CallerInstall, switchlog.OutcomeDone, "notes", "gone", "fine")
	a := w.after()
	if a.Switch != "sw-3" || !a.Over || len(a.Changing) != 0 || len(a.Rows) != 2 || a.Rows[1] != (extform.Brought{Name: "fine", Runs: true, Text: "fine runs."}) ||
		a.Rows[0] != (extform.Brought{Name: "notes", Runs: true, Text: "notes was updated from version 1.0.0 to 1.1.0 and runs again."}) {
		t.Errorf("%+v", a)
	}
	if row := w.row("notes"); row.Version != "1.1.0" || row.Previous != "1.0.0" || fileIn(w.Layout.ExtensionDataPrev("notes"), "is") != "one" || w.Keeper.PIDOf(ipc.Extension("notes")) == 0 {
		t.Errorf("%+v", row)
	}
	id := w.changesOf(extform.KindUpdate)[0]
	if p := w.state(id); p.State != "applied" {
		t.Errorf("the change: %+v", p)
	}
	was := a
	w.Restart()
	w.Settle()
	if a := w.after(); !reflect.DeepEqual(a, was) || len(w.changesOf(extform.KindUpdate)) != 1 {
		t.Errorf("a nestbox that starts soon after says something else: %+v", a)
	}
	w.Advance(time.Hour)
	w.Restart()
	w.Settle()
	if a := w.after(); a.Switch != "" {
		t.Errorf("one that starts later goes through them again: %+v", a)
	}
}

// What stays as it is, and what the user is told to do.
func TestAnExtensionThatCannotBeBroughtBackSaysWhy(t *testing.T) {
	for name, c := range map[string]struct {
		next, want string
	}{
		"nothing newer":              {"", "notes is up to date (version 1.0.0) but cannot be used: needs nestbox 0.9.0 or newer; this is 0.5.0. Run 'nestbox extensions update notes'."},
		"the newest does not either": {twoCommands + lacks, "notes stays at version 1.0.0: needs nestbox 0.9.0 or newer; this is 0.5.0. Run 'nestbox extensions update notes'."},
		"a new action": {strings.Replace(twoCommands, adds, adds+", "+drops, 1),
			"notes stays at version 1.0.0: version 1.1.0 brings something to decide (Claude can drop a note). Run 'nestbox extensions update notes'."},
		"an action is a query": {strings.Replace(twoCommands, `"kind": "action"`, `"kind": "query"`, 1),
			`notes stays at version 1.0.0: version 1.1.0 brings something to decide (Claude can run "add" in every conversation; until now it was yours to allow). Run 'nestbox extensions update notes'.`},
		"it may do more":        {twoCommands + `, "report": {"every": "6h", "run": ["./go.sh"]}`, "notes stays at version 1.0.0: version 1.1.0 brings something to decide ("},
		"its preparation fails": {twoCommands + `, "environment": [{"name": "plain", "setup": ["false"]}]`, "notes stays at version 1.0.0: version 1.1.0: "},
	} {
		r := newRepo(t)
		r.tag("1.0.0", twoCommands+lacks)
		w, _ := newVersionsOn(t, "0.5.0", ownGitPath(t), 1<<30, func(lay layout.Layout) {
			installedOne(t, r)(lay)
			put(t, lay, "here", extdir.Head("here", "1.0.0", "b")+lacks+`, "commands": [`+goes+`]}`, extform.Record{})
		})
		if c.next != "" {
			r.tag("1.1.0", c.next)
		}
		w.switched("sw-1", switchlog.CallerUpdate, switchlog.OutcomeDone, "notes", "here")
		a := w.after()
		if !a.Over || len(a.Rows) != 2 || a.Rows[0].Runs || !strings.HasPrefix(a.Rows[0].Text, c.want) || a.Rows[1].Runs ||
			!strings.HasPrefix(a.Rows[1].Text, "here cannot run: ") || !strings.HasSuffix(a.Rows[1].Text, "Its files are in ~/here; change them there.") {
			t.Errorf("%s: %+v", name, a)
		}
		if len(w.left("notes")) != 0 || w.row("notes").Version != "1.0.0" {
			t.Errorf("%s: at %s, there stays %v", name, w.row("notes").Version, w.left("notes"))
		}
	}
}

// One whose update takes too long holds the others up no longer, and goes on.
func TestAnUpdateAfterASwitchIsNotWaitedForForEver(t *testing.T) {
	r := newRepo(t)
	r.tag("1.0.0", twoCommands+lacks)
	w, _ := newVersionsOn(t, "0.5.0", ownGitPath(t), 1, installedOne(t, r))
	r.tag("1.1.0", twoCommands+`, "environment": [{"name": "plain", "setup": ["true"]}]`)
	w.switched("sw-1", switchlog.CallerUpdate, switchlog.OutcomeDone, "notes")
	if a := w.after(); a.Over || len(a.Changing) != 1 || a.Changing[0] != "notes" {
		t.Errorf("under way: %+v", a)
	}
	w.Advance(20 * time.Minute)
	if a := w.after(); !a.Over || len(a.Rows) != 1 || a.Rows[0].Text != "notes is still being updated; 'nestbox extensions' shows how it stands." {
		t.Errorf("%+v", a)
	}
	if core.Extensions(w.c).AfterSwitch().Switch != "sw-1" {
		t.Error("the other modules are not told")
	}
}

// changesOf are the recorded changes of the kind, the newest first.
func (w *world) changesOf(kind string) (ids []string) {
	w.t.Helper()
	all, err := w.c.Changes().Records()
	if err != nil {
		w.t.Fatal(err)
	}
	for _, r := range all {
		if r.Kind == kind {
			ids = append(ids, r.ID)
			if strings.Contains(r.Source, "unknown") {
				w.t.Errorf("%s was asked for by %q", r.ID, r.Source)
			}
		}
	}
	return ids
}

// A nestbox that ends in the middle of an update leaves it as it was; the next one goes
// through the extensions again.
func TestANestboxThatStartsAgainGoesOnWithTheExtensions(t *testing.T) {
	r := newRepo(t)
	r.tag("1.0.0", twoCommands+lacks)
	w, goesOn := newVersionsOn(t, "0.5.0", ownGitPath(t), 1, installedOne(t, r))
	r.tag("1.1.0", twoCommands+`, "environment": [{"name": "plain", "setup": ["true"]}]`)
	w.switched("sw-1", switchlog.CallerUpdate, switchlog.OutcomeDone, "notes")
	if a := w.after(); a.Over || len(a.Changing) != 1 {
		t.Fatalf("%+v", a)
	}
	goesOn()
	w.Advance(5 * time.Second)
	if a := w.after(); a.Switch != "sw-1" || !a.Over || len(a.Rows) != 1 || a.Rows[0].Text != "notes was updated from version 1.0.0 to 1.1.0 and runs again." || w.row("notes").Version != "1.1.0" {
		t.Errorf("%+v, at %s", a, w.row("notes").Version)
	}
}

// Where this nestbox does not read the manifest of the version in use at all, what was
// agreed to is known from the record: a service that was asked about is nothing new.
func TestWhatWasAgreedToIsKnownWithoutTheFormerManifest(t *testing.T) {
	for asked, want := range map[bool]string{true: "notes was updated from version 1.0.0 to 1.1.0 and runs again.",
		false: "notes stays at version 1.0.0: version 1.1.0 brings something to decide ("} {
		r := newRepo(t)
		r.tag("1.0.0", twoCommands+`, "unheard_of": {}`)
		w, _ := newVersionsOn(t, "0.5.0", ownGitPath(t), 1<<30, func(lay layout.Layout) {
			installedOne(t, r)(lay)
			if err := coretest.ChangeExtension(lay, "notes", func(r *extform.Row) { r.ServiceAsked = asked }); err != nil {
				t.Fatal(err)
			}
		})
		r.tag("1.1.0", twoCommands)
		w.switched("sw-1", switchlog.CallerUpdate, switchlog.OutcomeDone, "notes")
		if a := w.after(); len(a.Rows) != 1 || !strings.HasPrefix(a.Rows[0].Text, want) {
			t.Errorf("asked about its service %v: %+v", asked, a)
		}
	}
}

// Only nestbox itself needs no yes for it: a person's update waits for one, as ever.
func TestAnUpdateThatAPersonAsksForStillNeedsAYes(t *testing.T) {
	r := newRepo(t)
	r.tag("1.0.0", twoCommands)
	w, _ := newVersions(t, 1<<30, installedOne(t, r))
	r.tag("1.1.0", twoCommands)
	p, e := w.atTerminal(extform.KindUpdate, extform.UpdateContent{Extension: "notes"})
	if e != nil || !p.NeedsConfirm || !p.Ask || p.AppliedAtOnce || w.row("notes").Version != "1.0.0" {
		t.Errorf("%+v, %+v", p, e)
	}
}

// One with the name of a command that nestbox has now is not updated.
func TestAnExtensionWithTheNameOfACommandStays(t *testing.T) {
	w, _ := newVersionsOn(t, "0.5.0", ownGitPath(t), 1<<30, func(lay layout.Layout) {
		put(t, lay, "extensions", extdir.Head("extensions", "1.0.0", "b")+lacks+`, "commands": [`+goes+`]}`, extform.Record{})
	})
	w.switched("sw-1", switchlog.CallerUpdate, switchlog.OutcomeDone, "extensions")
	if a := w.after(); len(a.Rows) != 1 || a.Rows[0].Text != "extensions cannot run, since nestbox has a command of this name. Run 'nestbox extensions remove extensions', then add it again with --as <another name>." {
		t.Errorf("%+v", a)
	}
}

// A new permission alone is something to decide, though no choice goes with it.
func TestANewPermissionIsNotTakenWithoutAYes(t *testing.T) {
	r := newRepo(t)
	r.tag("1.0.0", `, "commands": [`+goes+`, `+adds+`]`+lacks)
	w, _ := newVersionsOn(t, "0.5.0", ownGitPath(t), 1<<30, installedOne(t, r)) // who was asked about a service before
	r.tag("1.1.0", twoCommands)
	w.switched("sw-1", switchlog.CallerUpdate, switchlog.OutcomeDone, "notes")
	if a := w.after(); len(a.Rows) != 1 || !strings.HasPrefix(a.Rows[0].Text, "notes stays at version 1.0.0: version 1.1.0 brings something to decide (A background service runs") {
		t.Errorf("%+v", a)
	}
}
