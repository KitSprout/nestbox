package extensions_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extensions"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// What an open session is offered follows a write at once.
func TestASessionsListFollowsAWrite(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.addActs(extform.Allowed{All: true})
	core.Extensions(w.c).Changed("acts")
	tools := func(mark string) (r extform.ToolsListReply) {
		w.Decode(w.Call(coretest.ToolOf("web", "a"), false, extform.OpToolsList, extform.ToolsListArgs{Mark: mark}), &r)
		return r
	}
	first := tools("")
	c := coretest.ToolOf("web", "a")
	c.PID = os.Getpid()
	req, err := api.NewPluginRequest(extform.OpToolsList, "", extform.ToolsListArgs{Mark: first.Mark})
	if err != nil {
		t.Fatal(err)
	}
	var got *api.Response
	w.W.Request(c, req, func(r api.Response) { got = &r })
	w.Settle()
	if got != nil {
		t.Fatal("answered before anything changed")
	}
	p, e := w.atTerminal(extform.KindSet, extform.SetContent{Extension: "acts", Choices: extform.Wanted{Sessions: map[string]extform.Who{"do": {}}}})
	if e != nil {
		t.Fatalf("%+v", e)
	}
	w.yes(p.ID)
	var now extform.ToolsListReply
	if got == nil {
		t.Fatal("not told")
	}
	w.Decode(*got, &now)
	if n := listedNames(now); slices.Contains(n, "ext_acts_do") || !slices.Contains(n, "ext_acts_look") {
		t.Errorf("after the tick was taken: %q", n)
	}
}

// The data folders that a command of an earlier version left are put in order once the
// switch can no longer go back, and nothing of the extension runs before.
func TestDataLeftByACutOffChangeIsSettledOnceTheSwitchIsThrough(t *testing.T) {
	t.Parallel()
	w := coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		put(t, lay, "notes", extdir.Head("notes", "1.0.0", "b")+query+`]}`, extform.Record{})
		if err := coretest.ChangeExtension(lay, "notes", func(r *extform.Row) { r.Unsettled = disk.LeftBefore }); err != nil {
			t.Fatal(err)
		}
		for _, dir := range []string{"data.swap", "data.prev"} {
			if err := os.MkdirAll(filepath.Join(lay.Extension("notes"), dir, dir), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "0.4.1", To: "0.5.0"}
		j.Begin(switchlog.StageStart, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
		coretest.PlantJournal(t, lay, j)
	}}, extensions.New())
	run := func() *api.Error {
		return w.Call(coretest.Terminal(), true, extrun.OpRun, extrun.RunArgs{Extension: "notes", Command: "list"}).Error
	}
	w.Advance(time.Minute)
	if e := run(); e == nil || !strings.Contains(e.Message, "are not in order yet") {
		t.Errorf("during the switch: %+v", e)
	}
	if _, err := os.Stat(filepath.Join(w.Layout.Extension("notes"), "data.swap", "data.swap")); err != nil {
		t.Errorf("touched during the switch: %v", err)
	}
	if err := os.Remove(w.Layout.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	w.Advance(time.Minute)
	if e := run(); e != nil {
		t.Errorf("after it: %+v", e)
	}
	if _, err := os.Stat(filepath.Join(w.Layout.ExtensionData("notes"), "data.swap")); err != nil {
		t.Errorf("its data: %v", err)
	}
	if r, _ := coretest.ExtensionRow(w.Layout, "notes"); r.Unsettled != "" {
		t.Errorf("the row still says %q", r.Unsettled)
	}
}

// Folders that two could be its data stay as they are, until a person has put one of
// them away.
func TestDataThatOnlyAPersonCanSettleIsLookedAtAgain(t *testing.T) {
	t.Parallel()
	folder := func(lay layout.Layout, n string) string { return filepath.Join(lay.Extension("notes"), n) }
	w := coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		put(t, lay, "notes", extdir.Head("notes", "1.0.0", "b")+query+`]}`, extform.Record{})
		if err := coretest.ChangeExtension(lay, "notes", func(r *extform.Row) { r.Unsettled = disk.LeftBefore }); err != nil {
			t.Fatal(err)
		}
		for _, n := range []string{"data", "data.swap", "data.prev"} {
			if err := os.MkdirAll(filepath.Join(folder(lay, n), n), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}}, extensions.New())
	if x := listOf(w, "notes")[0]; x.State != "problem" || !strings.Contains(x.Reason, folder(w.Layout, "data.swap")) {
		t.Errorf("%s: %s", x.State, x.Reason)
	}
	if err := os.RemoveAll(folder(w.Layout, "data")); err != nil {
		t.Fatal(err)
	}
	w.Advance(2 * time.Minute)
	if x := listOf(w, "notes")[0]; x.State != "ok" {
		t.Errorf("%s: %s", x.State, x.Reason)
	}
	if _, err := os.Stat(filepath.Join(folder(w.Layout, "data"), "data.swap")); err != nil {
		t.Errorf("its data: %v", err)
	}
}
