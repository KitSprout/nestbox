package changes_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/changes/view"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

func toolRule(name string) string { return "mcp__plugin_nestbox_nestbox__" + name }

func permissions(list string, rules ...string) string {
	b, _ := json.Marshal(map[string]any{"permissions": map[string]any{list: rules}})
	return string(b)
}

// A permission rule that names no tool of nestbox's is said once for its file, by the
// host's query and by that of each folder that reads it, with the tool's present name
// where it has one; one that names a tool, by a pattern too, one of an extension and one
// whose present name stands beside it are not. Nothing is rewritten.
func TestARuleThatNamesNoToolIsSaid(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	shared := filepath.Join(w.web, ".claude", "settings.json")
	user := permissions("deny", toolRule("*"), toolRule("ext_notes_add"), toolRule("settings_show")+"(x)", toolRule("settings_show"), "Bash(rm *)")
	local := permissions("deny", toolRule("show_settings"), toolRule("gone"))
	both := permissions("ask", toolRule("propose_change"), toolRule("changes_propose"))
	writeFile(t, w.Layout.UserSettings(), user)
	writeFile(t, w.local(), local)
	writeFile(t, shared, both)
	want := []string{w.local() + `: the rule "` + toolRule("show_settings") + `" names a nestbox tool that does not exist; its name now is settings_show`,
		w.local() + `: the rule "` + toolRule("gone") + `" names a nestbox tool that does not exist`}
	for _, folder := range []string{"", "web"} {
		s := w.show(coretest.Other(), view.ShowArgs{Folder: folder})
		if !slices.Equal(s.Warnings, want) {
			t.Errorf("%q: %q", folder, s.Warnings)
		}
		if text := renderSettings(t, s); folder == "" && !strings.HasPrefix(text, "warning: "+want[0]+"\nwarning: "+want[1]+"\nAsk in the entry to correct it, or use 'nestbox settings set --claude <target>'.\n") {
			t.Errorf("the text begins otherwise:\n%s", text)
		}
	}
	s := w.show(coretest.Other(), view.ShowArgs{Folder: "web", Effective: true})
	if text := renderSettings(t, s); !strings.Contains(text, "warning: "+want[0]+"\n") || strings.Contains(text, "turns off these nestbox tools here: show_settings") {
		t.Errorf("in effect:\n%s", text)
	}
	writeFile(t, w.Layout.UserSettings(), "{}")
	if s := w.show(coretest.Other(), view.ShowArgs{Folder: "web"}); len(s.DeniedTools) != 0 {
		t.Errorf("turned off by rules without a tool: %q", s.DeniedTools)
	}
	writeFile(t, w.Layout.UserSettings(), user)
	if s := w.show(coretest.Other(), view.ShowArgs{Folder: "entry"}); len(s.Warnings) != 0 {
		t.Errorf("a folder that does not read them: %q", s.Warnings)
	}
	if readFile(t, w.local()) != local || readFile(t, shared) != both || readFile(t, w.Layout.UserSettings()) != user {
		t.Error("a file was changed")
	}
	// In another list of the file the present name does not count.
	writeFile(t, shared, `{"permissions": {"ask": ["`+toolRule("propose_change")+`"], "deny": ["`+toolRule("changes_propose")+`"]}}`)
	if s := w.show(coretest.Other(), view.ShowArgs{}); len(s.Warnings) != 3 {
		t.Errorf("%q", s.Warnings)
	}
}

// Three such rules in three files are corrected as one change with one yes, and nothing
// is warned of then.
func TestRulesThatNameNoToolAreCorrectedAsOneChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.UserSettings(), permissions("deny", toolRule("show_settings")))
	writeFile(t, w.local(), permissions("deny", toolRule("propose_change")))
	writeFile(t, w.Layout.EntryProjectSettings(), permissions("ask", toolRule("confirm_change")))
	if s := w.show(coretest.Other(), view.ShowArgs{}); len(s.Warnings) != 3 {
		t.Fatalf("%q", s.Warnings)
	}
	value := func(now string) string { return `["` + toolRule(now) + `"]` }
	p := w.proposed(w.propose(w.entry(), changes.KindMany, raw(`{"changes":[
		{"target":"user","key_path":"permissions.deny","value":`+value("settings_show")+`},
		{"target":"local","folder":"web","key_path":"permissions.deny","value":`+value("changes_propose")+`},
		{"target":"entry","key_path":"permissions.ask","value":`+value("changes_confirm")+`}]}`)))
	w.confirmInEntry(p)
	w.Settle()
	if s := w.show(coretest.Other(), view.ShowArgs{Folder: "web"}); w.state(p.ID) != "applied" || len(s.Warnings) != 0 ||
		!slices.Contains(s.DeniedTools, "changes_propose") || !slices.Contains(s.DeniedTools, "settings_show") {
		t.Errorf("%s: %q, denied %q", w.state(p.ID), s.Warnings, s.DeniedTools)
	}
}

// Whether nestbox starts with the host is a row of the query and of the menu that no
// menu changes: the system service manager has it.
func TestTheStartAtBootIsARowThatIsOnlyShown(t *testing.T) {
	t.Parallel()
	for starts, says := range map[string]string{"off": "off", "on": "on", "": "unknown"} {
		w := newWorldWith(t, "", &others{starts: starts})
		s := w.show(coretest.Terminal(), view.ShowArgs{})
		if text := renderSettings(t, s); !strings.Contains(text, "\nautostart  = "+says+" (nestbox autostart on|off)\n") {
			t.Errorf("%q:\n%s", starts, text)
		}
		m := settingIn(t, w.menu(), "", "autostart")
		if m.Value != says || m.Form != "table" || !strings.Contains(m.Fixed, "nestbox autostart on|off") || m.Group != "" {
			t.Errorf("%q: in the menu %+v", starts, m)
		}
		if r := w.Call(coretest.Terminal(), true, changes.KindSetting, raw(`{"key":"autostart","value":"on"}`)); r.OK {
			t.Error("it is a setting")
		}
	}
}

// The settings at their default are counted, and listed with it in the full text; the
// answer has them only when it is asked for whole.
func TestSettingsAtTheirDefaultAreCountedAndListedInFull(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "schema = 2\nusage.interval = \"2d\"\n")
	short := renderSettings(t, w.show(coretest.Terminal(), view.ShowArgs{}))
	if strings.Contains(short, "limits.log_retention") || !strings.Contains(short, " other keys are at their default; run 'nestbox settings -v' to list them.") {
		t.Errorf("short:\n%s", short)
	}
	full := renderSettings(t, w.show(coretest.Terminal(), view.ShowArgs{Verbose: true}))
	for _, line := range []string{"usage.interval  = 2d (default 10m)\n", "limits.log_retention  = 30d (default)\n", "defaults.spawn  = - (default)\n", "plugin.by_hand  = off (default)\n"} {
		if !strings.Contains(full, line) {
			t.Errorf("no %q in\n%s", line, full)
		}
	}
	if strings.Contains(full, "at their default;") {
		t.Errorf("full:\n%s", full)
	}
	if f := renderSettings(t, w.show(coretest.Terminal(), view.ShowArgs{Folder: "web", Verbose: true})); !strings.Contains(f, "folder.create_session  false  -") {
		t.Errorf("a folder in full:\n%s", f)
	}
	keys := func(verbose bool) (out []string) {
		var a view.Answered
		if err := json.Unmarshal(w.Public(changes.OpShow, view.ShowArgs{}, verbose), &a); err != nil {
			t.Fatal(err)
		}
		for _, k := range a.Nestbox {
			out = append(out, k.Key)
		}
		return out
	}
	if got := keys(false); !slices.Equal(got, []string{"update.claude", "plugin.by_hand", "autostart", "usage.interval"}) {
		t.Errorf("by default %q", got)
	}
	if got := keys(true); !slices.Contains(got, "limits.log_retention") {
		t.Errorf("whole %q", got)
	}
}

// While a restart waits, the start options in use until then are given wherever they are
// known: also for one that takes no new ones.
func TestTheStartOptionsUntilARestartAreGivenForARestartAlone(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	w.o.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	w.Settle()
	w.o.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Name: "noop", Reason: "asked"})
	r := w.show(coretest.Other(), view.ShowArgs{Folder: "web"}).Running
	if r == nil || !r.PendingRestart || r.NewOptions || r.UntilRestart == nil || !slices.Contains(*r.UntilRestart, "--capacity") {
		t.Errorf("%+v", r)
	}
}
