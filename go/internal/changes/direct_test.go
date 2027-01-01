package changes_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/changes"
	"nestbox/internal/changes/view"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/settingsfile"
	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// pendingEdit is the one pending direct edit, if any.
func (w *world) pendingEdit() (change.RecordReply, bool) {
	var l change.ListReply
	w.Decode(w.Call(coretest.Other(), false, coredecl.OpList, map[string]bool{"all": true}), &l)
	for _, c := range l.Changes {
		if c.Kind == changes.KindDirectEdit && c.State == "pending" {
			return c, true
		}
	}
	return change.RecordReply{}, false
}

func TestAHandEditNeedingConfirmationIsHeldPendingAndNotApplied(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	edited := w.folder + "permission_mode = \"plan\"\n"
	writeFile(t, w.Layout.FolderSettings(), edited)
	w.Advance(6 * time.Second)
	rec, ok := w.pendingEdit()
	if !ok || rec.Source != "a direct edit" || !strings.Contains(rec.Statement, "permission_mode") {
		t.Fatalf("no pending direct edit: %+v", rec)
	}
	if keyMode.For(w.o.c.Settings(), "web").Set {
		t.Fatal("the edit was applied")
	}
	if len(w.EventsOf("unconfirmed_change_detected")) != 1 {
		t.Fatal("no event")
	}
	w.Advance(30 * time.Second)
	if len(w.EventsOf("unconfirmed_change_detected")) != 1 {
		t.Fatal("the same edit was taken up again")
	}
	// Rejected: the file is put back byte for byte, the edit kept.
	w.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: rec.ID})
	if readFile(t, w.Layout.FolderSettings()) != w.folder {
		t.Fatalf("not put back:\n%s", readFile(t, w.Layout.FolderSettings()))
	}
	saved, _ := os.ReadDir(w.Layout.Rejected())
	if len(saved) != 1 {
		t.Fatalf("rejected content kept: %d", len(saved))
	}
	if ev := w.Events(false); len(filterCode(ev, "unconfirmed_change_detected")) != 0 {
		t.Fatal("the event is still open")
	}
}

func TestAConfirmedHandEditIsAppliedAndRestartsWhenIdle(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.FolderSettings(), w.folder+"capacity = 3\n")
	w.Advance(6 * time.Second)
	rec, _ := w.pendingEdit()
	p := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpDisplay, change.IDArgs{ID: rec.ID}))
	w.confirmByCode(p)
	if v := keyCapacity.For(w.o.c.Settings(), "web"); !v.Set || v.V != 3 {
		t.Fatalf("not applied: %+v", v)
	}
	w.Advance(6 * time.Second)
	if _, ok := w.pendingEdit(); ok {
		t.Fatal("the confirmed edit is pending again")
	}
}

func TestAHandEditOfSettingsAppliedAtOnceIsAppliedAndRecorded(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[limits]\nlog_retention = \"48h\"\n")
	w.Advance(6 * time.Second)
	if keyRetention.Get(w.o.c.Settings()) != 48*time.Hour {
		t.Fatal("not applied")
	}
	var l change.ListReply
	w.Decode(w.Call(coretest.Other(), false, coredecl.OpList, map[string]bool{"all": true}), &l)
	if len(l.Changes) == 0 || l.Changes[0].Kind != changes.KindDirectEdit || l.Changes[0].State != "applied" ||
		l.Changes[0].New != `"48h"` {
		t.Fatalf("record %+v", l.Changes)
	}
	if len(w.EventsOf("unconfirmed_change_detected")) != 0 {
		t.Fatal("an event for a setting applied at once")
	}
	r := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: l.Changes[0].ID}))
	if r.State != "applied" || keyRetention.Get(w.o.c.Settings()) != 720*time.Hour {
		t.Fatalf("revert %+v", r)
	}
}

func TestAMalformedSettingsFileOpensConfigInvalidAndTheCopyStays(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "schema = 2\n[usage]\ninterval = \"20m\"\n")
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[usage\n")
	w.Advance(6 * time.Second)
	if len(filterCode(w.Events(false), "config_invalid")) != 1 || keyInterval.Get(w.o.c.Settings()) != 20*time.Minute {
		t.Fatal("no config_invalid, or the copy left force")
	}
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[usage]\ninterval = \"20m\"\n")
	w.Advance(6 * time.Second)
	if len(filterCode(w.Events(false), "config_invalid")) != 0 {
		t.Fatal("still open after the fix")
	}
}

// confirmAs puts content into a settings file and its confirmed copy, as
// another version of nestbox left them.
func (w *world) confirmAs(t *testing.T, f settings.File, content string) {
	t.Helper()
	writeFile(t, settingsfile.Path(w.Layout, f), content)
	writeFile(t, filepath.Join(w.Layout.Confirmed(), f.Name()), content)
}

func TestAConfirmedValueThisVersionCannotUseIsToldAndEveryFolderStays(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "schema = 2\n[usage]\ninterval = \"20m\"\n")
	w.confirmAs(t, settings.FoldersFile, w.folder+"capacity = \"many\"\n")
	w.confirmAs(t, settings.HostFile, "schema = 2\n[usage]\ninterval = \"20m\"\n[update]\nclaude = \"never\"\n")
	w.Restart()
	set := w.o.c.Settings()
	if !set.HasFolder("web") || keyInterval.Get(set) != 20*time.Minute {
		t.Fatal("one value took the rest out of force")
	}
	open := filterCode(w.Events(false), "config_invalid")
	if len(open) != 2 {
		t.Fatalf("config_invalid opened %d times, want once for each file", len(open))
	}
	for _, e := range open {
		if !strings.Contains(e.What, "claude") && !strings.Contains(e.What, "capacity") || strings.Contains(e.What, "copy stays") {
			t.Errorf("the event says %q", e.What)
		}
	}

	// Another setting can be changed meanwhile, and the value itself put right,
	// also to what it counts as now.
	w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "usage.interval", Value: "30m"}))
	if got := keyInterval.Get(w.o.c.Settings()); got != 30*time.Minute {
		t.Fatalf("usage.interval is %v", got)
	}
	w.Advance(6 * time.Second)
	if len(filterCode(w.Events(false), "config_invalid")) != 2 {
		t.Fatal("closed though the values are still there")
	}
	w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "update.claude", Value: "auto"}))
	w.Advance(6 * time.Second)
	if open := filterCode(w.Events(false), "config_invalid"); len(open) != 1 {
		t.Fatalf("%d open after one was put right", len(open))
	}

	// A version that can use the value finds the event of the one before.
	w.confirmAs(t, settings.FoldersFile, w.folder+"capacity = 3\n")
	w.Restart()
	if len(filterCode(w.Events(false), "config_invalid")) != 0 {
		t.Fatal("still open though every value can be used")
	}
}

func TestTheMenusSaveTakesOutAValueThisVersionCannotUse(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.confirmAs(t, settings.HostFile, "schema = 2\n[update]\nclaude = \"never\"\n")
	w.Restart()
	r := w.Call(coretest.Terminal(), true, changes.KindMany, edits{Keys: []keyEdit{{Key: "update.claude"}}}.content())
	if !r.OK {
		t.Fatalf("refused: %+v", r.Error)
	}
	var p changes.SaveReply
	w.Decode(r, &p)
	if p.NeedsConfirm {
		w.confirmByCode(p.Proposed)
	}
	w.Advance(6 * time.Second)
	if s := readFile(t, w.Layout.HostSettings()); strings.Contains(s, "never") || len(filterCode(w.Events(false), "config_invalid")) != 0 {
		t.Fatalf("still there:\n%s", s)
	}
}

func TestAHandEditBesideAValueThisVersionCannotUseIsTakenUp(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.confirmAs(t, settings.HostFile, "schema = 2\n[update]\nclaude = \"never\"\n")
	w.Restart()
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[usage]\ninterval = \"20m\"\n[update]\nclaude = \"never\"\n")
	w.Advance(6 * time.Second)
	if keyInterval.Get(w.o.c.Settings()) != 20*time.Minute || len(filterCode(w.Events(false), "config_invalid")) != 1 {
		t.Fatal("the edit was not taken up, or the event closed")
	}
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[usage]\ninterval = \"20m\"\n")
	w.Advance(6 * time.Second)
	if keyInterval.Get(w.o.c.Settings()) != 20*time.Minute || len(filterCode(w.Events(false), "config_invalid")) != 0 {
		t.Fatal("still open after the value is gone")
	}
}

func TestAHandEditThatTakesOutAValueThisVersionCannotUseWaitsForConfirmation(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.confirmAs(t, settings.HostFile, "schema = 2\n[blacklist]\nflags = \"--a\"\n")
	w.Restart()
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n")
	w.Advance(6 * time.Second)
	if _, ok := w.pendingEdit(); !ok || len(filterCode(w.Events(false), "config_invalid")) != 1 {
		t.Fatal("the edit was taken up unasked, or the event closed before it is in force")
	}
}

// A copy that cannot be used at all takes the settings out of force, which the
// user is told; nothing can be changed or edited past it.
func TestAConfirmedCopyThatCannotBeUsedAtAllIsToldAndRefusesChanges(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.confirmAs(t, settings.HostFile, "schema = 3\n[usage]\ninterval = \"20m\"\n")
	w.Restart()
	open := filterCode(w.Events(false), "config_invalid")
	if len(open) != 1 || !strings.Contains(open[0].What, "newer nestbox") {
		t.Fatalf("events %+v", open)
	}
	r := w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "usage.interval", Value: "30m"})
	if r.OK || !strings.Contains(r.Error.Message, "newer nestbox") {
		t.Fatalf("a change of the file: %+v", r)
	}
	writeFile(t, w.Layout.HostSettings(), "schema = 3\n[entry]\npermission_mode = \"plan\"\n")
	w.Advance(6 * time.Second)
	if b := readFile(t, filepath.Join(w.Layout.Confirmed(), "host.toml")); strings.Contains(b, "plan") {
		t.Fatal("an edit of it was taken for confirmed")
	}
}

// After a newer version converted the copy and this one runs again, the copy
// kept from before is in force; the file is told as one that does not read.
func TestACopyThatANewerVersionConvertedGivesWayToTheOneOfBefore(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.confirmAs(t, settings.HostFile, "schema = 3\n[usage]\ninterval = \"30m\"\n")
	writeFile(t, filepath.Join(w.Layout.Confirmed(), settings.FormerCopy(settings.HostFile, settings.FormatVersion)),
		"schema = 2\n[usage]\ninterval = \"20m\"\n")
	w.Restart()
	w.Advance(6 * time.Second)
	if got := keyInterval.Get(w.o.c.Settings()); got != 20*time.Minute {
		t.Errorf("in force: %v", got)
	}
	if open := filterCode(w.Events(false), "config_invalid"); len(open) != 1 || open[0].Fields["file"] != "host.toml" {
		t.Errorf("events %+v", open)
	}
}

func TestAnAcknowledgedLeftOutValueDoesNotHideALaterInvalidEdit(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.confirmAs(t, settings.HostFile, "schema = 2\n[update]\nclaude = \"never\"\n")
	w.Restart()
	open := filterCode(w.Events(false), "config_invalid")
	if len(open) != 1 {
		t.Fatalf("events %+v", open)
	}
	if err := w.W.Events().Ack(t.Context(), open[0].ID, "user"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[usage\n")
	w.Advance(6 * time.Second)
	if open := filterCode(w.Events(false), "config_invalid"); len(open) != 1 || !strings.Contains(open[0].What, "TOML") {
		t.Fatalf("the invalid edit is not told: %+v", open)
	}
}

func TestAHandEditOfAFoldersShortNameIsRefusedOnceAndLeftAsWritten(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	renamed := strings.Replace(w.folder, `"web"`, `"www"`, 1)
	writeFile(t, w.Layout.FolderSettings(), renamed)
	w.Advance(16 * time.Second)
	if readFile(t, w.Layout.FolderSettings()) != renamed {
		t.Fatal("the file was put back without the user's word")
	}
	if n := len(w.EventsOf("change_refused")); n != 1 {
		t.Fatalf("refusals recorded: %d", n)
	}
	if !w.o.c.Settings().HasFolder("web") {
		t.Fatal("the rename took effect")
	}
}

func TestAHandAddedFolderEntryIsPendingAndOnConfirmationGoesThroughTheFoldersAdd(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.FolderSettings(), w.folder+"\n[[folder]]\nshort = \"api\"\npath = \"/srv/api\"\n")
	w.Advance(6 * time.Second)
	rec, ok := w.pendingEdit()
	if !ok || !strings.Contains(rec.Statement, "which adds and trusts /srv/api as api.\n\nAdd folder api: at /srv/api") {
		t.Fatalf("not pending: %+v", rec)
	}
	if w.o.c.Settings().HasFolder("api") {
		t.Fatal("applied before confirmation")
	}
	p := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpDisplay, change.IDArgs{ID: rec.ID}))
	w.confirmByCode(p)
	if len(w.o.listed) != 1 || !strings.Contains(w.o.listed[0], `"path":"/srv/api"`) ||
		!strings.Contains(w.o.listed[0], `"source":"direct_edit:`+rec.ID+`"`) {
		t.Fatalf("the folders add was not asked for: %v", w.o.listed)
	}
	if !w.o.c.Settings().HasFolder("api") {
		t.Fatal("the confirmed copy lacks the entry")
	}
}

func TestAHandRemovedFolderEntryIsPendingAndOnConfirmationGoesThroughTheFoldersRemoval(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.FolderSettings(), "schema = 2\n")
	w.Advance(6 * time.Second)
	rec, ok := w.pendingEdit()
	if !ok || !strings.Contains(rec.Statement, "which removes the folder web.\n\nRemove folder web: ") {
		t.Fatalf("not pending: %+v", rec)
	}
	w.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: rec.ID})
	if !strings.Contains(readFile(t, w.Layout.FolderSettings()), "web") {
		t.Fatal("rejecting did not put the entry back")
	}
	writeFile(t, w.Layout.FolderSettings(), "schema = 2\n")
	w.Advance(6 * time.Second)
	rec, _ = w.pendingEdit()
	p := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpDisplay, change.IDArgs{ID: rec.ID}))
	w.confirmByCode(p)
	if len(w.o.listed) != 1 || !strings.Contains(w.o.listed[0], `"folder":"web"`) {
		t.Fatalf("the folders removal was not asked for: %v", w.o.listed)
	}
}

func TestAPendingDirectEditSurvivesAWardenRestartAndIsNotProposedTwice(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.FolderSettings(), w.folder+"capacity = 3\n")
	w.Advance(6 * time.Second)
	first, _ := w.pendingEdit()
	w.Restart()
	w.Advance(6 * time.Second)
	again, ok := w.pendingEdit()
	if !ok || again.ID != first.ID {
		t.Fatalf("after the restart: %+v", again)
	}
	if keyCapacity.For(w.o.c.Settings(), "web").Set {
		t.Fatal("the restart took up the unconfirmed edit")
	}
	writeFile(t, w.Layout.FolderSettings(), w.folder)
	w.Advance(6 * time.Second)
	if _, ok := w.pendingEdit(); ok {
		t.Fatal("an edit put back by hand is still pending")
	}
}

func TestAModulesConfirmedWriteIsNotADirectEdit(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	if _, err := w.o.c.SettingsFiles().Edit(settingsFolders(), appendFolder("api", w.web+"/api")); err != nil {
		t.Fatal(err)
	}
	w.Advance(6 * time.Second)
	if _, ok := w.pendingEdit(); ok || !w.o.c.Settings().HasFolder("api") {
		t.Fatal("a module's write was taken for a direct edit")
	}
}

func filterCode(ev []events.Event, code string) []events.Event {
	var out []events.Event
	for _, e := range ev {
		if e.Code == code {
			out = append(out, e)
		}
	}
	return out
}

func TestAFileMadeByHandAfterTheFirstStartIsADirectEditAcrossARestart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[entry]\npermission_mode = \"plan\"\n")
	w.Advance(6 * time.Second)
	first, ok := w.pendingEdit()
	if !ok {
		t.Fatal("not held pending")
	}
	w.Restart()
	w.Advance(6 * time.Second)
	if again, ok := w.pendingEdit(); !ok || again.ID != first.ID || keyEntryMode.Get(w.o.c.Settings()).Set {
		t.Fatalf("after the restart: %+v", again)
	}
}

func TestAModuleWriteDuringAPendingHandEditKeepsItsIDAndBothChanges(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.FolderSettings(), w.folder+"capacity = 3\n")
	w.Advance(6 * time.Second)
	first, _ := w.pendingEdit()
	if _, err := w.o.c.SettingsFiles().Edit(settingsFolders(), appendFolder("api", w.web+"/api")); err != nil {
		t.Fatal(err)
	}
	w.Advance(12 * time.Second)
	again, ok := w.pendingEdit()
	if !ok || again.ID != first.ID {
		t.Fatalf("the pending edit was proposed again: %+v", again)
	}
	if keyCapacity.For(w.o.c.Settings(), "web").Set || !w.o.c.Settings().HasFolder("api") {
		t.Fatal("the module write or the pending edit is wrong in force")
	}
	p := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpDisplay, change.IDArgs{ID: first.ID}))
	w.confirmByCode(p)
	if !keyCapacity.For(w.o.c.Settings(), "web").Set || !w.o.c.Settings().HasFolder("api") {
		t.Fatalf("confirming lost one of the changes:\n%s", readFile(t, w.Layout.FolderSettings()))
	}
}

// A file with a missing quote changes nothing: the event names the file and the line,
// no service stops or restarts, the settings are shown as they are in force, and once
// the quote is there the event closes.
func TestAMissingQuoteIsNamedByItsLineAndNothingStops(t *testing.T) {
	t.Parallel()
	const good = "schema = 2\n\n\n# How often the usage is read.\n[usage]\ninterval = \"20m\"\n\n# Claude Code's version.\n\n[update]\n\nclaude = \"off\" # by hand\n"
	bad := strings.Replace(good, `"off"`, `"off`, 1)
	if at := strings.Index(bad, `"off`); strings.Count(bad[:at], "\n") != 11 {
		t.Fatal("the quote is not missing on line 12")
	}
	w := newWorldWith(t, good, &others{spec: true})
	w.Settle()
	was := w.Keeper.Services()
	if len(was) != 2 || was[0].PID == 0 || was[1].PID == 0 {
		t.Fatalf("the services: %+v", was)
	}

	writeFile(t, w.Layout.HostSettings(), bad)
	w.Advance(5 * time.Minute)
	open := filterCode(w.Events(false), "config_invalid")
	if len(open) != 1 || !strings.HasPrefix(open[0].What, "host.toml cannot be read (") || !strings.Contains(open[0].What, "line 12") {
		t.Fatalf("config_invalid: %+v", open)
	}
	if now := w.Keeper.Services(); !reflect.DeepEqual(now, was) {
		t.Errorf("the services were\n%+v\nand are\n%+v", was, now)
	}
	text := renderSettings(t, w.show(coretest.Terminal(), view.ShowArgs{}))
	for _, line := range []string{"usage.interval  = 20m\n", "update.claude  = off\n"} {
		if !strings.Contains(text, line) {
			t.Errorf("no %q in\n%s", line, text)
		}
	}
	r := w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "usage.interval", Value: "30m"})
	if r.OK || r.Error.Code != "config_invalid" || !strings.Contains(r.Error.Message, "line 12") {
		t.Errorf("a change: %+v %s", r.Error, r.Data)
	}

	writeFile(t, w.Layout.HostSettings(), good)
	w.Advance(6 * time.Second)
	if open := filterCode(w.Events(false), "config_invalid"); len(open) != 0 {
		t.Errorf("still open with the quote there: %+v", open)
	}
	if now := w.Keeper.Services(); !reflect.DeepEqual(now, was) {
		t.Errorf("the services after it: %+v", now)
	}
}

// A hand edit that could not be recorded as a change is taken up once it can be: it was not
// refused for what it says.
func TestAHandEditThatCouldNotBeRecordedIsTakenUpLater(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	sql := func(s string) {
		if err := w.o.c.Tx(func(tx *store.Tx) error { _, err := tx.Exec(s); return err }); err != nil {
			t.Fatal(err)
		}
	}
	sql(`CREATE TRIGGER no_insert BEFORE INSERT ON changes BEGIN SELECT RAISE(FAIL, 'no row'); END`)
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n\n[usage]\ninterval = \"20m\"\n")
	w.Advance(6 * time.Second)
	if keyInterval.Get(w.o.c.Settings()) == 20*time.Minute {
		t.Fatal("in force without a record")
	}
	sql(`DROP TRIGGER no_insert`)
	w.Advance(6 * time.Second)
	if keyInterval.Get(w.o.c.Settings()) != 20*time.Minute {
		t.Error("the edit is not in force")
	}
}
