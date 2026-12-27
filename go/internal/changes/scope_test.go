package changes_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"nestbox/internal/changes"
	"nestbox/internal/changes/view"
	"nestbox/internal/core"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

// snapshot lists every file under dir, relative, with its content, so a test can
// say that a change wrote one file and nothing else.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			b, _ := os.ReadFile(p)
			out[rel] = string(b)
		}
		return nil
	})
	return out
}

// changed names the files that differ between two snapshots.
func changed(before, after map[string]string) []string {
	var out []string
	for k, v := range after {
		if old, ok := before[k]; !ok || old != v {
			out = append(out, k)
		}
	}
	for k := range before {
		if _, ok := after[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func localOf(dir string) string { return filepath.Join(dir, ".claude", "settings.local.json") }

func claudeRule(folder, op, rule string) map[string]any {
	return map[string]any{"target": "local", "folder": folder, "key_path": "permissions.deny", "op": op, "value": rule}
}

// The host-wide values are two things: Claude Code's user settings and
// nestbox's host settings. A change to either reaches its own file and no
// folder's file.
func TestTheHostWideValuesAreTheUserSettingsAndNestboxsHostSettings(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, localOf(w.web), `{"model": "haiku"}`)
	folderFile := readFile(t, w.Layout.FolderSettings())

	user := w.proposed(w.Call(coretest.Terminal(), true, changes.OpClaudeSet, changes.ClaudeSetArgs{User: true,
		KeyPath: "model", Value: []byte(`"sonnet"`)}))
	w.confirmByCode(user)
	if !strings.Contains(readFile(t, w.Layout.UserSettings()), `"sonnet"`) {
		t.Fatalf("the user settings: %s", readFile(t, w.Layout.UserSettings()))
	}
	mach := w.proposed(w.Call(coretest.Terminal(), true, changes.OpSet, changes.SetArgs{Key: "usage.interval", Value: "20m"}))
	if !mach.AppliedAtOnce {
		t.Fatalf("not applied: %+v", mach)
	}
	if !strings.Contains(readFile(t, w.Layout.HostSettings()), `"20m"`) {
		t.Fatalf("host settings: %s", readFile(t, w.Layout.HostSettings()))
	}
	// Neither reached a folder: its own file and its entry in the list are as they were.
	if readFile(t, localOf(w.web)) != `{"model": "haiku"}` || readFile(t, w.Layout.FolderSettings()) != folderFile {
		t.Fatal("a host-wide change reached a folder's file")
	}
	// The two are the only host-wide places the query names.
	s := w.show(coretest.Other(), view.ShowArgs{Folder: "web"})
	var levels []string
	for _, f := range s.Files {
		levels = append(levels, f.Level)
	}
	if !strings.Contains(strings.Join(levels, ","), "user") {
		t.Fatalf("the user settings are not among the files: %v", levels)
	}
	found := false
	for _, v := range s.Nestbox {
		found = found || v.Key == "usage.interval" && v.Set
	}
	if !found {
		t.Fatalf("the host setting is not shown as set: %+v", s.Nestbox)
	}
}

// One folder's start options and local file change; another folder's file and
// its entry in the list stay exactly as they were.
func TestChangingOneFoldersStartOptionsAndLocalFileLeavesAnotherFolderAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	docs := t.TempDir()
	writeFile(t, localOf(docs), `{"permissions": {"allow": ["Read"]}}`)
	if _, err := w.o.c.SettingsFiles().Edit(settingsFolders(), appendFolder("docs", docs)); err != nil {
		t.Fatal(err)
	}
	docsBefore := snapshot(t, docs)
	blockOf := func() string {
		_, rest, _ := strings.Cut(readFile(t, w.Layout.FolderSettings()), `short = "docs"`)
		return rest
	}
	docsBlock := blockOf()

	opt := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]any{"key": "folder.capacity", "value": "4", "folder": "web"}))
	w.confirmInEntry(opt)
	rule := w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, claudeRule("web", "add", "Bash(rm:*)")))
	w.confirmInEntry(rule)

	if v := keyCapacity.For(w.o.c.Settings(), "web"); !v.Set || v.V != 4 {
		t.Fatalf("web's capacity %+v", v)
	}
	if !strings.Contains(readFile(t, localOf(w.web)), "Bash(rm:*)") {
		t.Fatalf("web's local file: %s", readFile(t, localOf(w.web)))
	}
	if v := keyCapacity.For(w.o.c.Settings(), "docs"); v.Set {
		t.Fatalf("docs' capacity changed: %+v", v)
	}
	if got := changed(docsBefore, snapshot(t, docs)); len(got) != 0 {
		t.Fatalf("docs' folder changed: %v", got)
	}
	if blockOf() != docsBlock {
		t.Fatalf("docs' entry in the list changed:\n%s\nwas\n%s", blockOf(), docsBlock)
	}
}

// A deny rule reaches running sessions at once with no service restart; a
// model reaches only the next new session. nestbox says so before the
// write and asks for no restart after it. (Claude Code's own reading of the
// file is not shown here.)
func TestADenyRuleAppliesToRunningSessionsWithoutARestartAndAModelToNewOnes(t *testing.T) {
	t.Parallel()
	var restarts []whenidle.Restarting
	w := newWorldWith(t, "", &others{restarts: &restarts})
	rule := w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, claudeRule("web", "add", "Bash(curl:*)")))
	if !strings.Contains(rule.Description, "at once, also in running sessions") {
		t.Fatalf("the rule's confirmation:\n%s", rule.Description)
	}
	w.confirmInEntry(rule)
	model := w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, map[string]any{"target": "local",
		"folder": "web", "key_path": "model", "op": "set", "value": "sonnet"}))
	if !strings.Contains(model.Description, "to new sessions") ||
		strings.Contains(model.Description, "running sessions") {
		t.Fatalf("the model's confirmation:\n%s", model.Description)
	}
	w.confirmInEntry(model)
	got := readFile(t, localOf(w.web))
	if !strings.Contains(got, "Bash(curl:*)") || !strings.Contains(got, `"model"`) {
		t.Fatalf("local file: %s", got)
	}
	w.Clock.Advance(time.Minute)
	w.Settle()
	if len(restarts) != 0 || len(w.W.Waits(ipc.Folder("web"))) != 0 {
		t.Fatalf("a restart was asked for: %+v waits %+v", restarts, w.W.Waits(ipc.Folder("web")))
	}
}

// A deny rule for Claude Code's messaging tools is written for one folder
// when the user asks, shown by the query like any other rule, and removed
// again; the write touches that one file and nothing else.
func TestAMessagingDenyRuleIsWrittenAndRemovedAsAnyOtherRuleAndNothingElseChanges(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	before := snapshot(t, w.web)
	events := len(w.Events(true))
	other := snapshot(t, w.Layout.Data)
	for _, rule := range []string{"SendMessage", "mcp__claude_ai_remote__send_message"} {
		p := w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, claudeRule("web", "add", rule)))
		w.confirmInEntry(p)
	}
	if got := changed(before, snapshot(t, w.web)); len(got) != 1 || got[0] != filepath.Join(".claude", "settings.local.json") {
		t.Fatalf("files changed in the folder: %v", got)
	}
	local := readFile(t, localOf(w.web))
	if !strings.Contains(local, `"SendMessage"`) || !strings.Contains(local, "send_message") {
		t.Fatalf("local file: %s", local)
	}
	// The data location only grew records of the confirmed changes: no
	// setting, list or host file changed, and no event opened.
	for _, f := range changed(other, snapshot(t, w.Layout.Data)) {
		if strings.HasSuffix(f, ".toml") || strings.HasPrefix(f, "run") {
			t.Errorf("nestbox kept state of its own: %s", f)
		}
	}
	if len(w.Events(true)) != events {
		t.Fatalf("events: %+v", w.Events(true))
	}
	s := w.show(coretest.Other(), view.ShowArgs{Folder: "web", Effective: true})
	var denied []string
	for _, d := range s.Effective.Deny {
		denied = append(denied, string(d.Value))
	}
	if !strings.Contains(strings.Join(denied, " "), "SendMessage") {
		t.Fatalf("the query does not list the rule: %v", denied)
	}
	// Removed, the rule is gone and the file holds none.
	d := w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, claudeRule("web", "drop", "SendMessage")))
	w.confirmInEntry(d)
	if strings.Contains(readFile(t, localOf(w.web)), `"SendMessage"`) {
		t.Fatalf("not removed: %s", readFile(t, localOf(w.web)))
	}
}

// With no rule at all, in a folder or in the entry, nestbox holds no state
// for these abilities and says nothing of them: the query lists no rule, no
// event is open.
func TestWithNoRuleNestboxKeepsNoStateAndRaisesNoEventForTheAbilities(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	events := len(w.Events(true))
	for _, folder := range []string{"web", core.EntryFolder} {
		s := w.show(coretest.Other(), view.ShowArgs{Folder: folder, Effective: true})
		if s.Effective == nil {
			t.Fatalf("%s: no settings in effect", folder)
		}
		if len(s.Effective.Deny) != 0 || len(s.Effective.Ask) != 0 {
			t.Errorf("%s: rules nobody wrote: deny %+v ask %+v", folder, s.Effective.Deny, s.Effective.Ask)
		}
		for _, n := range s.Notes {
			if strings.Contains(strings.ToLower(n), "messag") {
				t.Errorf("%s: nestbox comments on messaging: %s", folder, n)
			}
		}
	}
	if len(w.Events(true)) != events {
		t.Fatalf("events: %+v", w.Events(true))
	}
}

// An entry started in dontAsk cannot use changes_confirm, for Claude Code
// denies it; the settings query says so, and a change proposed at the terminal is
// confirmed with the code it shows. (Claude Code's denial of the tool
// is not shown here.)
func TestAnEntryInDontAskIsToldToConfirmAtTheTerminalAndTheCodeConfirms(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[entry]\npermission_mode = \"dontAsk\"\n")
	s := w.show(coretest.Other(), view.ShowArgs{Folder: core.EntryFolder})
	if !strings.Contains(strings.Join(s.Notes, " "), "changes_confirm is denied") {
		t.Fatalf("the query does not say it: %v", s.Notes)
	}
	p := w.proposed(w.Call(coretest.Terminal(), true, changes.OpSet,
		changes.SetArgs{Key: "folder.capacity", Value: "4", Folder: "web"}))
	if p.AppliedAtOnce || !p.Ask {
		t.Fatalf("no code at the terminal: %+v", p)
	}
	if st := w.confirmByCode(p); st.State != "applied" {
		t.Fatalf("state %+v", st)
	}
	if v := keyCapacity.For(w.o.c.Settings(), "web"); !v.Set || v.V != 4 {
		t.Fatalf("in force %+v", v)
	}
}
