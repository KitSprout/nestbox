package extensions_test

import (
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
	if a.Switch != "sw-3" || !a.Over || len(a.Changing) != 0 || len(a.Rows) != 1 ||
		a.Rows[0] != (extform.Brought{Name: "notes", Runs: true, Text: "notes was updated from version 1.0.0 to 1.1.0 and runs again."}) {
		t.Errorf("%+v", a)
	}
	if row := w.row("notes"); row.Version != "1.1.0" || row.Previous != "1.0.0" || fileIn(w.Layout.ExtensionDataPrev("notes"), "is") != "one" || w.Keeper.PIDOf(ipc.Extension("notes")) == 0 {
		t.Errorf("%+v", row)
	}
	w.Restart()
	w.Settle()
	if a := w.after(); a.Switch != "" {
		t.Errorf("a switch that ended before this start is gone through again: %+v", a)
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
			!strings.HasPrefix(a.Rows[1].Text, "here rests: ") || !strings.HasSuffix(a.Rows[1].Text, "It runs in place from ~/here; change it there.") {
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
	if a := w.after(); !a.Over || len(a.Rows) != 1 || a.Rows[0].Text != "notes is still being updated. Run 'nestbox extensions update notes'." {
		t.Errorf("%+v", a)
	}
	if core.Extensions(w.c).AfterSwitch().Switch != "sw-1" {
		t.Error("the other modules are not told")
	}
}
