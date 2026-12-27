package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
	"nestbox/internal/switchlog"
)

// rulesWorld is a host after a conversion: the entry and the listed folder web,
// with nothing of Claude Code's yet.
func rulesWorld(t *testing.T) (lay layout.Layout, web string, run func() []switchlog.Line) {
	t.Helper()
	home := t.TempDir()
	lay = layout.Layout{Home: home, Data: filepath.Join(home, "nestbox"), ConfigDir: filepath.Join(home, ".claude"), Entry: filepath.Join(home, "entry")}
	web = filepath.Join(home, "web")
	putFile(t, filepath.Join(web, ".git", "HEAD"), "ref: refs/heads/main\n")
	reg, err := programRegistry()
	if err != nil {
		t.Fatal(err)
	}
	set, rep := reg.Parse(map[settings.File][]byte{settings.FoldersFile: []byte("schema = 2\n[[folder]]\nshort = \"web\"\npath = \"" + web + "\"\n")})
	if set == nil {
		t.Fatalf("%v", rep.Problems)
	}
	if err := os.MkdirAll(lay.Entry, 0o700); err != nil {
		t.Fatal(err)
	}
	convertedFrom(t, lay, "sw-1", "0.4.1", switchlog.OutcomeDone)
	return lay, web, func() []switchlog.Line {
		t.Helper()
		toolRules(t.Context(), lay, set, clock.Real(), nil, "0.5.0")
		_, lines, err := switchlog.LastConversion(lay)
		if err != nil {
			t.Fatal(err)
		}
		return lines
	}
}

// convertedFrom is a host whose last switch, from a version on, converted its data.
func convertedFrom(t *testing.T, lay layout.Layout, id, from, outcome string) {
	t.Helper()
	j := &switchlog.Journal{ID: id, Kind: switchlog.KindConversion, From: from, To: "0.5.0", Caller: switchlog.CallerUpdate}
	j.Begin(switchlog.StageDone, clock.Real().Now())
	j.End(outcome, "", "", clock.Real().Now())
	coretest.PlantJournal(t, lay, j)
	if err := switchlog.WriteRecord(lay, clock.Real(), id, "0.5.0", []switchlog.Line{{What: "holds", Entries: 1}}); err != nil {
		t.Fatal(err)
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestARuleOnAToolThatHasAnotherNameNowKeepsItsMeaning(t *testing.T) {
	lay, web, run := rulesWorld(t)
	rule := func(tool string) string { return `"mcp__plugin_nestbox_nestbox__` + tool + `"` }
	shared, local := filepath.Join(web, ".claude", "settings.json"), filepath.Join(web, ".claude", "settings.local.json")
	entry := filepath.Join(lay.Entry, ".claude", "settings.json")
	putFile(t, lay.UserSettings(), `{"model":"opus","permissions":{"allow":["Read",`+rule("status")+`],"deny":[`+rule("search_sessions")+`]}}`)
	putFile(t, shared, `{"permissions":{"ask":[`+rule("restart_folder")+`,`+rule("*")+`,`+rule("whoami")+`]}}`)
	putFile(t, local, `{"permissions":{"deny":[`+rule("usage")+`,`+rule("usage_show")+`]}}`)
	putFile(t, entry, `{"permissions":{"allow":"all"}}`)
	lines := run()

	for path, want := range map[string]string{
		lay.UserSettings(): `{"model":"opus","permissions":{"allow":["Read",` + rule("status") + `,` + rule("status_show") + `],"deny":[` +
			rule("search_sessions") + `,` + rule("sessions_list") + `]}}`,
		shared: `{"permissions":{"ask":[` + rule("restart_folder") + `,` + rule("*") + `,` + rule("whoami") + `,` + rule("folder_restart") + `]}}`,
		local:  `{"permissions":{"deny":[` + rule("usage") + `,` + rule("usage_show") + `]}}`,
		entry:  `{"permissions":{"allow":"all"}}`,
	} {
		if got := strings.NewReplacer(" ", "", "\n", "").Replace(readText(t, path)); got != want {
			t.Errorf("%s:\n got %s\nwant %s", path, got, want)
		}
	}
	told := switchlog.Told(lines)
	if len(told) != 3 || !strings.Contains(told[0].Text, "It holds for the list of sessions too now") || !strings.Contains(told[1].Text, "the allow rule") ||
		strings.Contains(told[1].Text, "repository") || !strings.Contains(told[2].Text, "A repository that holds the file shows it as changed.") {
		t.Errorf("told %+v", told)
	}
	if last := lines[len(lines)-1]; last.What != toolRulesDone || last.Entries != 3 || last.Tell {
		t.Errorf("the record does not say that it is through: %+v", last)
	}
}

func TestTheRulesAreGoneThroughOnceForAConversion(t *testing.T) {
	lay, _, run := rulesWorld(t)
	n := len(run())
	const former = `{"permissions":{"deny":["mcp__plugin_nestbox_nestbox__status"]}}`
	putFile(t, lay.UserSettings(), former)
	if got := len(run()); got != n || readText(t, lay.UserSettings()) != former {
		t.Errorf("again: %d lines, %d before; %s", got, n, readText(t, lay.UserSettings()))
	}
	// The user took the rule out that a later conversion must not bring back.
	for id, c := range map[string][2]string{"sw-2": {"0.5.0", switchlog.OutcomeDone}, "sw-3": {"0.4.1", switchlog.OutcomeReturned}} {
		convertedFrom(t, lay, id, c[0], c[1])
		run()
		if readText(t, lay.UserSettings()) != former {
			t.Errorf("%s: %s", id, readText(t, lay.UserSettings()))
		}
	}
	convertedFrom(t, lay, "sw-4", "0.4.1", switchlog.OutcomeDone)
	run()
	if !strings.Contains(readText(t, lay.UserSettings()), "__status_show") {
		t.Error("the next conversion did not go through the rules")
	}
}

func TestWhereNothingWasConvertedNoRuleIsTouched(t *testing.T) {
	lay, _, run := rulesWorld(t)
	if err := os.Remove(lay.SwitchLog()); err != nil {
		t.Fatal(err)
	}
	const former = `{"permissions":{"deny":["mcp__plugin_nestbox_nestbox__status"]}}`
	putFile(t, lay.UserSettings(), former)
	if lines := run(); len(lines) != 0 || readText(t, lay.UserSettings()) != former {
		t.Errorf("%+v %s", lines, readText(t, lay.UserSettings()))
	}
}

func TestAFileThatCannotBeChangedIsNamedAndStopsNoOther(t *testing.T) {
	lay, web, run := rulesWorld(t)
	putFile(t, lay.UserSettings(), `{"permissions": not JSON`)
	shared := filepath.Join(web, ".claude", "settings.json")
	putFile(t, shared, `{"permissions":{"deny":["mcp__plugin_nestbox_nestbox__send"]}}`)
	told := switchlog.Told(run())
	if len(told) != 2 || told[0].What != lay.UserSettings() || !strings.Contains(told[0].Text, "could not be changed") {
		t.Errorf("told %+v", told)
	}
	if !strings.Contains(readText(t, shared), "__inbox_send") {
		t.Error("the other file was left out")
	}
}

func TestAFolderThatIsNotThereOrDoesNotAnswerIsNamed(t *testing.T) {
	lay, web, run := rulesWorld(t)
	if err := os.RemoveAll(web); err != nil {
		t.Fatal(err)
	}
	if told := switchlog.Told(run()); len(told) != 1 || told[0].What != web || !strings.Contains(told[0].Text, "could not be looked at (no such file or directory)") {
		t.Errorf("told %+v", told)
	}

	// A pipe that nobody writes to holds whoever reads it, as a lost disk does.
	lay, _, run = rulesWorld(t)
	shared := filepath.Join(lay.Entry, ".claude", "settings.json")
	if err := errors.Join(os.MkdirAll(filepath.Dir(shared), 0o700), syscall.Mkfifo(shared, 0o600)); err != nil {
		t.Fatal(err)
	}
	limit := toolRulesLimit
	toolRulesLimit = 50 * time.Millisecond
	defer func() { toolRulesLimit = limit }()
	lines := run()
	if told := switchlog.Told(lines); len(told) != 2 || told[0].What != lay.Entry || !strings.Contains(told[0].Text, "could not be looked at in time") {
		t.Errorf("told %+v", told)
	}
	if f, err := os.OpenFile(shared, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil { // lets the reader go
		f.Close()
	}
}

func TestTheLocalFilesOfAFolderBelowItsRepositoryAreBothGoneThrough(t *testing.T) {
	lay, web, _ := rulesWorld(t)
	sub := filepath.Join(web, "part")
	const former = `{
  "permissions": {
    "deny": ["mcp__plugin_nestbox_nestbox__reply"]
  }
}
`
	root, own := filepath.Join(web, ".claude", "settings.local.json"), filepath.Join(sub, ".claude", "settings.local.json")
	real := filepath.Join(lay.Home, "dotfiles.json")
	putFile(t, root, former)
	putFile(t, real, former)
	if err := errors.Join(os.MkdirAll(filepath.Dir(own), 0o700), os.Symlink(real, own), os.Chmod(root, 0o640)); err != nil {
		t.Fatal(err)
	}
	w := &ruleWork{lay: lay, clk: clock.Real(), seen: map[string]bool{}}
	if lines := w.place(t.Context(), sub, false); len(lines) != 2 {
		t.Errorf("%+v", lines)
	}
	for _, p := range []string{root, real} {
		if got := readText(t, p); !strings.Contains(got, "__inbox_reply") || !strings.HasPrefix(got, "{\n  \"permissions\": {\n    \"deny\": [") {
			t.Errorf("%s:\n%s", p, got)
		}
	}
	if to, err := os.Readlink(own); err != nil || to != real {
		t.Errorf("the link: %q %v", to, err)
	}
	if fi, err := os.Stat(root); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("the mode: %v %v", fi.Mode(), err)
	}
}

// Every former name leads to a tool there is, and none of them is one still.
func TestTheFormerToolsAreToolsUnderAnotherNameNow(t *testing.T) {
	tools := map[string]bool{}
	for _, d := range Declarations() {
		for _, x := range d.Tools() {
			tools[x.Name] = true
		}
	}
	for former, now := range coredecl.FormerTools {
		if !tools[now] || tools[former] {
			t.Errorf("%s -> %s: there %v, the former one still there %v", former, now, tools[now], tools[former])
		}
	}
}
