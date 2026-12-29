package changes_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/changes/view"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
)

func claudeSet(a changes.ClaudeContent) changes.ClaudeContent { return a }

func TestAClaudeCodeSettingIsWrittenWithItsRecordAndReverted(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.UserSettings(), "{\n  \"theme\": \"dark\"\n}\n")
	p := w.proposed(w.Call(coretest.Terminal(), true, changes.KindClaudeSetting, claudeSet(changes.ClaudeContent{Target: "user",
		Path: "permissions.defaultMode", Value: json.RawMessage(`"acceptEdits"`)})))
	for _, want := range []string{w.Layout.UserSettings(), "acceptEdits", "new sessions"} {
		if !strings.Contains(p.Statement, want) {
			t.Fatalf("the description lacks %q:\n%s", want, p.Statement)
		}
	}
	if strings.Contains(readFile(t, w.Layout.UserSettings()), "acceptEdits") {
		t.Fatal("written before confirmation")
	}
	w.confirmByCode(p)
	if rec := w.record(p.ID); rec.State != "applied" {
		t.Fatalf("state %+v", rec)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(readFile(t, w.Layout.UserSettings())), &doc); err != nil {
		t.Fatalf("the file is not valid JSON: %v", err)
	}
	if doc["theme"] != "dark" || doc["permissions"].(map[string]any)["defaultMode"] != "acceptEdits" {
		t.Fatalf("file %v", doc)
	}
	r := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: p.ID}))
	if strings.Contains(r.Statement, "changed since") {
		t.Fatalf("an unchanged value is reported as changed:\n%s", r.Statement)
	}
	w.confirmByCode(r)
	if strings.Contains(readFile(t, w.Layout.UserSettings()), "defaultMode") {
		t.Fatalf("not reverted:\n%s", readFile(t, w.Layout.UserSettings()))
	}
}

// A plugin's id may have a dot in its name; the key that is there is changed,
// with quotes round the name and without, and shown as it is written.
func TestAClaudeCodeKeyWithADotInItsNameIsChangedWhereItIs(t *testing.T) {
	t.Parallel()
	for _, key := range []string{`enabledPlugins."x@my.market"`, "enabledPlugins.x@my.market"} {
		w := newWorld(t, "")
		writeFile(t, w.Layout.UserSettings(), `{"enabledPlugins": {"x@my.market": true}}`)
		p := w.proposed(w.Call(coretest.Terminal(), true, changes.KindClaudeSetting, changes.ClaudeContent{Target: "user",
			Path: key, Value: json.RawMessage(`false`)}))
		w.confirmByCode(p)
		var doc map[string]map[string]any
		if err := json.Unmarshal([]byte(readFile(t, w.Layout.UserSettings())), &doc); err != nil ||
			!reflect.DeepEqual(doc, map[string]map[string]any{"enabledPlugins": {"x@my.market": false}}) {
			t.Errorf("%s: the file holds %v, %v", key, doc, err)
		}
		s := w.show(coretest.Other(), view.ShowArgs{Folder: "web", Effective: true})
		if !slices.ContainsFunc(s.Effective.Settings, func(x view.ShownSetting) bool { return x.Path == `enabledPlugins."x@my.market"` }) {
			t.Errorf("shown: %+v", s.Effective.Settings)
		}
	}
}

// A confirmed write whose key already holds the value when it is applied
// (set by hand meanwhile, or written by an earlier attempt of the same
// change) is applied, not refused.
func TestAClaudeCodeSettingAlreadyInTheFileWhenAppliedIsApplied(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.Call(coretest.Terminal(), true, changes.KindClaudeSetting, changes.ClaudeContent{Target: "user",
		Path: "model", Value: json.RawMessage(`"sonnet"`)}))
	writeFile(t, w.Layout.UserSettings(), `{"model": "sonnet", "theme": "dark"}`)
	w.confirmByCode(p)
	if rec := w.record(p.ID); rec.State != "applied" {
		t.Fatalf("state %+v", rec)
	}
	if got := readFile(t, w.Layout.UserSettings()); got != `{"model": "sonnet", "theme": "dark"}` {
		t.Fatalf("file %s", got)
	}
}

func TestARevertOfAValueChangedByHandShowsBothAndWritesOnlyOnceConfirmed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.Call(coretest.Terminal(), true, changes.KindClaudeSetting, changes.ClaudeContent{Target: "user",
		Path: "model", Value: json.RawMessage(`"sonnet"`)}))
	w.confirmByCode(p)
	writeFile(t, w.Layout.UserSettings(), `{"model": "haiku"}`)
	r := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: p.ID}))
	if !strings.Contains(r.Statement, "now haiku;") || !strings.Contains(r.Statement, "before that write, not set") || !strings.Contains(strings.Split(r.Statement, "\n")[0], "changed since") {
		t.Fatalf("both values are not shown:\n%s", r.Statement)
	}
	if readFile(t, w.Layout.UserSettings()) != `{"model": "haiku"}` {
		t.Fatal("written before the choice")
	}
	w.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: r.ID})
	if readFile(t, w.Layout.UserSettings()) != `{"model": "haiku"}` {
		t.Fatal("a rejected revert wrote")
	}
}

func TestAFolderSettingGoesToTheLocalFileSharedByTheRepositorysFolders(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, filepath.Join(w.web, ".claude", "settings.json"), `{}`)
	p := w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, map[string]any{"target": "local", "folder": "web",
		"key_path": "permissions.allow", "add": "Bash(make:*)"}))
	local := filepath.Join(w.web, ".claude", "settings.local.json")
	if !strings.Contains(p.Statement, local) {
		t.Fatalf("not the local file:\n%s", p.Statement)
	}
	w.confirmInEntry(p)
	if !strings.Contains(readFile(t, local), "Bash(make:*)") || readFile(t, filepath.Join(w.web, ".claude", "settings.json")) != "{}" {
		t.Fatalf("local %q", readFile(t, local))
	}
	s := w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, map[string]any{"target": "shared", "folder": "web",
		"key_path": "env.A", "value": "1"}))
	if !strings.Contains(s.Statement, filepath.Join(w.web, ".claude", "settings.json")) {
		t.Fatalf("not the shared file:\n%s", s.Statement)
	}
	if !strings.Contains(s.Statement, "shared, may be in its repository") {
		t.Errorf("the shared file is not said to be maybe in the repository:\n%s", s.Statement)
	}
	e := w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, map[string]any{"target": "entry",
		"key_path": "env.A", "value": "1"}))
	if strings.Contains(e.Statement, "repository") || strings.Contains(e.Statement, "shared") {
		t.Errorf("the entry's file, in the folder nestbox made, is said to be maybe in a repository:\n%s", e.Statement)
	}
	r := w.propose(w.entry(), changes.KindClaudeSetting, map[string]any{"target": "managed", "key_path": "model",
		"value": "x"})
	if r.OK || !strings.Contains(r.Error.Message, "Managed") {
		t.Fatalf("a managed write: %+v", r)
	}
}

func TestTwoFoldersOfOneRepositoryAreNamedAsSharingTheLocalFile(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	w := newWorld(t, "")
	root := w.web
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "api")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := w.o.c.SettingsFiles().Edit(settingsFolders(), appendFolder("api", sub)); err != nil {
		t.Fatal(err)
	}
	p := w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, map[string]any{"target": "local", "folder": "api",
		"key_path": "permissions.allow", "add": "Read"}))
	if !strings.Contains(p.Statement, filepath.Join(root, ".claude", "settings.local.json")) ||
		!strings.Contains(p.Statement, "in the folders api and web: Read.") || !strings.Contains(p.Statement, "\nAlso the file of: web\n") {
		t.Fatalf("description:\n%s", p.Statement)
	}
}

func TestTheEntrysClaudeCodeSettingsLiveInItsFolder(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.Call(coretest.Terminal(), true, changes.KindClaudeSetting, changes.ClaudeContent{Target: "entry",
		Path: "availableModels", Value: json.RawMessage(`["sonnet"]`)}))
	w.confirmByCode(p)
	if !strings.Contains(readFile(t, w.Layout.EntryProjectSettings()), "sonnet") {
		t.Fatal("not in the entry's file")
	}
	if _, err := os.Stat(filepath.Join(w.web, ".claude")); err == nil {
		t.Fatal("a folder was touched")
	}
}

func TestAClaudeCodeSettingsFileThatIsNotJSONIsRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.UserSettings(), "{ not json")
	r := w.Call(coretest.Terminal(), true, changes.KindClaudeSetting, changes.ClaudeContent{Target: "user", Path: "model",
		Value: json.RawMessage(`"x"`)})
	if r.OK || r.Error.Exit != 1 || r.Error.Code != "settings_file_invalid" {
		t.Fatalf("answer %+v", r)
	}
	if readFile(t, w.Layout.UserSettings()) != "{ not json" {
		t.Fatal("the file changed")
	}
}
