package changes_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/changes"
	"nestbox/internal/changes/stored"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

func was(s string) *string { return &s }

// save proposes several settings as one change, from a terminal.
func (w *world) save(a edits) (api.Response, changes.SaveReply) {
	w.T.Helper()
	r := w.Call(coretest.Terminal(), true, changes.KindMany, a.content())
	var out changes.SaveReply
	if r.OK {
		w.Decode(r, &out)
	}
	return r, out
}

// five is a change of five settings: one of the host, two start options of
// web and two of Claude Code's own for it.
func five() edits {
	return edits{
		Keys: []keyEdit{{Key: "usage.interval", Value: "20m", Old: was("")},
			{Key: "folder.capacity", Folder: "web", Value: "8", Old: was("")},
			{Key: "folder.permission_mode", Folder: "web", Value: "plan", Old: was("")}},
		Claude: []claudeEdit{{Folder: "web", Path: "model", Value: json.RawMessage(`"opus"`)},
			{Folder: "web", Path: "sandbox.enabled", Value: json.RawMessage(`true`)}},
	}
}

// carriedOut confirms a change and gives its state once its files are written.
func (w *world) carriedOut(p change.Proposed) change.StateReply {
	w.T.Helper()
	if p.NeedsConfirm {
		w.confirmByCode(p)
	}
	w.Settle()
	var st change.StateReply
	w.Decode(w.Call(coretest.Terminal(), true, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
	return st
}

func (w *world) local() string { return filepath.Join(w.web, ".claude", "settings.local.json") }

func TestSeveralSettingsAreOneChangeOneConfirmationAndOneRestart(t *testing.T) {
	t.Parallel()
	var restarts []whenidle.Restarting
	w := newWorldWith(t, "", &others{spec: true, restarts: &restarts})
	r, p := w.save(five())
	if !r.OK || p.State != "pending" || !p.NeedsConfirm || !p.Ask {
		t.Fatalf("%+v %+v", r.Error, p)
	}
	want := []stored.Row{
		{Key: "usage.interval", Old: "10m", New: "20m", When: "now"},
		{Folder: "web", Key: "folder.capacity", Old: "-", New: "8", When: "restarts web when idle"},
		{Folder: "web", Key: "folder.permission_mode", Old: "-", New: "plan", When: "restarts web when idle"},
		{Folder: "web", Key: "model", Old: "-", New: "opus", When: "in new sessions"},
		{Folder: "web", Key: "sandbox.enabled", Old: "-", New: "true", When: "now"},
	}
	if !reflect.DeepEqual(p.Rows, want) {
		t.Errorf("rows\n%+v\nwant\n%+v", p.Rows, want)
	}
	if len(p.Notes) != 2 || !strings.Contains(p.Notes[0], "sessions created afterwards") || !strings.Contains(p.Notes[1], "settings.local.json (new), which sessions you start by hand read too") {
		t.Errorf("notes %q", p.Notes)
	}
	for _, s := range []string{"Change 5 settings: usage.interval, folder.capacity of web and 3 more.\n\n", "\nusage.interval: from 10m to 20m, now\n", "\nfolder.capacity of web: from unset to 8, restarts web when idle\n", "\nmodel of web: from unset to opus, in new sessions\n"} {
		if !strings.Contains(p.Statement, s) {
			t.Errorf("the statement lacks %q:\n%s", s, p.Statement)
		}
	}
	if _, err := os.Stat(w.local()); err == nil || keyInterval.Get(w.o.c.Settings()) != 10*time.Minute {
		t.Fatal("written before the confirmation")
	}
	st := w.carriedOut(p.Proposed)
	if st.State != "applied" || st.Outcome != "5 settings were changed. web restarts when it is idle." {
		t.Fatalf("%+v", st)
	}
	set := w.o.c.Settings()
	if keyInterval.Get(set) != 20*time.Minute || keyCapacity.For(set, "web").V != 8 || keyMode.For(set, "web").V != "plan" {
		t.Errorf("not in force: %v", readFile(t, w.Layout.FolderSettings()))
	}
	var doc struct {
		Model   string
		Sandbox struct{ Enabled bool }
	}
	if err := json.Unmarshal([]byte(readFile(t, w.local())), &doc); err != nil || doc.Model != "opus" || !doc.Sandbox.Enabled {
		t.Errorf("Claude Code's file: %s", readFile(t, w.local()))
	}
	if len(restarts) != 1 {
		t.Errorf("restarts: %+v", restarts)
	}
	rec := w.record(p.ID)
	if rec.Kind != changes.KindMany || rec.State != "applied" || !strings.Contains(rec.What, "5 settings") {
		t.Errorf("record %+v", rec)
	}
}

// A default for folders restarts the services it reaches: one with a value of
// its own keeps it, and is not said to restart.
func TestAChangedDefaultRestartsOnlyTheServicesWithoutAValueOfTheirOwn(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	was := was("")
	for _, c := range []struct {
		own                  string // the folder that is given a value of its own first
		value, when, outcome string
	}{
		{"", "worktree", "restarts entry and web when idle", " entry and web restart when they are idle."},
		{"web", "same-dir", "restarts entry when idle", " entry restarts when it is idle."},
		{core.EntryFolder, "worktree", "now", ""},
	} {
		if c.own != "" {
			none := ""
			r, p := w.save(edits{Keys: []keyEdit{{Key: "folder.spawn", Folder: c.own, Value: "session", Old: &none}}})
			if !r.OK {
				t.Fatalf("%+v", r.Error)
			}
			w.carriedOut(p.Proposed)
		}
		r, p := w.save(edits{Keys: []keyEdit{{Key: "defaults.spawn", Value: c.value, Old: was}}})
		if !r.OK {
			t.Fatalf("%+v", r.Error)
		}
		if len(p.Rows) != 1 || p.Rows[0].When != c.when {
			t.Errorf("own value for %q: rows %+v, want %q", c.own, p.Rows, c.when)
		}
		if st := w.carriedOut(p.Proposed); st.Outcome != "defaults.spawn is "+c.value+"."+c.outcome {
			t.Errorf("own value for %q: outcome %q", c.own, st.Outcome)
		}
		now := `"` + c.value + `"`
		was = &now
	}
}

func TestAChangedDefaultDoesNotSayThatADisabledFolderRestarts(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	// Messages come into docs since the change, and into the entry, which restarts for it.
	w.o.c.Contribute(core.UnshownPart(core.Unshown{Says: func(folders []string) string { return strings.Join(folders, " ") }, Now: func() []string {
		if keyAllSpawn.Get(w.o.c.Settings()).V == "worktree" {
			return []string{"docs", core.EntryFolder}
		}
		return nil
	}}))
	w.SetEnabled("web", false)
	r, p := w.save(edits{Keys: []keyEdit{{Key: "defaults.spawn", Value: "worktree", Old: was("")}}})
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	if len(p.Rows) != 1 || p.Rows[0].When != "restarts entry when idle" {
		t.Errorf("rows %+v", p.Rows)
	}
	if st := w.carriedOut(p.Proposed); st.Outcome != "defaults.spawn is worktree. entry restarts when it is idle. docs" {
		t.Errorf("outcome %q", st.Outcome)
	}
}

func TestSeveralSettingsAreRevertedTogether(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[usage]\ninterval = \"30m\"\n")
	writeFile(t, w.local(), `{"model": "sonnet"}`)
	a := five()
	a.Keys[0].Old, a.Claude[0].Old = was(`"30m"`), json.RawMessage(`"sonnet"`)
	r, p := w.save(a)
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	w.carriedOut(p.Proposed)
	back := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: p.ID}))
	if !strings.Contains(back.Statement, " and 3 more, undoing "+p.ID+".") || !strings.Contains(back.Statement, "usage.interval: from 20m to 30m") {
		t.Errorf("statement:\n%s", back.Statement)
	}
	if st := w.carriedOut(back); st.State != "applied" {
		t.Fatalf("%+v", st)
	}
	set := w.o.c.Settings()
	if keyInterval.Get(set) != 30*time.Minute || keyCapacity.For(set, "web").Set || keyMode.For(set, "web").Set {
		t.Errorf("not put back: %s\n%s", readFile(t, w.Layout.HostSettings()), readFile(t, w.Layout.FolderSettings()))
	}
	var doc map[string]any
	_ = json.Unmarshal([]byte(readFile(t, w.local())), &doc)
	if sandbox, _ := doc["sandbox"].(map[string]any); doc["model"] != "sonnet" || sandbox["enabled"] != nil {
		t.Errorf("Claude Code's file: %s", readFile(t, w.local()))
	}
}

// A value changed by hand since is said before it is put back.
func TestARevertSaysWhatWasChangedSince(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	_, p := w.save(five())
	w.carriedOut(p.Proposed)
	w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "usage.interval", Value: "15m"}))
	writeFile(t, w.local(), `{"model": "haiku", "sandbox": {"enabled": true}}`)
	back := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: p.ID}))
	for _, s := range []string{"usage.interval: from 15m (changed since; it was set to 20m) to 10m", "model of web: from haiku (changed since; it was set to opus) to unset",
		"sandbox.enabled of web: from true to unset"} {
		if !strings.Contains(back.Statement, s) {
			t.Errorf("no %q in\n%s", s, back.Statement)
		}
	}
	if st := w.carriedOut(back); st.State != "applied" || strings.Contains(readFile(t, w.local()), "haiku") {
		t.Errorf("%+v %s", st, readFile(t, w.local()))
	}
}

func TestSeveralSettingsRefuseWhenOneWasChangedMeanwhile(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "usage.interval", Value: "15m"}))
	r, _ := w.save(five())
	if r.OK || r.Error.Code != "changed_since" || !strings.Contains(r.Error.Message, "usage.interval was changed meanwhile and is 15m now") {
		t.Fatalf("%+v", r.Error)
	}
	a := five()
	a.Keys = a.Keys[1:]
	writeFile(t, w.local(), `{"model": "haiku"}`)
	if r, _ = w.save(a); r.OK || !strings.Contains(r.Error.Message, "model of web was changed meanwhile and is haiku now") {
		t.Fatalf("%+v", r.Error)
	}
	// Changed between the proposal and its confirmation.
	a.Claude[0].Old = json.RawMessage(`"haiku"`)
	r, p := w.save(a)
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	writeFile(t, w.local(), `{"model": "fable"}`)
	if st := w.carriedOut(p.Proposed); st.State != "failed" || !strings.Contains(st.Reason, "changed meanwhile") {
		t.Fatalf("%+v", st)
	}
	if keyCapacity.For(w.o.c.Settings(), "web").Set || strings.Contains(readFile(t, w.local()), "opus") {
		t.Error("a part of the refused change was written")
	}
}

func TestOneValueThatDoesNotFitRefusesTheWholeChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.o.c.Publish(facts.SetClaudeInUse("2.1.351")) // its help is read, which names the modes
	w.Settle()
	for name, c := range map[string]struct {
		edit keyEdit
		says string
	}{
		"a wrong value":     {keyEdit{Key: "usage.interval", Value: "often"}, "usage.interval"},
		"an unknown key":    {keyEdit{Key: "usage.often", Value: "1"}, "nestbox has no setting usage.often"},
		"an unknown folder": {keyEdit{Key: "folder.capacity", Folder: "gone", Value: "1"}, "no listed folder gone"},
		"a mode that is no mode": {keyEdit{Key: "folder.permission_mode", Folder: "web", Value: "maybe"},
			"maybe"},
	} {
		a := edits{Keys: []keyEdit{{Key: "update.claude", Value: "off"}, c.edit}}
		if r, _ := w.save(a); r.OK || !strings.Contains(r.Error.Message, c.says) {
			t.Errorf("%s: %+v", name, r.Error)
		}
	}
	twice := keyEdit{Key: "update.claude", Value: "off"}
	if r, _ := w.save(edits{Keys: []keyEdit{twice, twice}}); r.OK || !strings.Contains(r.Error.Message, "twice") {
		t.Errorf("twice: %+v", r.Error)
	}
	if r, _ := w.save(edits{Keys: []keyEdit{{Key: "update.claude", Value: ""}}}); r.OK || !strings.Contains(r.Error.Message, "Nothing") {
		t.Errorf("nothing changed: %+v", r.Error)
	}
	if got := keyUpdate.Get(w.o.c.Settings()); got != "auto" {
		t.Errorf("update.claude is %s", got)
	}
}

// The options are judged as they are once all are changed: an option leaves a
// folder and joins the blacklist in one change.
func TestSeveralSettingsAreJudgedByHowTheyEnd(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.setInEntry(false, [2]string{"folder.service.extra_flags", `["--verbose"]`})
	black := keyEdit{Key: "blacklist.flags", Value: `["--verbose"]`}
	if r, _ := w.save(edits{Keys: []keyEdit{black}}); r.OK || r.Error.Code != "blacklisted" {
		t.Fatalf("%+v", r.Error)
	}
	r, p := w.save(edits{Keys: []keyEdit{black, {Key: "folder.service.extra_flags", Folder: "web"}}})
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	if st := w.carriedOut(p.Proposed); st.State != "applied" {
		t.Fatalf("%+v", st)
	}
}

func TestAValueCanBePinnedToTheDefaultAndTakenOutAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	r, p := w.save(edits{Keys: []keyEdit{{Key: "update.claude", Value: "auto"}}})
	if !r.OK || p.Rows[0].Old != "auto (default)" || p.Rows[0].New != "auto" {
		t.Fatalf("%+v %+v", r.Error, p.Rows)
	}
	w.carriedOut(p.Proposed)
	if !strings.Contains(readFile(t, w.Layout.HostSettings()), `claude = "auto"`) {
		t.Fatalf("not written: %s", readFile(t, w.Layout.HostSettings()))
	}
	if _, p = w.save(edits{Keys: []keyEdit{{Key: "update.claude", Old: was(`"auto"`)}}}); p.Rows[0].Old != "auto" || p.Rows[0].New != "auto (default)" {
		t.Fatalf("%+v", p.Rows)
	}
	if st := w.carriedOut(p.Proposed); st.Outcome != "update.claude is auto." || strings.Contains(readFile(t, w.Layout.HostSettings()), "claude =") {
		t.Errorf("%+v\n%s", st, readFile(t, w.Layout.HostSettings()))
	}
}

func TestStartOptionsChangedTogetherFallBackTogether(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	_, p := w.save(five())
	w.carriedOut(p.Proposed)
	w.Settle()
	w.Advance(3*time.Minute + time.Second)
	w.putBack("capacity", "permission_mode")
	if keyInterval.Get(w.o.c.Settings()) != 20*time.Minute {
		t.Error("a setting that is no start option was put back too")
	}
}

func TestAFileThatCannotBeWrittenIsTriedAgainAndTheRestFollows(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.o.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	a := five()
	a.Claude = append([]claudeEdit{{Folder: "entry", Path: "model", Value: json.RawMessage(`"sonnet"`)}}, a.Claude...)
	r, p := w.save(a)
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	// web's .claude folder can be read and not written.
	folder := filepath.Dir(w.local())
	if err := os.MkdirAll(folder, 0o500); err != nil {
		t.Fatal(err)
	}
	if f, err := os.CreateTemp(folder, "x"); err == nil {
		f.Close()
		t.Skip("this user writes into a folder that is read-only")
	}
	st := w.carriedOut(p.Proposed)
	if st.State != "applying" || st.Failures != 1 ||
		!strings.Contains(st.Outcome, "nestbox tries again") {
		t.Fatalf("%+v", st)
	}
	if !strings.Contains(readFile(t, w.Layout.EntryProjectSettings()), "sonnet") || keyCapacity.For(w.o.c.Settings(), "web").Set {
		t.Fatal("the first file is not written, or nestbox's own came before Claude Code's")
	}
	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	w.Advance(time.Hour)
	w.Settle()
	w.Decode(w.Call(coretest.Terminal(), true, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
	if st.State != "applied" || !strings.Contains(readFile(t, w.local()), "opus") || keyCapacity.For(w.o.c.Settings(), "web").V != 8 {
		t.Fatalf("%+v", st)
	}
}

// Another service's start options that have a problem already do not stand in
// the way of a folder's.
func TestAFoldersStartOptionIsChangedWhateverTheEntrysAre(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[entry]\npermission_mode = \"gone\"\n")
	w.o.c.Publish(facts.SetClaudeVersion(ipc.Folder("entry"), "2.1.351")) // its help is read, which does not name the mode
	w.Settle()
	if r, _ := w.save(edits{Keys: []keyEdit{{Key: "folder.capacity", Folder: "web", Value: "3"}}}); !r.OK {
		t.Errorf("%+v", r.Error)
	}
}

// nestbox's own second file cannot be written: the change is not taken for one
// of values changed by others when it is tried again.
func TestAnOwnFileThatCannotBeWrittenIsTriedAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.o.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true)) // no restart, which would not come online here
	// Messages come into docs and web since the first file.
	w.o.c.Contribute(core.UnshownPart(core.Unshown{Says: func(folders []string) string { return strings.Join(folders, " ") }, Now: func() []string {
		if keyUpdate.Get(w.o.c.Settings()) == "off" {
			return []string{"docs", "web"}
		}
		return nil
	}}))
	r, p := w.save(edits{Keys: []keyEdit{{Key: "update.claude", Value: "off", Old: was("")},
		{Key: "folder.capacity", Folder: "web", Value: "8", Old: was("")}}})
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	file := w.Layout.FolderSettings()
	if err := errors.Join(os.Remove(file), os.Mkdir(file, 0o700)); err != nil {
		t.Fatal(err)
	}
	if st := w.carriedOut(p.Proposed); st.State != "applying" || st.Failures != 1 || keyUpdate.Get(w.o.c.Settings()) != "off" {
		t.Fatalf("%+v", st)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	writeFile(t, file, w.folder)
	w.Advance(time.Hour)
	w.Settle()
	var st change.StateReply
	w.Decode(w.Call(coretest.Terminal(), true, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
	if st.State != "applied" || keyCapacity.For(w.o.c.Settings(), "web").V != 8 {
		t.Fatalf("%+v", st)
	}
	if st.Unshown != "docs web" || !strings.HasSuffix(st.Outcome, " docs web") {
		t.Errorf("what the first try brought about: %q, %q", st.Unshown, st.Outcome)
	}
}

// Two folders of one repository write one file, which holds one value.
func TestFoldersThatShareAFileAreGivenOneValue(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	sub := filepath.Join(w.web, "api")
	if err := errors.Join(os.MkdirAll(filepath.Join(w.web, ".git"), 0o755), os.MkdirAll(sub, 0o755)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.o.c.SettingsFiles().Edit(settingsFolders(), appendFolder("api", sub)); err != nil {
		t.Fatal(err)
	}
	both := func(a, b string) edits {
		return edits{Claude: []claudeEdit{{Folder: "web", Path: "model", Value: json.RawMessage(a)}, {Folder: "api", Path: "model", Value: json.RawMessage(b)}}}
	}
	if r, _ := w.save(both(`"opus"`, `"sonnet"`)); r.OK || !strings.Contains(r.Error.Message, "web and api share") {
		t.Fatalf("%+v", r)
	}
	r, p := w.save(both(`"opus"`, `"opus"`))
	if !r.OK || len(p.Rows) != 2 || len(p.Notes) != 1 {
		t.Fatalf("%+v %+v %q", r.Error, p.Rows, p.Notes)
	}
	if st := w.carriedOut(p.Proposed); st.State != "applied" || !strings.Contains(readFile(t, w.local()), "opus") {
		t.Fatalf("%+v", st)
	}
	back := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: p.ID}))
	if st := w.carriedOut(back); st.State != "applied" || strings.Contains(readFile(t, w.local()), "opus") {
		t.Fatalf("%+v", st)
	}
}

// A key and its entry in blacklist.settings are changed together, either way,
// and that is reverted; one that stays covered is refused.
func TestAClaudeCodeSettingAndItsBlacklistEntryChangeTogether(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	model := claudeEdit{Folder: "web", Path: "model", Value: json.RawMessage(`"haiku"`)}
	r, p := w.save(edits{Keys: []keyEdit{{Key: "blacklist.settings", Value: `["model"]`}}, Claude: []claudeEdit{model}})
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	w.carriedOut(p.Proposed)
	model.Value, model.Old = json.RawMessage(`"opus"`), json.RawMessage(`"haiku"`)
	if r, _ = w.save(edits{Claude: []claudeEdit{model}}); r.OK || r.Error.Code != "blacklisted" {
		t.Fatalf("%+v", r)
	}
	back := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: p.ID}))
	if st := w.carriedOut(back); st.State != "applied" || strings.Contains(readFile(t, w.local()), "haiku") {
		t.Fatalf("%+v", st)
	}
}

// The menu says below its rows which waiting change the new one takes the place of,
// as the change's text does.
func TestTheMenusListSaysWhatTheChangeReplaces(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	_, first := w.save(five())
	_, second := w.save(five())
	if want := "Replaces: " + first.ID; len(second.Notes) != 3 || second.Notes[2] != want || !strings.HasSuffix(second.Statement, "\n"+want) {
		t.Errorf("notes %q, the text\n%s", second.Notes, second.Statement)
	}
}
