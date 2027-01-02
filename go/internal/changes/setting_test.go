package changes_test

import (
	"nestbox/internal/core/facts"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/changes"
	"nestbox/internal/changes/stored"
	"nestbox/internal/changes/view"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

func TestASettingAppliedAtOnceIsRecordedShownAndRevertible(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "usage.interval", Value: "20m"}))
	if !p.AppliedAtOnce || p.State != "applied" {
		t.Fatalf("not applied at once: %+v", p)
	}
	if got := w.o.c.Settings(); keyInterval.Get(got) != 20*time.Minute {
		t.Fatalf("in force: %v", keyInterval.Get(got))
	}
	if !strings.Contains(readFile(t, w.Layout.HostSettings()), `"20m"`) {
		t.Fatalf("host.toml:\n%s", readFile(t, w.Layout.HostSettings()))
	}
	rec := w.record(p.ID)
	if rec.Old != `"10m"` || rec.New != `"20m"` || rec.AskedBy == "" {
		t.Fatalf("record %+v", rec)
	}
	var shown view.Shown
	w.Decode(w.Call(coretest.Other(), false, changes.OpShow, view.ShowArgs{Folder: "web"}), &shown)
	found := false
	for _, v := range shown.Nestbox {
		found = found || v.Key == "usage.interval" && v.Value == `"20m"` && v.Set
	}
	if !found {
		t.Fatalf("the query does not show the new value: %+v", shown.Nestbox)
	}
	r := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: p.ID}))
	if r.State != "applied" || keyInterval.Get(w.o.c.Settings()) != 10*time.Minute {
		t.Fatalf("revert %+v, in force %v", r, keyInterval.Get(w.o.c.Settings()))
	}
}

// Whether a service starts with a session also decides which computer it is
// in the Claude app, so the confirmation says what that costs.
func TestAChangeOfAServicesFirstSessionSaysWhatItCosts(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	costs := func(key, value, folder string) bool {
		t.Helper()
		args := map[string]any{"key": key, "value": value}
		if folder != "" {
			args["folder"] = folder
		}
		return strings.Contains(w.proposed(w.propose(w.entry(), changes.KindSetting, args)).Statement, "another computer in the Claude app")
	}
	if !costs("folder.create_session", "true", "web") || !costs("folder.spawn", "session", "web") {
		t.Error("the cost is not said")
	}
	if costs("folder.spawn", "worktree", "web") || costs("folder.capacity", "8", "web") {
		t.Error("a cost is said that does not come")
	}
}

func TestAStartOptionFromTheEntryAppliesOnlyOnceConfirmedAndRestartsWhenIdle(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	p := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]any{"key": "folder.permission_mode", "value": "plan", "folder": "web"}))
	if !p.NeedsConfirm || p.State != "pending" {
		t.Fatalf("not pending: %+v", p)
	}
	for _, want := range []string{"for web", "folder.permission_mode", "Applies by restarting web when it is idle.", "created afterwards"} {
		if !strings.Contains(p.Statement, want) {
			t.Fatalf("the description lacks %q:\n%s", want, p.Statement)
		}
	}
	if keyMode.For(w.o.c.Settings(), "web").Set {
		t.Fatal("applied before confirmation")
	}
	if st := w.confirmInEntry(p); st.State != "applied" {
		t.Fatalf("state %+v", st)
	}
	if v := keyMode.For(w.o.c.Settings(), "web"); !v.Set || v.V != "plan" {
		t.Fatalf("in force %+v", v)
	}
	if !strings.Contains(readFile(t, w.Layout.FolderSettings()), `permission_mode = "plan"`) {
		t.Fatalf("folders.toml:\n%s", readFile(t, w.Layout.FolderSettings()))
	}
	if waits := w.W.Waits(ipc.Folder("web")); len(waits) != 0 {
		t.Fatalf("the apply still waits though the folder is idle: %+v", waits)
	}
}

func TestAListedFoldersSessionCannotProposeOrConfirmAChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	r := w.propose(coretest.ToolOf("web", "cse_w"), changes.KindSetting,
		map[string]any{"key": "usage.interval", "value": "1m"})
	if r.OK {
		t.Fatal("a folder's session proposed a change")
	}
	if !strings.Contains(r.Error.Message+r.Error.Where, "entry") {
		t.Fatalf("the refusal does not say where: %+v", r.Error)
	}
	if keyInterval.Get(w.o.c.Settings()) != 10*time.Minute || len(w.EventsOf("change_refused")) == 0 {
		t.Fatal("a refused change took effect or was not recorded")
	}
	direct := w.Call(coretest.ToolOf("web", "cse_w"), false, changes.KindSetting, setArgs{Key: "usage.interval", Value: "1m"})
	if direct.OK {
		t.Fatal("a folder's session called the change operation")
	}
}

func TestAChangeCommandWithoutARealTerminalIsRefusedWithExitThree(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	r := w.Call(coretest.Terminal(), false, changes.KindSetting, setArgs{Key: "folder.capacity", Value: "4", Folder: "web"})
	if r.OK || r.Error.Exit != 3 {
		t.Fatalf("answer %+v", r)
	}
	p := w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting,
		setArgs{Key: "folder.capacity", Value: "4", Folder: "web"}))
	if !p.Ask {
		t.Fatal("no code drawn for the terminal")
	}
	if st := w.confirmByCode(p); st.State != "applied" {
		t.Fatalf("state %+v", st)
	}
}

func TestAStartOptionThatKeepsTheServiceDownFallsBack(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	p := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]any{"key": "folder.capacity", "value": "8", "folder": "web"}))
	w.confirmInEntry(p)
	if v := keyCapacity.For(w.o.c.Settings(), "web"); !v.Set || v.V != 8 {
		t.Fatalf("not applied: %+v", v)
	}
	w.Advance(3*time.Minute + time.Second)
	if v := keyCapacity.For(w.o.c.Settings(), "web"); v.Set {
		t.Fatalf("not fallen back: %+v", v)
	}
	ev := w.EventsOf("settings_rolled_back")
	if len(ev) != 1 || ev[0].Folder != "web" || !strings.Contains(ev[0].Fields["restored"], "folder.capacity") {
		t.Fatalf("events %+v", ev)
	}
	if !strings.Contains(ev[0].What, "(the service did not come online within") {
		t.Fatalf("the what does not name the short reason: %q", ev[0].What)
	}
	st := w.o.c.Status()
	if v, ok := st.Folders["web"]["settings_rolled_back"]; !ok || v.Value != true {
		t.Fatalf("status %+v", st.Folders["web"])
	}
}

func TestAStartOptionWatchSurvivesAWardenRestart(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	p := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]any{"key": "folder.capacity", "value": "8", "folder": "web"}))
	w.confirmInEntry(p)
	w.Advance(time.Minute)
	w.Restart()
	w.Advance(2*time.Minute + time.Second)
	if v := keyCapacity.For(w.o.c.Settings(), "web"); v.Set {
		t.Fatalf("not fallen back after the restart: %+v", v)
	}
}

func TestBlacklistedStartOptionsAndSettingKeysAreRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "schema = 2\n\n[blacklist]\nflags = [\"--chrome\"]\nsettings = [\"model\"]\n")
	r := w.Call(coretest.Terminal(), true, changes.KindSetting,
		setArgs{Key: "folder.service.extra_flags", Value: `["--chrome"]`, Folder: "web"})
	if r.OK || r.Error.Exit != 1 || r.Error.Code != "blacklisted" {
		t.Fatalf("answer %+v", r)
	}
	r = w.Call(coretest.Terminal(), true, changes.KindClaudeSetting, stored.Claude{Target: "user", Path: "model",
		Value: []byte(`"opus"`)})
	if r.OK || r.Error.Code != "blacklisted" {
		t.Fatalf("answer %+v", r)
	}
	if len(w.EventsOf("change_refused")) != 2 {
		t.Fatalf("refusals recorded: %d", len(w.EventsOf("change_refused")))
	}
	// A hand edit of Claude Code's files is not affected.
	writeFile(t, w.Layout.UserSettings(), `{"model":"opus"}`)
	w.Advance(10 * time.Second)
	if readFile(t, w.Layout.UserSettings()) != `{"model":"opus"}` {
		t.Fatal("a hand edit was touched")
	}
}

func TestAValueTheKeyRefusesIsAUsageError(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	r := w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "usage.interval", Value: "soon"})
	if r.OK || r.Error.Exit != 2 {
		t.Fatalf("answer %+v", r)
	}
	r = w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "nope.key", Value: "1"})
	if r.OK || r.Error.Exit != 2 {
		t.Fatalf("answer %+v", r)
	}
	r = w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "folder.path", Value: "/x", Folder: "web"})
	if r.OK || r.Error.Exit != 1 {
		t.Fatalf("a path change: %+v", r)
	}
	_ = os.Remove
	_ = filepath.Join
}

func TestTheEntrysStartModeIsAnEntryKeyAndDontAskSaysHowToConfirm(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]any{"key": "folder.permission_mode", "value": "dontAsk", "folder": "entry"}))
	if !strings.Contains(p.Statement, "entry.permission_mode") || !strings.Contains(p.Statement, "confirmed only at a terminal") {
		t.Fatalf("description:\n%s", p.Statement)
	}
	w.confirmInEntry(p)
	if v := keyEntryMode.Get(w.o.c.Settings()); v.V != "dontAsk" {
		t.Fatalf("in force %+v", v)
	}
}

func TestStartOptionsNestboxSetsOrTheVersionDoesNotAcceptAreRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.o.c.Publish(facts.SetClaudeInUse("2.1.351"))
	r := w.Call(coretest.Terminal(), true, changes.KindSetting,
		setArgs{Key: "folder.service.extra_flags", Value: `["--settings=x"]`, Folder: "web"})
	if r.OK || !strings.Contains(r.Error.Message, "permission") && !strings.Contains(r.Error.Message, "nestbox") {
		t.Fatalf("an option nestbox sets: %+v", r)
	}
	r = w.Call(coretest.Terminal(), true, changes.KindSetting,
		setArgs{Key: "folder.service.extra_flags", Value: `["--no-such-option"]`, Folder: "web"})
	if r.OK || !strings.Contains(r.Error.Message, "folder.service.extra_flags of web needs the start option --no-such-option, which Claude Code 2.1.351 lacks") {
		t.Fatalf("an option the version lacks: %+v", r)
	}
}

// confirmCapacity confirms capacity 8 for web from the entry.
func (w *world) confirmCapacity() {
	w.T.Helper()
	p := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]any{"key": "folder.capacity", "value": "8", "folder": "web"}))
	w.confirmInEntry(p)
	if v := keyCapacity.For(w.o.c.Settings(), "web"); !v.Set || v.V != 8 {
		w.T.Fatalf("not applied: %+v", v)
	}
}

func TestNestboxsOwnRestartIsNotAFailedStartOfTheNewOptions(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	w.Settle()
	w.confirmCapacity()
	w.Settle()
	w.Keeper.Exit("web", 1)
	w.Settle()
	w.Keeper.Exit("web", 1)
	w.Settle()
	if v := keyCapacity.For(w.o.c.Settings(), "web"); !v.Set || len(w.EventsOf("settings_rolled_back")) != 0 {
		t.Fatalf("two failed starts fell back: %+v", v)
	}
}

func TestStartOptionsFallBackAfterThreeFailedStarts(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	w.Settle()
	w.confirmCapacity()
	for range 3 {
		w.Settle()
		w.Keeper.Exit("web", 1)
	}
	w.Settle()
	if v := keyCapacity.For(w.o.c.Settings(), "web"); v.Set {
		t.Fatalf("not fallen back after three failed starts: %+v", v)
	}
	ev := w.EventsOf("settings_rolled_back")
	if len(ev) != 1 || !strings.Contains(ev[0].Fields["reason"], "stopped 3 times") {
		t.Fatalf("events %+v", ev)
	}
}

func TestAStartOptionChangedByAConfirmedHandEditFallsBack(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	writeFile(t, w.Layout.FolderSettings(), w.folder+"capacity = 3\n")
	w.Advance(6 * time.Second)
	rec, _ := w.pendingEdit()
	p := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpDisplay, change.IDArgs{ID: rec.ID}))
	w.confirmByCode(p)
	w.Advance(3*time.Minute + time.Second)
	if v := keyCapacity.For(w.o.c.Settings(), "web"); v.Set {
		t.Fatalf("not fallen back: %+v", v)
	}
	if len(w.EventsOf("settings_rolled_back")) != 1 {
		t.Fatal("no settings_rolled_back")
	}
}

// The fall-back writes over an edit by hand of the same option that waits, since the folder
// has to come online again, and its event says which; one of another option stays.
func TestAFallBackNamesTheEditByHandThatItWritesOver(t *testing.T) {
	t.Parallel()
	for edit, want := range map[string]string{"capacity = 9\n": "folder.capacity = 9", "capacity = \"nine\"\n": `folder.capacity = "nine"`,
		"capacity = 9\nspawn = \"nowhere\"\n": "folder.capacity = 9", "capacity = 8\nmodel = \"opus\"\n": ""} {
		w := newWorldWith(t, "", &others{spec: true})
		w.confirmCapacity()
		before := readFile(t, w.Layout.FolderSettings())
		if !strings.Contains(before, "capacity = 8\n") {
			t.Fatalf("the folder's file:\n%s", before)
		}
		writeFile(t, w.Layout.FolderSettings(), strings.Replace(before, "capacity = 8\n", edit, 1))
		w.Advance(3*time.Minute + time.Second)
		w.Advance(6 * time.Second)
		ev := w.EventsOf("settings_rolled_back")
		if len(ev) != 1 || ev[0].Fields["edited"] != want || strings.Contains(ev[0].What, "over an edit by hand that was not confirmed yet (folder.capacity = ") != (want != "") {
			t.Errorf("%q: %+v", edit, ev)
		}
		if s := readFile(t, w.Layout.FolderSettings()); strings.Contains(s, "capacity") || strings.Contains(edit, "opus") != strings.Contains(s, "opus") {
			t.Errorf("%q: the file:\n%s", edit, s)
		}
	}
}

func TestTheRolledBackStatusIsRebuiltAtAWardenRestart(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	w.confirmCapacity()
	w.Advance(3*time.Minute + time.Second)
	w.Restart()
	st := w.o.c.Status()
	if v, ok := st.Folders["web"]["settings_rolled_back"]; !ok || v.Value != true {
		t.Fatalf("status after the restart %+v", st.Folders["web"])
	}
}

func TestTheFallBackEventCarriesTheEndOfTheServicesErrorOutput(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	p := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]any{"key": "folder.capacity", "value": "8", "folder": "web"}))
	w.confirmInEntry(p)
	w.Keeper.Output("web", "", "starting\n"+strings.Repeat("noise line that is long enough\n", 200)+
		"error: --capacity 8 cannot run as root\n")
	w.Advance(3*time.Minute + time.Second)
	ev := w.EventsOf("settings_rolled_back")
	if len(ev) != 1 {
		t.Fatalf("events %+v", ev)
	}
	what := ev[0].What + " " + ev[0].Fields["output"]
	if !strings.Contains(what, "cannot run as root") {
		t.Fatalf("the event lacks the end of the error output: %+v", ev[0])
	}
	if strings.Contains(what, "starting") {
		t.Fatalf("the event carries more than the end of the output: %q", what)
	}
}

func TestTheFallBackEventIsRecordedWithoutOutputWhenTheKeeperDoesNotAnswer(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	p := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]any{"key": "folder.capacity", "value": "8", "folder": "web"}))
	w.confirmInEntry(p)
	w.Keeper.Silent = true
	w.Advance(3*time.Minute + time.Second)
	if len(w.EventsOf("settings_rolled_back")) != 0 {
		t.Fatal("the event was recorded before the wait for the output ended")
	}
	w.Advance(10 * time.Second)
	ev := w.EventsOf("settings_rolled_back")
	if len(ev) != 1 || ev[0].Fields["output"] != "" {
		t.Fatalf("events %+v", ev)
	}
}

func TestAnUnrecognizedStartOptionIsAcceptedWaitsForTheFolderToBeIdleAndThenSaysItIsInUse(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	w.o.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	p := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]any{"key": "folder.service.extra_flags", "value": `["--not-a-known-option"]`, "folder": "web", "now": false}))
	if !p.NeedsConfirm || !strings.Contains(p.Statement, "Applies by restarting web when it is idle.") {
		t.Fatalf("proposal %+v", p)
	}
	w.confirmInEntry(p)
	if got := keyFlags.For(w.o.c.Settings(), "web"); len(got) != 1 || got[0] != "--not-a-known-option" {
		t.Fatalf("in force %+v", got)
	}
	s := w.show(coretest.Other(), view.ShowArgs{Folder: "web"})
	if s.Running == nil || !s.Running.PendingRestart || len(s.Running.Waiting) != 1 ||
		!strings.Contains(renderSettings(t, s), "warning: web restarts when idle to take its new start options;") ||
		!strings.Contains(renderSettings(t, s), "\nStart options until the restart: --capacity 0\n") {
		t.Fatalf("while the folder is busy: running %+v notes %v", s.Running, s.Notes)
	}
	w.o.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	w.Settle()
	s = w.show(coretest.Other(), view.ShowArgs{Folder: "web"})
	if s.Running == nil || s.Running.PendingRestart || len(s.Running.Waiting) != 0 {
		t.Fatalf("after the restart: running %+v notes %v", s.Running, s.Notes)
	}
}

// Runs the keeper was asked to end, for restarts other modules ordered, are
// not failed starts of the new options, whatever status they ended with.
func TestRunsTheKeeperWasAskedToEndAreNotFailedStartsOfTheNewOptions(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	w.Settle()
	w.confirmCapacity()
	w.Settle()
	interrupted := 130
	for i := range 3 {
		w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateExited, ExitCode: &interrupted, Asked: true})
		w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: 9000 + i})
		w.Settle()
	}
	if v := keyCapacity.For(w.o.c.Settings(), "web"); !v.Set || len(w.EventsOf("settings_rolled_back")) != 0 {
		t.Fatalf("asked-for ends counted as failed starts: %+v", v)
	}
}

// The fall-back's restart carries the restart reason of start options.
func TestTheFallBacksRestartIsRecordedAsAnApply(t *testing.T) {
	t.Parallel()
	var got []whenidle.Restarting
	w := newWorldWith(t, "", &others{spec: true, restarts: &got})
	w.Settle()
	w.confirmCapacity()
	for range 3 {
		w.Settle()
		w.Keeper.Exit("web", 1)
	}
	w.Settle()
	if len(w.EventsOf("settings_rolled_back")) != 1 {
		t.Fatal("not fallen back")
	}
	for _, r := range got {
		if r.Reason != "apply" {
			t.Fatalf("restart notified with reason %q, want apply: %+v", r.Reason, got)
		}
	}
	if len(got) < 2 {
		t.Fatalf("restarts notified %+v, want the change's and the fall-back's", got)
	}
	// The user's change began the service's record anew; the fall-back is nestbox's and
	// follows no end of its own.
	if r, _ := w.o.c.Services().Record(ipc.Folder("web")); r.Restarts != 3 {
		t.Fatalf("%d restarts since the change, want those after the three ends", r.Restarts)
	}
}

// The Claude Code update mode is the setting update.claude, changed by
// settings set like any other: applied at once and recorded; a mode the key
// does not take is a usage error.
func TestTheUpdateModeIsTheSettingUpdateClaude(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "update.claude", Value: "off"}))
	if p.NeedsConfirm || p.State != "applied" {
		t.Fatalf("proposed %+v, want applied at once", p)
	}
	if v := keyUpdate.Get(w.o.c.Settings()); v != "off" {
		t.Fatalf("update.claude is %q, want off", v)
	}
	if r := w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "update.claude", Value: "sometimes"}); r.OK ||
		r.Error.Exit != api.ExitUsage {
		t.Fatalf("a mode the key does not take: %+v", r)
	}
}

func TestTheRolledBackMarkClearsWhenNewStartOptionsComeOnlineAndStaysCleared(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	w.confirmCapacity()
	w.Advance(3*time.Minute + time.Second)
	if v := w.o.c.Status().Folders["web"]["settings_rolled_back"]; v.Value != true {
		t.Fatal("no mark after the fall-back")
	}
	p := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]any{"key": "folder.capacity", "value": "9", "folder": "web"}))
	w.confirmInEntry(p)
	w.o.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "online"}))
	w.Settle()
	if v := w.o.c.Status().Folders["web"]["settings_rolled_back"]; v.Value != false {
		t.Fatal("the mark stayed after the new options came online")
	}
	w.Restart()
	if v := w.o.c.Status().Folders["web"]["settings_rolled_back"]; v.Value != false {
		t.Fatal("the mark came back at a warden restart")
	}
}

// setInEntry changes start options of the folder web in turn, each confirmed.
func (w *world) setInEntry(now bool, options ...[2]string) {
	w.T.Helper()
	for _, o := range options {
		w.confirmInEntry(w.proposed(w.propose(w.entry(), changes.KindSetting,
			map[string]any{"key": o[0], "value": o[1], "folder": "web", "now": now})))
		file, name := readFile(w.T.(*testing.T), w.Layout.FolderSettings()), o[0][strings.LastIndex(o[0], ".")+1:]
		if !strings.Contains(file, name) || !strings.Contains(file, o[1]) {
			w.T.Fatalf("%s was not set to %s:\n%s", name, o[1], file)
		}
	}
}

// putBack checks that none of the start options is in web's settings any more.
func (w *world) putBack(options ...string) {
	w.T.Helper()
	file := readFile(w.T.(*testing.T), w.Layout.FolderSettings())
	for _, o := range options {
		if strings.Contains(file, o) {
			w.T.Errorf("%s was not put back:\n%s", o, file)
		}
	}
}

func TestStartOptionsChangedWhileTheFolderIsBusyAllFallBack(t *testing.T) {
	w := newWorldWith(t, "", &others{spec: true})
	w.o.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	w.setInEntry(false, [2]string{"folder.capacity", "8"}, [2]string{"folder.permission_mode", "plan"})
	w.o.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	w.Settle()
	w.Advance(3*time.Minute + time.Second)
	w.putBack("capacity", "permission_mode")
}

func TestAStartOptionChangedTwiceWhileBusyFallsBackToTheOneThatWorked(t *testing.T) {
	w := newWorldWith(t, "", &others{spec: true})
	w.o.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	w.setInEntry(false, [2]string{"folder.capacity", "8"}, [2]string{"folder.capacity", "9"})
	w.o.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	w.Settle()
	w.Advance(3*time.Minute + time.Second)
	w.putBack("capacity")
}

func TestAStartOptionChangedBeforeTheOneBeforeCameOnlineFallsBackWithIt(t *testing.T) {
	w := newWorldWith(t, "", &others{spec: true})
	w.setInEntry(true, [2]string{"folder.capacity", "8"})
	w.Advance(time.Minute)
	w.setInEntry(true, [2]string{"folder.permission_mode", "plan"})
	w.Advance(3*time.Minute + time.Second)
	w.putBack("capacity", "permission_mode")
}

// Start options are not judged while their folder is disabled, whether it was before the
// change or is since. Once it is enabled they are, by a full wait.
func TestStartOptionsAreNotJudgedWhileTheirFolderIsDisabled(t *testing.T) {
	for _, before := range []bool{true, false} {
		w := newWorldWith(t, "", &others{spec: true})
		w.Settle()
		if before {
			w.SetEnabled("web", false)
		}
		w.setInEntry(false, [2]string{"folder.capacity", "8"})
		w.Advance(time.Minute)
		w.SetEnabled("web", false)
		has := func() bool { return strings.Contains(readFile(t, w.Layout.FolderSettings()), "capacity = 8") }
		if w.Advance(10 * time.Minute); !has() {
			t.Errorf("disabled before the change %v: the option went while the folder was disabled", before)
		}
		w.SetEnabled("web", true)
		if w.Advance(3*time.Minute - time.Second); !has() {
			t.Errorf("disabled before the change %v: the option was judged before a full wait", before)
		}
		if w.Advance(4 * time.Minute); has() {
			t.Errorf("disabled before the change %v: the option stays, though the folder did not come online with it", before)
		}
	}
}

// While Claude Code still holds the folder as served, no start option can
// bring it online: neither the failed starts nor the time count.
func TestStartOptionsDoNotFallBackWhileClaudeCodeStillHoldsTheFolder(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	w.Settle()
	w.confirmCapacity()
	w.Settle()
	served := facts.Verdict{State: "starting", Reason: facts.ReasonAlreadyServed}
	w.o.c.Publish(facts.SetOnline(ipc.Folder("web"), served))
	for range 5 {
		w.Settle()
		w.Keeper.Exit("web", 69)
	}
	w.Advance(4 * time.Minute)
	if v := keyCapacity.For(w.o.c.Settings(), "web"); !v.Set || len(w.EventsOf("settings_rolled_back")) != 0 {
		t.Fatalf("fell back: %+v", v)
	}
	// It is judged again once the folder is let go.
	w.o.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "down", Reason: "exit 1"}))
	w.Advance(3*time.Minute + time.Second)
	if v := keyCapacity.For(w.o.c.Settings(), "web"); v.Set {
		t.Fatalf("not fallen back: %+v", v)
	}
}

// Only what a change newly needs counts: a start option that the version in use
// lacks already does not stand against another setting.
func TestASettingIsRefusedOnlyForWhatItNeedsItself(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	set := func(key, value string) api.Response {
		return w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: key, Value: value, Folder: "web"})
	}
	p := w.proposed(set("folder.service.extra_flags", `["--not-there"]`)) // nothing is known of the version yet
	w.confirmByCode(p)
	w.o.c.Publish(facts.SetClaudeInUse("2.1.351"))
	w.Settle()
	if r := set("folder.capacity", "3"); !r.OK {
		t.Errorf("another setting: %+v", r.Error)
	}
	r := set("folder.permission_mode", "wild")
	if r.OK || !strings.Contains(r.Error.Message, "folder.permission_mode of web needs the permission mode wild, which Claude Code 2.1.351 lacks (it has acceptEdits, auto,") {
		t.Errorf("a mode it lacks: %+v", r)
	}
}

// A version that came into use after the options and lacks one of them: the
// service that fails to start with it goes on without it. One that was online on
// that version, a host without a network, a version only being tried and a version
// that lacks nothing say nothing of the option.
func TestAServiceWhoseVersionLacksAnOptionStartsWithoutIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		service, inUse string
		before, after  facts.Verdict
		falls          bool
	}{
		"an option it lacks":     {"2.1.351", "2.1.351", facts.Verdict{}, facts.Verdict{State: "down"}, true},
		"online on it before":    {"2.1.351", "2.1.351", facts.Verdict{State: "online"}, facts.Verdict{State: "down"}, false},
		"no network":             {"2.1.351", "2.1.351", facts.Verdict{}, facts.Verdict{State: "down", Reason: "unreachable"}, false},
		"a version being tried":  {"2.1.351", unreadV, facts.Verdict{}, facts.Verdict{State: "down"}, false},
		"nothing surely lacking": {unreadV, unreadV, facts.Verdict{}, facts.Verdict{State: "down"}, false},
	} {
		w := newWorldWith(t, "", &others{spec: true})
		w.Settle()
		w.confirmByCode(w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting,
			setArgs{Key: "folder.service.extra_flags", Value: `["--not-there"]`, Folder: "web"})))
		w.o.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "online"})) // on the version before
		w.Settle()
		w.o.c.Publish(facts.SetClaudeInUse(c.inUse))
		w.o.c.Publish(facts.SetClaudeVersion(ipc.Folder("web"), c.service))
		w.o.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "starting"}))
		w.o.c.Publish(facts.SetOnline(ipc.Folder("web"), c.before))
		w.o.c.Publish(facts.SetOnline(ipc.Folder("web"), c.after))
		for range 4 {
			w.Settle()
			w.Keeper.Exit("web", 1)
		}
		w.Settle()
		w.Advance(5 * time.Minute)
		ev := w.EventsOf("settings_rolled_back")
		if left := keyFlags.For(w.o.c.Settings(), "web"); (len(left) == 0) != c.falls || (len(ev) == 1) != c.falls {
			t.Errorf("%s: the options are %q, events %+v", name, left, ev)
		}
		if c.falls && len(ev) == 1 && ev[0].What != "Failed to start (the service stopped 3 times, last exit status 1): Claude Code 2.1.351 lacks the start option --not-there, "+
			"which was taken out of the start options." {
			t.Errorf("%q", ev[0].What)
		}
	}
}
