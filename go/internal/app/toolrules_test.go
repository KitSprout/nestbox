package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/clock"
	"nestbox/internal/core/coredecl"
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
	if err := switchlog.WriteRecord(lay, clock.Real(), "sw-1", "0.5.0", []switchlog.Line{{What: "holds", Entries: 1}}); err != nil {
		t.Fatal(err)
	}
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
	if last := lines[len(lines)-1]; last.What != toolRulesDone || last.Entries != 2 || last.Tell {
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
	if err := switchlog.WriteRecord(lay, clock.Real(), "sw-2", "0.5.0", []switchlog.Line{{What: "holds", Entries: 1}}); err != nil {
		t.Fatal(err)
	}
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
