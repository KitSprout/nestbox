package extensions_test

import (
	"fmt"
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
	"nestbox/internal/extension"
	"nestbox/internal/extensions"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/switchlog"
)

// The command line makes a record and has it written: what came between is seen, what it
// takes up is the manifest as it is then, and no session may ask for it.
func TestARecordIsWrittenOnlyFromTheRowItWasMadeFrom(t *testing.T) {
	w := newWorld(t)
	dir := filepath.Join(w.Layout.Home, "notes")
	text := func(kind string) string {
		return extdir.Head("notes", "1.0.0", "b") + `, "settings": [{"key": "token", "ask": "T", "secret": true}], "messages": {"subscribe": [{"kind": "` + kind + `", "run": ["sh"]}]}}`
	}
	put := func(kind string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(text(kind)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	put("message")
	rec := extension.Record{Source: extension.Source{Kind: extension.FromFolder, Address: dir}, Settings: map[string]string{"place": "the-attic"},
		Messages: &extension.Sending{Credential: "h", Handling: extension.HandlingTask, Task: "sort-the-post"}}
	write := func(from int64, r *extension.Record) string {
		t.Helper()
		resp := w.Call(coretest.Terminal(), true, extension.OpWrite, extension.WriteArgs{Extension: "notes", From: from, Record: r})
		if resp.OK {
			return ""
		}
		return resp.Error.Code
	}
	row := func() extension.RowReply {
		t.Helper()
		var r extension.RowReply
		w.Decode(w.Call(coretest.Terminal(), true, extension.OpRow, extension.RowArgs{Extension: "notes"}), &r)
		return r
	}
	if code := write(3, &rec); code != api.CodeNotFound {
		t.Errorf("one that is not installed: %q", code)
	}
	if code := write(0, &rec); code != "" {
		t.Fatalf("added: %q", code)
	}
	first := row()
	if code := write(0, &rec); code != "" || row().Revision != first.Revision { // the answer was lost
		t.Errorf("the same again: %q, %d", code, row().Revision)
	}
	other := rec
	other.Settings = nil
	if code := write(0, &other); code != extension.CodeChanged {
		t.Errorf("another added under the name: %q", code)
	}
	if err := coretest.ChangeExtension(w.Layout, "notes", func(r *extension.Row) { r.Failure, r.Unsettled = "no-token", extension.LeftSwitched }); err != nil {
		t.Fatal(err)
	}
	core.Extensions(w.c).Changed("notes")
	if first.Revision == 0 || first.Settings["place"] != "the-attic" || !manifest.Takes(first.Messages.Subscribe, "message") {
		t.Errorf("%+v", first)
	}
	put("reply") // counts from the next write on
	core.Extensions(w.c).Changed("notes")
	if s, _ := core.Extensions(w.c).Sending("notes"); !manifest.Takes(s.Subscribe, "message") {
		t.Errorf("before it: %+v", s)
	}
	if code := write(first.Revision, &rec); code != "" || row().Revision != first.Revision+1 || row().Failure != "no-token" || row().Unsettled != extension.LeftSwitched {
		t.Errorf("changed: %q, %+v", code, row())
	}
	if code := write(first.Revision, &other); code != extension.CodeChanged {
		t.Errorf("from the row before: %q", code)
	}
	if s, _ := core.Extensions(w.c).Sending("notes"); !manifest.Takes(s.Subscribe, "reply") || manifest.Takes(s.Subscribe, "message") {
		t.Errorf("after it: %+v", s)
	}
	// A manifest that is gone for a moment takes nothing away.
	if err := os.Remove(filepath.Join(dir, manifest.File)); err != nil {
		t.Fatal(err)
	}
	if code := write(first.Revision+1, &rec); code != "" || !manifest.Takes(row().Messages.Subscribe, "reply") {
		t.Errorf("without a manifest: %q, %+v", code, row())
	}
	put("reply")
	secret := rec
	secret.Settings = map[string]string{"token": "hush-hush"}
	secret.Settings["place"] = "the-attic"
	if code := write(first.Revision+2, &secret); code != "" || len(row().Settings) != 1 || row().Settings["place"] != "the-attic" {
		t.Errorf("a secret: %q, %v", code, row().Settings)
	}
	for _, c := range []core.Caller{coretest.Other(), coretest.ToolOf("web", "a"), runIn("web")} {
		for op, args := range map[string]any{extension.OpRow: extension.RowArgs{Extension: "notes"}, extension.OpWrite: extension.WriteArgs{Extension: "notes", From: first.Revision + 3}} {
			if r := w.Call(c, true, op, args); r.OK || r.Error.Exit != api.ExitNotAllowed {
				t.Errorf("%s for %s: %+v", op, c, r)
			}
		}
	}
	for range 2 { // and once more where the answer was lost
		if code := write(first.Revision+3, nil); code != "" {
			t.Errorf("removed: %q", code)
		}
	}
	if r := w.Call(coretest.Terminal(), true, extension.OpRow, extension.RowArgs{Extension: "notes"}); r.OK || r.Error.Code != api.CodeNotFound {
		t.Errorf("after its removal: %+v", r)
	}
	// Added again it does not pass for the one before.
	w.Advance(time.Minute)
	if code := write(0, &other); code != "" || row().Revision <= first.Revision+3 {
		t.Errorf("added again: %q, %d", code, row().Revision)
	}
	for _, r := range w.Logs.Records() {
		for _, s := range []string{"hush-hush", "the-attic", "sort-the-post"} {
			if strings.Contains(fmt.Sprintf("%+v", r), s) {
				t.Errorf("%q is in the log: %+v", s, r)
			}
		}
	}
	for _, e := range w.Events(true) {
		if strings.Contains(fmt.Sprintf("%+v", e), "hush-hush") {
			t.Errorf("in an event: %+v", e)
		}
	}
}

// What an open session is offered follows a write at once.
func TestASessionsListFollowsAWrite(t *testing.T) {
	w := newWorld(t)
	w.addActs(extension.Allowed{All: true})
	core.Extensions(w.c).Changed("acts")
	tools := func(mark string) (r extension.ToolsListReply) {
		w.Decode(w.Call(coretest.ToolOf("web", "a"), false, extension.OpToolsList, extension.ToolsListArgs{Mark: mark}), &r)
		return r
	}
	first := tools("")
	c := coretest.ToolOf("web", "a")
	c.PID = os.Getpid()
	req, err := api.NewPluginRequest(extension.OpToolsList, "", extension.ToolsListArgs{Mark: first.Mark})
	if err != nil {
		t.Fatal(err)
	}
	var got *api.Response
	w.W.Request(c, req, func(r api.Response) { got = &r })
	w.Settle()
	if got != nil {
		t.Fatal("answered before anything changed")
	}
	r, _ := coretest.ExtensionRow(w.Layout, "acts")
	r.Record.Allowed = nil
	if resp := w.Call(coretest.Terminal(), true, extension.OpWrite, extension.WriteArgs{Extension: "acts", From: r.Revision, Record: &r.Record}); !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
	var now extension.ToolsListReply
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
	w := coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		put(t, lay, "notes", extdir.Head("notes", "1.0.0", "b")+query+`]}`, extension.Record{})
		if err := coretest.ChangeExtension(lay, "notes", func(r *extension.Row) { r.Unsettled = extension.LeftBefore }); err != nil {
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
		return w.Call(coretest.Terminal(), true, extension.OpRun, extension.RunArgs{Extension: "notes", Command: "list"}).Error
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
// them away; a command that is at work on them is not disturbed.
func TestDataThatOnlyAPersonCanSettleIsLookedAtAgain(t *testing.T) {
	folder := func(lay layout.Layout, n string) string { return filepath.Join(lay.Extension("notes"), n) }
	w := coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		put(t, lay, "notes", extdir.Head("notes", "1.0.0", "b")+query+`]}`, extension.Record{})
		if err := coretest.ChangeExtension(lay, "notes", func(r *extension.Row) { r.Unsettled = extension.LeftBefore }); err != nil {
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
	unlock, err := extension.TryLockExtension(w.Layout, "notes")
	if err != nil {
		t.Fatal(err)
	}
	w.Advance(2 * time.Minute)
	if _, err := os.Stat(folder(w.Layout, "data.swap")); err != nil {
		t.Errorf("moved beside a command: %v", err)
	}
	unlock()
	w.Advance(2 * time.Minute)
	if x := listOf(w, "notes")[0]; x.State != "ok" {
		t.Errorf("%s: %s", x.State, x.Reason)
	}
	if _, err := os.Stat(filepath.Join(folder(w.Layout, "data"), "data.swap")); err != nil {
		t.Errorf("its data: %v", err)
	}
}
