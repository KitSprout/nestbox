package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/decl"
)

const testExe = "/Users/test/Library/Application Support/nestbox/versions/nestbox/1.2.3/nestbox"

func writeTo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "plugin")
	if err := Write(dir, testExe, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	return dir
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

type hooksFile struct {
	Hooks map[string][]struct {
		Matcher string `json:"matcher"`
		Hooks   []struct {
			Type    string   `json:"type"`
			Command string   `json:"command"`
			Args    []string `json:"args"`
			Timeout int      `json:"timeout"`
			Async   bool     `json:"async"`
			Rewake  bool     `json:"asyncRewake"`
		} `json:"hooks"`
	} `json:"hooks"`
}

func TestThePluginHasAManifestHookEntriesAToolProcessAndTheHelpSkill(t *testing.T) {
	dir := writeTo(t)
	var m map[string]string
	readJSON(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), &m)
	if m["name"] != "nestbox" || m["version"] != "1.2.3" {
		t.Fatalf("manifest %v", m)
	}
	var mcp struct {
		Servers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	readJSON(t, filepath.Join(dir, ".mcp.json"), &mcp)
	if s := mcp.Servers["nestbox"]; s.Command != testExe || !slices.Equal(s.Args, []string{"mcp"}) || len(mcp.Servers) != 1 {
		t.Fatalf("tool process %+v", mcp.Servers)
	}
	skill, err := os.ReadFile(filepath.Join(dir, "skills", "help", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(skill), "---\nname: help\ndescription: "+helpDescription+"\n---\n") {
		t.Fatalf("skill starts %q", string(skill)[:80])
	}
}

func TestTheHelpSkillCarriesTheEventsAndLimitsTablesAndNamesThemInItsBody(t *testing.T) {
	dir := writeTo(t)
	skill, err := os.ReadFile(filepath.Join(dir, "skills", "help", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"events.md": "hook_broken", "limits.md": "# Limits"} {
		b, err := os.ReadFile(filepath.Join(dir, "skills", "help", name))
		if err != nil || !strings.Contains(string(b), want) {
			t.Fatalf("%s beside the skill: %v, holds %q? %v", name, err, want, strings.Contains(string(b), want))
		}
		if !strings.Contains(string(skill), "]("+name+")") {
			t.Fatalf("the skill's body does not link %s", name)
		}
	}
}

func TestEveryHookEntryRunsTheOneLineShellWithTheExecutableAndTheEvent(t *testing.T) {
	dir := writeTo(t)
	var f hooksFile
	readJSON(t, filepath.Join(dir, "hooks", "hooks.json"), &f)
	want := []string{"SessionStart", "UserPromptSubmit", "Stop", "StopFailure", "Interrupt", "SubagentStart",
		"SubagentStop", "Notification", "PreToolUse", "PostToolUse", "ConfigChange", "SessionEnd"}
	var got, waits []string
	for ev, groups := range f.Hooks {
		got = append(got, ev)
		for _, g := range groups {
			if len(g.Hooks) != 1 {
				t.Fatalf("%s: %d entries in a group", ev, len(g.Hooks))
			}
			h := g.Hooks[0]
			if h.Rewake { // in the shell's place, with its own status, and beside the session for days
				waits = append(waits, ev)
				if h.Type != "command" || h.Command != "/bin/sh" || !slices.Equal(h.Args, []string{"-c", `exec "$0" hook "$1"`, testExe, "Wait"}) ||
					h.Async || g.Matcher != "" || h.Timeout != 24*24*60*60 || h.Timeout >= (1<<31)/1000 {
					t.Errorf("%s: the hook that waits is %+v", ev, h)
				}
				continue
			}
			run := ev
			if strings.HasSuffix(g.Matcher, "changes_confirm") {
				run = "ChangesConfirm"
			}
			args := []string{"-c", `"$0" hook "$1" || exit 1`, testExe, run}
			if h.Type != "command" || h.Command != "/bin/sh" || !slices.Equal(h.Args, args) {
				t.Fatalf("%s: %+v", ev, h)
			}
			limit := 5
			if ev == "SessionStart" {
				limit = 10
			}
			if h.Timeout != limit {
				t.Fatalf("%s: timeout %d", ev, h.Timeout)
			}
			if h.Async != (ev == "PreToolUse" && run == ev) {
				t.Fatalf("%s: async %v", ev, h.Async)
			}
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if slices.Sort(waits); !slices.Equal(waits, []string{"SessionStart", "UserPromptSubmit"}) {
		t.Errorf("a hook waits from %v on", waits)
	}
	for _, ev := range waits { // Claude Code counts the hooks of an event: nestbox's own is the first
		if f.Hooks[ev][0].Hooks[0].Rewake {
			t.Errorf("%s: the hook that waits comes first", ev)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("events %v", got)
	}
	if !slices.Equal(HookEvents()[:2], []string{"SessionStart", "UserPromptSubmit"}) || len(HookEvents()) != len(want) {
		t.Fatalf("HookEvents %v", HookEvents())
	}
	// What is registered is what the plugin declares, so what a module can
	// ask to be told of.
	d := decl.New(Name)
	New().Declare(d)
	var declared []string
	for _, h := range d.HookEvents() {
		declared = append(declared, h.Name)
	}
	if !slices.Equal(declared, HookEvents()) {
		t.Fatalf("declared %v, registered %v", declared, HookEvents())
	}
	if n := len(f.Hooks["Notification"]); n != 2 {
		t.Fatalf("%d notification groups", n)
	}
	// Claude Code waits before one tool alone: the entry of every tool runs beside it.
	if g := f.Hooks["PreToolUse"]; len(g) != 2 || g[0].Matcher != "*" || g[1].Matcher != "mcp__plugin_nestbox_nestbox__changes_confirm" {
		t.Fatalf("pre-tool groups %+v", g)
	}
}

func TestTheHelpSkillBodyNamesWhereChangesAreMadeAndTheDescriptionIsOneLine(t *testing.T) {
	if strings.Contains(helpDescription, "\n") || len(helpDescription) > 200 {
		t.Fatalf("description %q", helpDescription)
	}
	for _, want := range []string{"entry session", "terminal", "changes_propose"} {
		if !strings.Contains(helpBody, want) {
			t.Errorf("the help body does not mention %q", want)
		}
	}
}

func TestWritingAgainChangesNothingAndPutsBackWhatWasChanged(t *testing.T) {
	dir := writeTo(t)
	hooks := filepath.Join(dir, "hooks", "hooks.json")
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(hooks, old, old); err != nil {
		t.Fatal(err)
	}
	if err := Write(dir, testExe, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(hooks); !st.ModTime().Equal(old) {
		t.Fatal("a file that held its content was written again")
	}
	if !InPlace(dir, testExe, "1.2.3") {
		t.Fatal("not in place after Write")
	}
	if err := os.WriteFile(hooks, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, ".mcp.json")); err != nil {
		t.Fatal(err)
	}
	if InPlace(dir, testExe, "1.2.3") {
		t.Fatal("in place with a changed file and a missing one")
	}
	if err := Write(dir, testExe, "1.2.3"); err != nil || !InPlace(dir, testExe, "1.2.3") {
		t.Fatalf("not put back: %v", err)
	}
	if InPlace(dir, testExe, "1.2.4") {
		t.Fatal("a plugin of another version counts as in place")
	}
}

func TestThePluginIsNotWrittenForARelativeExecutableOrNoVersion(t *testing.T) {
	d := t.TempDir()
	if Write(d, "nestbox", "1.0.0") == nil || Write(d, testExe, "") == nil {
		t.Fatal("written")
	}
	if entries, _ := os.ReadDir(d); len(entries) != 0 {
		t.Fatalf("%d entries written", len(entries))
	}
}

func TestTheHelpTextSaysWhereEventsAreShownAndHowMessagesComeIn(t *testing.T) {
	if strings.Contains(helpBody, "worth knowing") {
		t.Error("the help still mentions events worth knowing")
	}
	for _, want := range []string{"deliver", "nestbox status", "-v", "--all"} {
		if !strings.Contains(helpBody, want) {
			t.Errorf("the help does not mention %q", want)
		}
	}
}

func TestNoHookChecksOrRecordsClaudeCodesOwnMessagingTools(t *testing.T) {
	for _, g := range hookGroups {
		if g.Event == "PostToolUse" && g.Matcher != "AskUserQuestion" || g.Event == "PermissionRequest" {
			t.Fatalf("a hook on %s %s", g.Event, g.Matcher)
		}
		if g.Event == "PreToolUse" && g.Matcher != confirmTool && (!g.Async || g.Matcher != "*") {
			t.Fatalf("the tool-use hook is not the plain asynchronous trace: %+v", g)
		}
		if strings.Contains(g.Matcher, "Message") {
			t.Fatalf("a hook matches a messaging tool: %+v", g)
		}
	}
}
