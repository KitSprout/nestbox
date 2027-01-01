package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/store"
)

func TestVersionPrintsTheVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main([]string{"version"}, &out, &errOut); code != 0 {
		t.Fatalf("exit code %d, want 0 (stderr %q)", code, errOut.String())
	}
	if got, want := out.String(), "nestbox "+version+"\n"; !strings.HasPrefix(got, want) {
		t.Errorf("output %q, want %q", got, want)
	}
}

func TestVersionWorksAsEveryCommandDoes(t *testing.T) {
	withoutNestbox(t)
	var out, errOut bytes.Buffer
	if code := Main([]string{"version", "--plain"}, &out, &errOut); code != 0 || out.String() != "nestbox "+version+"\nnestbox did not answer, so no more is known.\n" {
		t.Errorf("version --plain: exit %d, %q (stderr %q)", code, out.String(), errOut.String())
	}
	for _, args := range [][]string{{"version", "--help"}, {"version", "-h"}, {"help", "version"}} {
		out.Reset()
		errOut.Reset()
		if code := Main(args, &out, &errOut); code != 0 || !strings.Contains(out.String(), "Usage: nestbox version") {
			t.Errorf("%v: exit %d, %q (stderr %q)", args, code, out.String(), errOut.String())
		}
	}
	out.Reset()
	errOut.Reset()
	if code := Main([]string{"version", "extra"}, &out, &errOut); code != 2 ||
		!strings.HasPrefix(errOut.String(), "error: ") || !strings.Contains(errOut.String(), "Usage: nestbox version [--check] [--json]") {
		t.Errorf("version extra: exit %d, stderr %q", code, errOut.String())
	}
}

func TestVersionJSONSaysWhetherThisIsTheTestsOwnBuild(t *testing.T) {
	for _, tb := range []string{"", "1"} {
		old := testBuild
		testBuild = tb
		var out, errOut bytes.Buffer
		code := Main([]string{"version", "--json"}, &out, &errOut)
		testBuild = old
		var got struct {
			Version string `json:"version"`
			Test    *bool  `json:"test"`
		}
		if code != 0 || json.Unmarshal(out.Bytes(), &got) != nil || got.Test == nil {
			t.Fatalf("exit %d, output %q", code, out.String())
		}
		if got.Version != version || *got.Test != (tb == "1") {
			t.Errorf("testBuild %q: %+v", tb, got)
		}
	}
}

func TestUnknownArgumentsAreAUsageError(t *testing.T) {
	withoutNestbox(t)
	for _, args := range [][]string{{"nope"}, {"version", "extra"}, {"version", "--json", "x"}} {
		var out, errOut bytes.Buffer
		if code := Main(args, &out, &errOut); code != 2 {
			t.Errorf("Main(%q) exit code %d, want 2", args, code)
		}
		if slices.Contains(args, "--json") {
			// With --json the error is the JSON error object, on standard output.
			if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"bad_arguments"`) || errOut.Len() != 0 {
				t.Errorf("Main(%q): stdout %q, stderr %q; want the JSON error object", args, out.String(), errOut.String())
			}
			continue
		}
		if out.Len() != 0 || errOut.Len() == 0 {
			t.Errorf("Main(%q): stdout %q, stderr %q; want the usage on stderr only", args, out.String(), errOut.String())
		}
	}
}

type testEnv struct{ lay layout.Layout }

func (e testEnv) Layout() (layout.Layout, error) { return e.lay, nil }

func tempLayout(t *testing.T) layout.Layout {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "nbapp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	lay, err := layout.New(layout.Linux, home, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	return lay
}

// withoutNestbox gives a test that runs the program a home folder where nestbox is
// not installed: a word it does not know, and the help, ask the warden for the
// extensions, and a test asks no nestbox of the host it runs on.
func withoutNestbox(t *testing.T) {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "nbapp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv(layout.DataHomeEnv, "")
}

func TestACommandWithNoWardenToAnswerEndsWithExitFour(t *testing.T) {
	withoutNestbox(t)
	var out, errOut bytes.Buffer
	if code := Main([]string{"changes"}, &out, &errOut); code != 4 {
		t.Fatalf("exit code %d, want 4 (stderr %q)", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "not installed") || out.Len() != 0 {
		t.Errorf("stdout %q, stderr %q", out.String(), errOut.String())
	}
}

func TestTheCommandLineKnowsTheCoresCommandsAndHelpListsThem(t *testing.T) {
	withoutNestbox(t)
	var out, errOut bytes.Buffer
	if code := Main([]string{"help", "all"}, &out, &errOut); code != 0 {
		t.Fatalf("exit code %d (stderr %q)", code, errOut.String())
	}
	for _, want := range []string{"changes show <id>  ", "update  ", "settings keys  ", "backup  ", "folders  ", "diag perf  "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help all lacks %q: %s", want, out.String())
		}
	}
	for _, everyday := range []string{"\n  events  ", "\n  sessions  ", "\n  settings  ", "\n  status  "} {
		if strings.Contains(out.String(), everyday) {
			t.Errorf("help all lists the everyday %q: %s", everyday, out.String())
		}
	}
	// A command's help lists the commands it heads; a word that heads
	// several and is none itself lists them.
	for noun, want := range map[string]string{"changes": "changes confirm <id>", "events": "events ack <id>",
		"settings": "settings keys", "backup": "backup restore", "folders": "folders history", "diag": "diag bundle"} {
		var o, e bytes.Buffer
		if code := Main([]string{"help", noun}, &o, &e); code != 0 || !strings.Contains(o.String(), want) {
			t.Errorf("help %s: exit %d, lacks %q:\n%s%s", noun, code, want, o.String(), e.String())
		}
	}
}

func TestHelpAllNamesNoOptionAndVersionOnce(t *testing.T) {
	withoutNestbox(t)
	var out, errOut bytes.Buffer
	if code := Main([]string{"help", "all"}, &out, &errOut); code != 0 {
		t.Fatalf("exit code %d (stderr %q)", code, errOut.String())
	}
	if n := strings.Count(out.String(), "--json"); n != 0 {
		t.Errorf("help all names --json %d times; a command's own help names it:\n%s", n, out.String())
	}
	versions := 0
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "version ") {
			versions++
		}
	}
	if versions != 1 {
		t.Errorf("help names version %d times", versions)
	}
}

func TestEveryDeclaredCommandIsRunnableFromTheCommandLine(t *testing.T) {
	for _, err := range cli.Check(programDecls()) {
		t.Errorf("%v", err)
	}
}

func TestTheHookRoleRunsTheHookProgram(t *testing.T) {
	lay := tempLayout(t)
	var out bytes.Buffer
	code := Hook([]string{"Stop"}, strings.NewReader(`{"session_id":"s"}`), &out, io.Discard, testEnv{lay})
	if code != 0 || out.Len() != 0 {
		t.Fatalf("exit %d, stdout %q", code, out.String())
	}
	ents, err := os.ReadDir(lay.Spool())
	if err != nil || len(ents) != 1 {
		t.Fatalf("spool %v, %v; want the signal spooled with no warden", ents, err)
	}
}

func TestTheHookRoleNeverExitsTwo(t *testing.T) {
	for _, args := range [][]string{nil, {""}, {"Stop", "extra"}, {"--bad-flag"}} {
		var out bytes.Buffer
		code := Hook(args, strings.NewReader(""), &out, io.Discard, testEnv{tempLayout(t)})
		if args != nil && len(args) == 1 && args[0] == "--bad-flag" {
			if code != 0 { // an unknown event is sent like any other
				t.Errorf("Hook(%q) exit %d", args, code)
			}
			continue
		}
		if code != 1 {
			t.Errorf("Hook(%q) exit %d, want 1", args, code)
		}
	}
}

func TestMainChoosesTheHookRole(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main([]string{"hook"}, &out, &errOut); code != 1 {
		t.Fatalf("nestbox hook without an event: exit %d, want 1", code)
	}
}

func TestTheToolRoleListsToolsByTheRoleOfTheServiceAndNeverFails(t *testing.T) {
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n"
	for role, wantChange := range map[string]bool{"entry": true, "folder": false, "": false} {
		var out, errOut bytes.Buffer
		env := func(k string) string {
			if k == "NESTBOX_ROLE" {
				return role
			}
			return ""
		}
		code := MCP(strings.NewReader(list), &out, &errOut, testEnv{tempLayout(t)}, env)
		if code != 0 {
			t.Fatalf("role %q: exit %d", role, code)
		}
		s := out.String()
		if strings.Contains(s, `"update_run"`) == (role == "") || !strings.Contains(s, `"status_show"`) || strings.Contains(s, `"changes_propose"`) == !wantChange {
			t.Errorf("role %q: %s", role, s)
		}
	}
}

func TestMainChoosesTheToolRole(t *testing.T) {
	withoutNestbox(t)
	// An argument after mcp is no tool process: it falls to the command line.
	var out, errOut bytes.Buffer
	if code := Main([]string{"mcp", "extra"}, &out, &errOut); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
}

func TestInstallTakesNoArguments(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main([]string{"install", "now"}, &out, &errOut); code != 2 {
		t.Errorf("exit code %d, want 2", code)
	}
	if !strings.HasPrefix(errOut.String(), "error: ") || !strings.Contains(errOut.String(), "Usage: nestbox install") || out.Len() != 0 {
		t.Errorf("stdout %q, stderr %q", out.String(), errOut.String())
	}
}

func TestInstallAndUninstallAnswerUsageErrorsInTheFormOfEveryCommandAndHelpListsTheirOwnOptionsAndJSON(t *testing.T) {
	for _, c := range []struct {
		args  []string
		usage string
	}{
		{[]string{"install", "--fields", "a"}, "Usage: nestbox install"},
		{[]string{"uninstall", "--nope"}, "Usage: nestbox uninstall [--purge]"},
		{[]string{"uninstall", "now"}, "Usage: nestbox uninstall [--purge]"},
	} {
		var out, errOut bytes.Buffer
		if code := Main(c.args, &out, &errOut); code != 2 || out.Len() != 0 ||
			!strings.HasPrefix(errOut.String(), "error: ") || !strings.Contains(errOut.String(), c.usage) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", c.args, code, out.String(), errOut.String())
		}
	}
	for _, name := range []string{"install", "uninstall", "autostart on", "autostart off"} {
		var out, errOut bytes.Buffer
		if code := Main(append(strings.Fields(name), "--help"), &out, &errOut); code != 0 ||
			strings.Contains(out.String(), "--fields") || !strings.Contains(out.String(), "--json") ||
			!strings.Contains(out.String(), "--plain") {
			t.Errorf("%s --help: exit %d, %q", name, code, out.String())
		}
	}
}

// Every command's help lists --json, but that of a command whose words all go
// to another program.
func TestEveryCommandsHelpListsJSON(t *testing.T) {
	for _, d := range programDecls() {
		for _, c := range d.Commands() {
			var out, errOut bytes.Buffer
			if code := Main(append(strings.Fields(c.Name), "--help"), &out, &errOut); code != 0 ||
				strings.Contains(out.String(), "\n  --json") == c.PassArgs {
				t.Errorf("%s --help: exit %d, --json listed wrongly:\n%s", c.Name, code, out.String())
			}
		}
	}
}

// Every placeholder of a command's help names what it stands for, as
// <time> or <action>, never one letter but the <n> of --limit, which its
// line explains ("at most n rows"); --fields, which picks the members of
// a query's JSON, is offered only by the queries and reads.
func TestEveryPlaceholderIsAWordAndOnlyQueriesOfferFields(t *testing.T) {
	withoutNestbox(t)
	letter := regexp.MustCompile(`<[a-mo-z]>`)
	for _, d := range programDecls() {
		for _, c := range d.Commands() {
			var out, errOut bytes.Buffer
			Main(append(strings.Fields(c.Name), "--help"), &out, &errOut)
			if m := letter.FindAllString(out.String(), -1); len(m) > 0 {
				t.Errorf("%s --help has %v:\n%s", c.Name, m, out.String())
			}
			query := c.Kind == decl.CommandQuery || c.Kind == decl.CommandRead
			if !query && strings.Contains(out.String(), "--fields") {
				t.Errorf("%s --help offers --fields, which a %v has no use for", c.Name, c.Kind)
			}
		}
	}
	var out, errOut bytes.Buffer
	Main([]string{"help", "all"}, &out, &errOut)
	if m := letter.FindAllString(out.String(), -1); len(m) > 0 {
		t.Errorf("help all has %v:\n%s", m, out.String())
	}
	if code := Main([]string{"add", "/x", "--fields", "a", "--json"}, &out, &errOut); code != api.ExitUsage {
		t.Errorf("add takes --fields: exit %d", code)
	}
}

// With --json, install and its family print what they did as one JSON
// object on standard output; their own lines go to standard error, and a
// failure is the JSON error object.
func TestTheInstallCommandsJSONFormIsItsResultAsOneObject(t *testing.T) {
	run := func(code int, result string, err error, args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		got := cli.Run(cli.Env{Decls: programDecls(), Client: &recordingClient{}, Stdout: &out, Stderr: &errOut, Terminal: true,
			Zone: time.UTC, Setup: func(_ string, o cli.SetupOptions) (int, string, error) {
				if !o.JSON {
					t.Errorf("%v: the steps were not told the run is --json", args)
				}
				return code, result, err
			}}, args)
		return got, out.String(), errOut.String()
	}
	code, out, _ := run(0, "nestbox is installed. Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, nestbox-entry.", nil, "install", "--json")
	var doc map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &doc) != nil || len(doc) != 3 || doc["schema"] != 1.0 || doc["host"] != nil ||
		doc["message"] != "nestbox is installed. Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, nestbox-entry." {
		t.Errorf("install --json: exit %d, stdout %q", code, out)
	}
	// An install that ran gives its whole answer, also when it failed, with
	// the exit code that says how.
	report := outcome.Report{Outcome: outcome.Failed, Message: "it failed", Version: "1.1.0", From: "1.0.0", Stage: "start",
		Code: "start_failed", NotOnline: []outcome.NotOnline{{Folder: "web", Reason: "exit 1"}}}
	var filled, errOut bytes.Buffer
	code = cli.Run(cli.Env{Decls: programDecls(), Client: &recordingClient{}, Stdout: &filled, Stderr: &errOut, Zone: time.UTC,
		Host: func() string { return "studio" }, Setup: func(_ string, o cli.SetupOptions) (int, string, error) {
			*o.Install = installForm(report)
			return api.ExitWardenDown, "", errors.New("it failed")
		}}, []string{"install", "--json"})
	want := `{"outcome":"failed","version":"1.1.0","from":"1.0.0","stage":"start","code":"start_failed","detail":null,"log":null,` +
		`"extensions":[],"not_online":[{"folder":"web","reason":"exit 1"}],"copy_at":null,"entry":null,"message":"it failed",` +
		`"host":"studio","schema":1}`
	if got := filled.String(); code != api.ExitWardenDown || compactJSON(t, got) != want {
		t.Errorf("a failed install --json: exit %d\n%s", code, got)
	}
	code, out, _ = run(api.ExitNotAllowed, "", errors.New("not from a terminal of your own"), "uninstall", "--json")
	var e struct{ Error api.Error }
	if code != api.ExitNotAllowed || json.Unmarshal([]byte(out), &e) != nil || e.Error.Exit != 3 || e.Error.Code != api.CodeNotAllowed {
		t.Errorf("uninstall --json refused: exit %d, stdout %q", code, out)
	}
}

func compactJSON(t *testing.T, text string) string {
	t.Helper()
	var b bytes.Buffer
	if err := json.Compact(&b, []byte(text)); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return b.String()
}

func TestAutostartIsACommandOfInstallWithOnAndOffAndNothingElse(t *testing.T) {
	withoutNestbox(t)
	var out, errOut bytes.Buffer
	if code := Main([]string{"help", "autostart"}, &out, &errOut); code != 0 ||
		!strings.Contains(out.String(), "autostart on") || !strings.Contains(out.String(), "autostart off") {
		t.Errorf("help autostart: exit %d, %q (stderr %q)", code, out.String(), errOut.String())
	}
	for _, args := range [][]string{{"autostart"}, {"autostart", "maybe"}, {"autostart", "on", "now"}} {
		out.Reset()
		errOut.Reset()
		if code := Main(args, &out, &errOut); code != 2 || out.Len() != 0 || !strings.HasPrefix(errOut.String(), "error: ") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out.String(), errOut.String())
		}
	}
	out.Reset()
	errOut.Reset()
	if code := Main([]string{"help", "all"}, &out, &errOut); code != 0 ||
		!strings.Contains(out.String(), "\n  autostart on  ") || !strings.Contains(out.String(), "\n  autostart off  ") {
		t.Errorf("help all does not list autostart on and off: %q", out.String())
	}
	out.Reset()
	errOut.Reset()
	if code := Main([]string{"autostart", "on", "--help"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "nestbox autostart on") {
		t.Errorf("autostart on --help: exit %d, %q", code, out.String())
	}
}

func TestHelpListsInstallAndHasHelpForIt(t *testing.T) {
	withoutNestbox(t)
	var out, errOut bytes.Buffer
	if code := Main([]string{"help", "all"}, &out, &errOut); code != 0 {
		t.Fatalf("exit code %d (stderr %q)", code, errOut.String())
	}
	for _, want := range []string{"\n  install  ", "\n  uninstall  ", "\n  autostart on  "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help all lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if code := Main([]string{"help", "install"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "Usage: nestbox install [--entry <path>]") {
		t.Errorf("help install: exit %d, %q (stderr %q)", code, out.String(), errOut.String())
	}
	out.Reset()
	if code := Main([]string{"install", "--help"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "Usage: nestbox install") {
		t.Errorf("install --help: exit %d, %q (stderr %q)", code, out.String(), errOut.String())
	}
}

func TestAWardenThatStartsBeforeInstallFindsTheInstallTable(t *testing.T) {
	h := coretest.New(t, coretest.Options{}, installModule{})
	db, err := store.Open(h.Layout, store.Options{Reader: readerVersion, Version: "1.0.0", Clock: h.Clock})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	err = db.Tx(context.Background(), func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM setup_steps`).Scan(&n)
	})
	if err != nil {
		t.Fatalf("the warden did not create setup_steps: %v", err)
	}
}

// The program's key list holds the format version and the keys declared for
// later features, each marked reserved.
func TestTheKeyListHoldsTheFormatVersionAndTheReservedKeys(t *testing.T) {
	reserved := map[string]bool{}
	all := map[string]bool{}
	for _, d := range programDecls() {
		for _, k := range d.Keys() {
			all[k.Name()] = true
			reserved[k.Name()] = k.Reserved() != ""
		}
	}
	if !all["rules.schema"] || reserved["rules.schema"] {
		t.Error("rules.schema is not in the key list as a built key")
	}
	for _, name := range []string{"folder.config_dir", "runs.timeout", "runs.max_cost_usd", "runs.per_folder", "rules.schedule",
		"summaries.when", "summaries.max_cost_usd", "provider.start_at_boot"} {
		if !reserved[name] {
			t.Errorf("%s is not declared as reserved", name)
		}
	}
	if _, err := programRegistry(); err != nil {
		t.Errorf("the registry: %v", err)
	}
}

// The limits list holds every stated limit, and none speaks of an add-on
// or plugin package as if one were published.
func TestTheLimitsListHoldsEveryStatedLimit(t *testing.T) {
	names := map[string]string{}
	for _, d := range programDecls() {
		for _, l := range d.Limits() {
			names[l.Name] = l.Text
		}
	}
	for _, name := range []string{"claude_nothing_usable", "claude_minimum_version", "folders_one_service_each",
		"boot_mac_needs_autostart", "keeper_update_all_offline", "platform_restarts_everything",
		"usage_read_spent_stops_reading", "backup_unusable_only_an_event", "messaging_label_is_a_hint",
		"launch_plugins_update_by_marketplace", "two_installs_consent_shared", "two_installs_locks_separate",
		"two_installs_folder_in_both"} {
		if names[name] == "" {
			t.Errorf("no limit %s", name)
		}
	}
	for name, text := range names {
		if strings.Contains(text, "Home Assistant and Unraid installs") || strings.Contains(text, "packages rely") {
			t.Errorf("%s speaks of packages as if they existed: %s", name, text)
		}
	}
}
