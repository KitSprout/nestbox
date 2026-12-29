package changes_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/changes/view"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/docgen"
	"nestbox/internal/ipc"
	"nestbox/internal/textfmt"
)

func (w *world) show(caller core.Caller, a view.ShowArgs) view.Shown {
	w.T.Helper()
	if caller.Class == decl.ToolProcess && a.Folder == "" {
		a.Folder = caller.Folder // a tool answers in text or in the form of the JSON
	}
	r := w.Call(coretest.Other(), false, changes.OpShow, a)
	if !r.OK {
		w.T.Fatalf("refused: %+v", r.Error)
	}
	var s view.Shown
	w.Decode(r, &s)
	return s
}

func TestTheQueryListsEachFilesKeysAndRulesUnderHeadingsByPrecedenceInItsJSON(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.UserSettings(), `{"model":"opus","permissions":{"allow":["Read"]}}`)
	writeFile(t, filepath.Join(w.web, ".claude", "settings.local.json"), `{"model":"sonnet","someNewKey":1}`)
	writeFile(t, filepath.Join(w.web, ".claude", "settings.json"), `{"permissions":{"deny":["Bash"]}}`)
	before := len(w.Events(true))
	s := w.show(coretest.Other(), view.ShowArgs{Folder: "web"})
	var order []string
	for _, f := range s.Files {
		order = append(order, f.Level)
	}
	if got := strings.Join(order, ","); !strings.HasPrefix(got, "service,local,shared,user") &&
		!strings.HasPrefix(got, "managed") {
		t.Fatalf("order %s", got)
	}
	heading := map[string]string{}
	for _, f := range s.Files {
		for _, x := range f.Settings {
			heading[x.Path] = x.Heading
		}
	}
	if heading["someNewKey"] != "other" || heading["model"] != "models" || heading["permissions.deny"] != "permission rules" {
		t.Fatalf("headings %v", heading)
	}
	if len(w.Events(true)) != before {
		t.Fatal("the query made an event")
	}
	var buf bytes.Buffer
	b, _ := json.Marshal(s)
	for _, d := range declsOf() {
		for _, c := range d.Commands() {
			if c.Name == "settings" {
				if err := c.Render(b, textfmt.New(&buf, textfmt.Plain, 0)); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	// The text is the folder's screen: a key no heading knows is counted
	// with the other keys, the model the local file's.
	if strings.Contains(buf.String(), "\nsomeNewKey ") || !strings.Contains(buf.String(), "\n1 other key; run ") ||
		!strings.Contains(buf.String(), "\nmodel  sonnet  local\n") {
		t.Fatalf("text:\n%s", buf.String())
	}
}

func TestTheSettingsInEffectCombineTheLevels(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.UserSettings(), `{"model":"opus","permissions":{"allow":["Read"],"defaultMode":"acceptEdits"}}`)
	local := filepath.Join(w.web, ".claude", "settings.local.json")
	writeFile(t, local, `{"model":"sonnet"}`)
	shared := filepath.Join(w.web, ".claude", "settings.json")
	writeFile(t, shared, `{"permissions":{"deny":["Bash"],"defaultMode":"auto"}}`)
	s := w.show(coretest.ToolOf(core.EntryFolder, "cse_e"), view.ShowArgs{Folder: "web", Effective: true})
	e := s.Effective
	if e == nil {
		t.Fatal("no settings in effect")
	}
	model := ""
	for _, x := range e.Settings {
		if x.Path == "model" {
			model = string(x.Value) + " " + x.File
		}
	}
	if model != `"sonnet" `+local {
		t.Fatalf("model %q", model)
	}
	if len(e.Deny) != 1 || e.Deny[0].File != shared || len(e.Allow) != 1 {
		t.Fatalf("rules %+v %+v", e.Deny, e.Allow)
	}
	if e.Mode != "acceptEdits" || e.ModeFile != w.Layout.UserSettings() || !strings.Contains(e.IgnoredMode, "auto") {
		t.Fatalf("mode %+v", e)
	}
	if e.Sandbox.CanBypass || e.Sandbox.InEffect { // the deny rule on Bash takes the mark away
		t.Fatalf("sandbox %+v", e.Sandbox)
	}
	if e.TemporaryNote == "" {
		t.Fatal("no word on a running session's own mode")
	}
	// Read at each request: a hand edit shows at the next one.
	writeFile(t, local, `{"model":"haiku"}`)
	s = w.show(coretest.Other(), view.ShowArgs{Folder: "web", Effective: true})
	for _, x := range s.Effective.Settings {
		if x.Path == "model" && string(x.Value) != `"haiku"` {
			t.Fatalf("not read again: %s", x.Value)
		}
	}
}

func TestUnreadableManagedSettingsShowTheManagedLevelUnknown(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	w := newWorld(t, "")
	d := filepath.Join(w.web, "managed", "managed-settings.d")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(d, 0o755) })
	s := w.show(coretest.Other(), view.ShowArgs{Folder: "web", Effective: true})
	if s.Effective.ManagedLevel != "unknown" || !strings.Contains(strings.Join(s.Notes, " "), "overridden") {
		t.Fatalf("managed %q notes %v", s.Effective.ManagedLevel, s.Notes)
	}
	// The answer in JSON names what is not known, and gives no value for it.
	r := w.Call(coretest.Other(), false, changes.OpShow, view.ShowArgs{Folder: "web", Effective: true})
	laid, err := settingsCommand(t).Lay(r.Data, "studio", decl.Pick{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(laid)
	for _, want := range []string{`"mode":null`, `"in_effect":null`, `"not_read":["in_effect"]`, `/managed-settings.d"]`,
		`"not_read":["mode","mode_source","mode_file"]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the answer lacks %s:\n%s", want, b)
		}
	}
	// The folder's screen shows what managed settings may set as unknown,
	// from the managed level, and says why first; the overview's cells say
	// unknown.
	writeFile(t, w.Layout.UserSettings(), `{"model":"opus","permissions":{"deny":["Bash"]}}`)
	text := renderSettings(t, w.show(coretest.Other(), view.ShowArgs{Folder: "web"}))
	for _, want := range []string{
		"warning: managed settings cannot be read, so a value they may set shows as unknown\n",
		"\npermissions.defaultMode  unknown  managed\n", "\nsandbox.enabled  unknown  managed\n",
		"\npermissions.deny  unknown  managed\n", "\nmodel  unknown  managed\n",
		"\ncrossSessionInbound  unknown  managed\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the screen lacks %q:\n%s", want, text)
		}
	}
	text = renderSettings(t, w.show(coretest.Terminal(), view.ShowArgs{}))
	if !strings.Contains(text, "\nweb  unknown  unknown  unknown  -  host  unknown\n") {
		t.Errorf("the overview:\n%s", text)
	}
}

func TestASessionAsksForItsOwnFoldersSettingsAndDeniedNestboxToolsAreNamed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, filepath.Join(w.web, ".claude", "settings.local.json"),
		`{"permissions":{"deny":["mcp__plugin_nestbox_nestbox"]}}`)
	s := w.show(coretest.ToolOf("web", "cse_w"), view.ShowArgs{})
	if s.Folder != "web" || !strings.Contains(strings.Join(s.Notes, " "), "every nestbox tool") {
		t.Fatalf("folder %s notes %v", s.Folder, s.Notes)
	}
	if text := renderSettings(t, s); !strings.Contains(text, "\n\nA deny rule turns off every nestbox tool.\n") {
		t.Errorf("the screen does not say so:\n%s", text)
	}
	writeFile(t, filepath.Join(w.web, ".claude", "settings.local.json"),
		`{"permissions":{"deny":["mcp__plugin_nestbox_nestbox__settings_show","mcp__plugin_nestbox_nestbox__changes_propose"]}}`)
	if text := renderSettings(t, w.show(coretest.Other(), view.ShowArgs{Folder: "web"})); !strings.Contains(text,
		"\nA deny rule turns off these nestbox tools: settings_show, changes_propose.\n") {
		t.Errorf("the screen does not name them:\n%s", text)
	}
}

func TestAStartOptionNotYetInUseShowsApartFromTheRunningService(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.o.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	p := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]any{"key": "folder.capacity", "value": "4", "folder": "web"}))
	w.confirmInEntry(p)
	s := w.show(coretest.Other(), view.ShowArgs{Folder: "web"})
	text := renderSettings(t, s)
	if s.Running == nil || !s.Running.PendingRestart || !strings.HasPrefix(text,
		"warning: web restarts when idle to take its new start options; run 'nestbox restart web --now' to do it now\n") ||
		!strings.Contains(text, "\nfolder.capacity  4  folder\n") || strings.Contains(text, "(apply)") {
		t.Fatalf("running %+v:\n%s", s.Running, text)
	}
}

func declsOf() []*decl.Decl {
	d := decl.New(changes.Name)
	changes.New().Declare(d)
	return []*decl.Decl{d}
}

func TestTheStatedLimitsOfConfirmationAndOfClaudeCodesRulesAreDeclared(t *testing.T) {
	d := decl.New(changes.Name)
	changes.New().Declare(d)
	text := map[string]string{}
	for _, l := range d.Limits() {
		text[l.Name] = l.Text
	}
	for name, want := range map[string]string{
		"changes_messaging_deny_rule":          "no recipient",
		"changes_ask_in_dontask":               "refused",
		"changes_remote_control_tools_by_name": "by tool name only",
		"changes_managed_unreadable":           "unknown",
		"changes_no_temporary_mode":            "switched to",
	} {
		if !strings.Contains(text[name], want) {
			t.Errorf("limit %s says %q, want a statement with %q", name, text[name], want)
		}
	}
}

func TestAToolWithoutAFolderGetsTheHostsSettingsAsTheCommandDoes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	var text string
	w.Decode(w.Tool("web", "cse_w", changes.ToolShow, map[string]any{}), &text)
	if want := renderSettings(t, w.show(coretest.Other(), view.ShowArgs{})); beforeHint(text) != beforeHint(want) || !strings.Contains(text, "\nweb  ") ||
		!strings.Contains(text, "Use settings_show with folder <name> for one folder") {
		t.Errorf("the tool gives\n%s\nthe command\n%s", text, want)
	}
	w.Decode(w.Tool("web", "cse_w", changes.ToolShow, view.ShowArgs{Folder: "web"}), &text)
	if !strings.HasPrefix(text, "web  ") || !strings.Contains(text, "\nKEY  VALUE  LEVEL\n") {
		t.Errorf("one folder: %q", text)
	}
}

func settingsCommand(t *testing.T) decl.Command {
	t.Helper()
	c, ok := decl.CommandNamed(declsOf(), view.CommandName)
	if !ok {
		t.Fatal("no command settings")
	}
	return c
}

// The answer in JSON gives where each value is from and its value as JSON, a
// list or a table included, and says what could not be read.
func TestTheSettingsAnswerHasEachValueAsJSONAndWhereItIsFrom(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, filepath.Join(w.web, ".claude", "settings.json"), `{"model":"unknown","permissions":{"deny":["Bash"]}}`)
	c := settingsCommand(t)
	read := func(a view.ShowArgs, verbose bool) (out struct {
		Folder  *string
		Nestbox []struct {
			Key, Level string
			Value      any
		}
		Folders []map[string]any
		Claude  *struct {
			Rows []struct {
				Key    string
				Value  any
				Count  *int
				Levels []string
			}
			Effective *struct{ Deny []map[string]any }
		} `json:"claude_code"`
	}) {
		t.Helper()
		r := w.Call(coretest.Other(), false, changes.OpShow, a)
		laid, err := c.Lay(r.Data, "studio", decl.Pick{Verbose: verbose})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(laid)
		if err := docgen.CheckJSON(c, b, verbose); err != nil {
			t.Error(err)
		}
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	host := read(view.ShowArgs{}, false)
	if host.Folder != nil || host.Claude != nil || len(host.Folders) < 2 || len(host.Nestbox) == 0 {
		t.Errorf("the host: %+v", host)
	}
	one, all := read(view.ShowArgs{Folder: "web"}, false), read(view.ShowArgs{Folder: "web", Effective: true}, true)
	if one.Folder == nil || *one.Folder != "web" || len(one.Nestbox) >= len(all.Nestbox) || one.Claude.Effective != nil ||
		len(all.Claude.Effective.Deny) != 1 || all.Claude.Effective.Deny[0]["value"] != "Bash" {
		t.Errorf("one folder: %+v\n%+v", one, all)
	}
	for _, x := range one.Nestbox {
		if x.Key == "folder.path" && (x.Level != "folder" || x.Value != w.web) || x.Key == "folder.deliver" && x.Value == nil {
			t.Errorf("%+v", x)
		}
	}
	for _, r := range one.Claude.Rows {
		switch {
		case r.Key == "model" && (r.Value != "unknown" || r.Count != nil || len(r.Levels) != 1), // a text like any other
			r.Key == "permissions.deny" && (r.Value != nil || r.Count == nil || *r.Count != 1),
			r.Key == "sandbox.enabled" && r.Value != false:
			t.Errorf("%+v", r)
		}
	}
}

func renderSettings(t *testing.T, s view.Shown) string {
	t.Helper()
	var buf bytes.Buffer
	b, _ := json.Marshal(s)
	for _, d := range declsOf() {
		for _, c := range d.Commands() {
			if c.Name == "settings" {
				if err := c.Render(b, textfmt.New(&buf, textfmt.Plain, 0)); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	return buf.String()
}

// The folder's screen leaves out what nestbox writes for itself into the
// service settings file (its allow rules, plugin, hooks switch and
// variables) and counts that file's deny rules, the file protections, with
// the folder's own.
func TestTheFolderScreenCountsOnlyTheDenyRulesOfTheServiceSettingsFile(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.ServiceSettings(ipc.Folder("web").Parts()), `{"disableAllHooks":false,"enabledPlugins":{"nestbox@inline":true},
		"env":{"A":"1","B":"2"},"permissions":{"allow":["mcp__plugin_nestbox_nestbox__status_show"],
		"deny":["Read(//x/.credentials.json)","Edit(//y/**)"]}}`)
	writeFile(t, filepath.Join(w.web, ".claude", "settings.json"), `{"permissions":{"deny":["Bash(rm *)"],"allow":["Read"]}}`)
	s := w.show(coretest.Other(), view.ShowArgs{Folder: "web"})
	text := renderSettings(t, s)
	for _, want := range []string{"\npermissions.deny  3 rules  service, shared\n", "\npermissions.allow  1 rule  shared\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("the screen lacks %q:\n%s", want, text)
		}
	}
	for _, own := range []string{"env", "enabledPlugins", "disableAllHooks", "mcp__plugin_nestbox_nestbox__status_show"} {
		if strings.Contains(text, own) {
			t.Errorf("the screen shows nestbox's own %s:\n%s", own, text)
		}
	}
	// The JSON keeps every key of the file.
	for _, f := range s.Files {
		if f.Level == "service" && len(f.Settings) < 7 {
			t.Errorf("the JSON lost the service file's keys: %+v", f.Settings)
		}
	}
}

// With no folder named the command shows the host's keys, those it
// always shows with their values and any other not at its default, then a
// row of values in effect per folder, the entry first.
func TestWithNoFolderNamedTheCommandShowsTheHostsKeysAndEachFoldersValuesInEffect(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "schema = 2\nusage.interval = \"2d\"\n")
	writeFile(t, w.Layout.UserSettings(), `{"model":"claude-sonnet-5-5","crossSessionInbound":"hold"}`)
	writeFile(t, filepath.Join(w.web, ".claude", "settings.json"), `{"sandbox":{"enabled":true},"model":"opus"}`)
	s := w.show(coretest.Terminal(), view.ShowArgs{})
	text := renderSettings(t, s)
	want := "update.claude  = auto\nplugin.by_hand  = off\nautostart  = unknown (nestbox autostart on|off)\nusage.interval  = 2d\n\n" +
		"FOLDER  PERMISSION MODE  SANDBOX  MODEL  DELIVER  MESSAGING  INBOUND\n" +
		"entry  default  off  claude-sonnet-5-5  -  host  hold\n" +
		"web  default  on  opus  -  host  hold\n\n" +
		"12 other keys are at their default; run 'nestbox settings -v' to list them.\n" +
		"Run 'nestbox settings --folder <name>' for one folder, 'nestbox settings keys' for every key.\n"
	if text != want {
		t.Errorf("the text is\n%s\nwant\n%s", text, want)
	}
	if len(s.Folders) != 2 || s.Folders[1].Sandbox != "on" || s.Folders[0].Model != "claude-sonnet-5-5" {
		t.Errorf("the JSON rows %+v", s.Folders)
	}
}

func TestASettingChangedFromTheDefaultIsStillListedInFull(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.o.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	p := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]any{"key": "folder.capacity", "value": "4", "folder": "web"}))
	w.confirmInEntry(p)
	text := renderSettings(t, w.show(coretest.Other(), view.ShowArgs{Folder: "web"}))
	if !strings.Contains(text, "\nfolder.capacity  4  folder\n") {
		t.Errorf("the changed setting is not listed:\n%s", text)
	}
}

func TestTheSettingsInEffectAreGroupedByFileWithEachPathOnceAndNothingElse(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, filepath.Join(w.web, ".claude", "settings.local.json"), `{"model":"opus","permissions":{"deny":["Bash(rm *)"]}}`)
	text := renderSettings(t, w.show(coretest.Other(), view.ShowArgs{Folder: "web", Effective: true}))
	if !strings.HasPrefix(text, "Settings in effect for web; new sessions start in ") ||
		strings.Contains(text, "nestbox settings (") || strings.Contains(text, "Claude Code settings files") ||
		strings.Count(text, "From ") == 0 || strings.Count(text, "model = ") != 1 || !strings.Contains(text, "deny \"Bash(rm *)\"") {
		t.Errorf("the settings in effect:\n%s", text)
	}
	if strings.Contains(text, "A mode a running session") {
		t.Errorf("the limit's text is repeated in the answer:\n%s", text)
	}
}

func TestTheSettingsInEffectCountNestboxsOwnAllowRulesUnderTheirFile(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.ServiceSettings(ipc.Folder("web").Parts()),
		`{"permissions":{"allow":["mcp__plugin_nestbox_nestbox__status_show","mcp__plugin_nestbox_nestbox__settings_show"]}}`)
	text := renderSettings(t, w.show(coretest.Other(), view.ShowArgs{Folder: "web", Effective: true}))
	if !strings.Contains(text, "2 allow rules nestbox wrote for its own tools; run 'nestbox settings --folder web --effective --json' to list them.") ||
		strings.Contains(text, "mcp__plugin_nestbox_nestbox__status_show") || strings.Contains(text, "claude code") {
		t.Errorf("the settings in effect:\n%s", text)
	}
}

// A real user settings file holds many keys nobody looks up on a folder's
// screen (the theme, the status line, notifications). Besides the fixed
// rows, the screen shows a set key only of the kinds of mode, sandbox,
// permission rules, cross-session, models, plugins, MCP and hooks,
// connectors and environment; the others are counted in the one hint line.
func TestTheFolderScreenShowsKeysOfTheKnownKindsAndCountsTheOthersInItsHint(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.UserSettings(), `{"theme":"dark","statusLine":{"type":"command","command":"x"},
		"agentPushNotifEnabled":true,"autoUpdatesChannel":"stable","pluginConfigs":{"a@m":{"x":1}},
		"modelSettings":{"opus":{"effort":"high"}},"extraKnownMarketplaces":{"m":{"source":{"source":"github","repo":"o/r"}}},
		"hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}]}}`)
	text := renderSettings(t, w.show(coretest.Other(), view.ShowArgs{Folder: "web"}))
	for _, want := range []string{"\nmodelSettings ", "\nextraKnownMarketplaces ", "\nhooks ",
		"\n5 other keys; run 'nestbox settings --folder web --effective' to list every key and rule with its file.\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("the screen lacks %q:\n%s", want, text)
		}
	}
	for _, other := range []string{"theme", "statusLine", "agentPushNotifEnabled", "autoUpdatesChannel", "pluginConfigs"} {
		if strings.Contains(text, "\n"+other+" ") {
			t.Errorf("the screen has a row for %s:\n%s", other, text)
		}
	}
	if strings.Count(text, "Run '")+strings.Count(text, "; run '") != 1 {
		t.Errorf("want one hint line:\n%s", text)
	}
}

// beforeHint is a screen without its last line, which names the command or the
// tool to go on with.
func beforeHint(s string) string {
	s, _, _ = strings.Cut(s, " other keys are at their default;")
	s, _, _ = strings.Cut(s, "\n\nRun ")
	s, _, _ = strings.Cut(s, "\n\nUse ")
	return s
}

func TestTheStatusCountsTheChangesThatWaitForTheUser(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	pending := func() statusdoc.Value { return w.o.c.Status().Host["changes.pending"] }
	if v := pending(); v.Value != 0 || v.Unread {
		t.Errorf("with none: %+v", v)
	}
	w.propose(w.entry(), changes.KindSetting, map[string]any{"key": "folder.capacity", "value": "4", "folder": "web"})
	p := w.proposed(w.propose(w.entry(), changes.KindSetting, map[string]any{"key": "usage.interval", "value": "20m"}))
	if v := pending(); v.Value != 2 {
		t.Errorf("with two: %+v", v)
	}
	w.confirmInEntry(p)
	if v := pending(); v.Value != 1 {
		t.Errorf("with one answered: %+v", v)
	}
}
