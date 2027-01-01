package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/cli/console"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/coretest/laterpart"
	"nestbox/internal/decl"
	"nestbox/internal/docgen"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// extensionDecls are the commands that manage extensions, as their module
// declares them, and one command of nestbox's own.
func extensionDecls() []*decl.Decl {
	d := decl.New("extensions")
	d.Command(decl.Command{Name: "extensions check", Synopsis: "nestbox extensions check <path>", Kind: decl.CommandQuery, NoFields: true})
	d.Command(decl.Command{Name: "extensions", Synopsis: "nestbox extensions [-v]", Kind: decl.CommandQuery, Op: extform.OpList, JSON: extform.Listing{}, Schema: 2,
		Verbose: []string{"rows.docs", "rows.commands.help"}, List: &decl.List{Rows: "rows",
			Empty: "No extensions installed.", Columns: []decl.Column{{Head: "NAME", Field: "name"}, {Head: "VERSION", Field: "version"},
				{Head: "STATE", Field: "state"}, {Head: "SERVICE", Field: "service.state"}, {Head: "REASON", Field: "reason", Sentence: true},
				{Head: "DESCRIPTION", Field: "description", Text: true}}},
		Flags: []decl.Flag{{Name: "v", Short: true}}})
	d.Command(decl.Command{Name: "extensions add", Synopsis: "nestbox extensions add <path> [--as <name>]", Kind: decl.CommandChange,
		Flags: []decl.Flag{{Name: "as", Value: "name"}}, Cancelled: "Not added."})
	d.Command(decl.Command{Name: "extensions available", Synopsis: "nestbox extensions available", Kind: decl.CommandQuery,
		JSON: extform.Available{}, Schema: 2, List: &decl.List{Rows: "extensions", Empty: "No extensions listed.", Columns: []decl.Column{{Head: "NAME", Field: "name"},
			{Head: "DESCRIPTION", Field: "description", Text: true}}}})
	d.Command(decl.Command{Name: "extensions update", Synopsis: "nestbox extensions update [<name>] [--back]", Kind: decl.CommandChange,
		Flags: []decl.Flag{{Name: "back"}}, Cancelled: "Not updated."})
	d.Command(decl.Command{Name: "extensions set", Synopsis: "nestbox extensions set <name>", Kind: decl.CommandChange})
	d.Command(decl.Command{Name: "extensions start", Synopsis: "nestbox extensions start <name>", Kind: decl.CommandChange})
	d.Command(decl.Command{Name: "extensions stop", Synopsis: "nestbox extensions stop <name>", Kind: decl.CommandChange})
	d.Command(decl.Command{Name: "extensions remove", Synopsis: "nestbox extensions remove <name>", Kind: decl.CommandChange, Cancelled: "Not removed."})
	d.Command(decl.Command{Name: "status", Synopsis: "nestbox status", Kind: decl.CommandQuery})
	return []*decl.Decl{d}
}

// runExtension runs a command line in a home folder of its own.
func runExtension(t *testing.T, home string, args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, e strings.Builder
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	code = Run(console.Env{Decls: extensionDecls(), Client: extWarden{t: t, lay: lay}, Stdout: &o, Stderr: &e, Version: "0.3.0",
		Layout: lay,
		Getwd:  func() (string, error) { return home, nil }}, args)
	return code, o.String(), e.String()
}

// writeExtension writes an extension in a folder of home.
func writeExtension(t *testing.T, home, folder, manifestText string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(home, folder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(manifestText), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExtensionsCheckSaysWhatIsWrong(t *testing.T) {
	home := t.TempDir()
	var one = extdir.Head("NAME", "1.0.0", "b") + `, "commands": [
		{"name": "go", "kind": "query", "brief": "b", "run": ["./go"]MORE}]}`
	write := func(name, more string, files map[string]string) {
		writeExtension(t, home, "ext", strings.NewReplacer("NAME", name, "MORE", more).Replace(one), files)
	}
	write("notes", "", nil)
	if code, out, errOut := runExtension(t, home, "extensions", "check", "~/ext"); code != 1 || out != "" ||
		errOut != "error: notes 1.0.0 cannot be installed: go is missing\n" {
		t.Errorf("a missing file: %d %q %q", code, out, errOut)
	}
	write("notes", `, "args": [{"name": "A", "brief": ""}]`, nil)
	if code, out, errOut := runExtension(t, home, "extensions", "check", "ext"); code != 1 ||
		!strings.HasPrefix(out, "~/ext has 2 problems:\n  argument 1 of ") || errOut != "error: ~/ext cannot be installed\n" {
		t.Errorf("two problems: %d %q %q", code, out, errOut)
	}
	write("status", `, "stream": true`, map[string]string{"go": "#!/bin/sh\n"})
	code, out, errOut := runExtension(t, home, "extensions", "check", "ext")
	if code != 0 || out != "status 1.0.0 can be installed.\n" || !strings.Contains(errOut, `"go" is turned off: the field "stream"`) ||
		!strings.Contains(errOut, "--as <name>") {
		t.Errorf("warnings: %d %q %q", code, out, errOut)
	}
	if err := os.Remove(filepath.Join(home, "ext", "go")); err != nil {
		t.Fatal(err)
	}
	write("set", "", nil)
	code, out, _ = runExtension(t, home, "extensions", "check", "ext", "--json")
	if want := `{"schema":1,"name":"set","version":"1.0.0","ok":false,"problems":["go is missing"],"warnings":["\"set\" is a word of nestbox's own, so it is added with --as \u003cname\u003e"],"skipped":[]}` + "\n"; code != 1 || out != want {
		t.Errorf("as JSON: %d %s", code, out)
	}
}

// The check of a manifest of interface 2: what the extension can do without is
// passed over and named, and what this nestbox does not run yet refuses it.
func TestExtensionsCheckReadsInterface2(t *testing.T) {
	home := t.TempDir()
	write := func(rest string) {
		t.Helper()
		writeExtension(t, home, "ext", `{"interface": 2, "name": "feeds", "version": "1.0.0", "brief": "b",
			"commands": [{"name": "list", "kind": "query", "brief": "b", "run": ["sh"]}]`+rest+`}`, nil)
	}
	write("")
	if code, out, errOut := runExtension(t, home, "extensions", "check", "ext"); code != 0 || out != "feeds 1.0.0 can be installed.\n" || errOut != "" {
		t.Errorf("commands alone: %d %q %q", code, out, errOut)
	}
	write(`, "optional": ["weather", "calendar"], "messages": {"send": "s"}, "weather": {}`)
	if code, out, errOut := runExtension(t, home, "extensions", "check", "ext"); code != 0 || errOut != "" ||
		out != "Passed over: weather and calendar, which this version of nestbox does not run.\nfeeds 1.0.0 can be installed.\n" {
		t.Errorf("with what it can do without: %d %q %q", code, out, errOut)
	}
	if code, out, _ := runExtension(t, home, "extensions", "check", "ext", "--json"); code != 0 ||
		out != `{"schema":1,"name":"feeds","version":"1.0.0","ok":true,"problems":[],"warnings":[],"skipped":["weather","calendar"]}`+"\n" {
		t.Errorf("as JSON: %d %s", code, out)
	}
	write(`, "messages": {"send": "s"}, ` + laterpart.Field)
	if code, _, errOut := runExtension(t, home, "extensions", "check", "ext"); code != 1 ||
		errOut != "error: feeds 1.0.0 cannot be installed: "+laterpart.Says+"\n" {
		t.Errorf("one that it needs: %d %q", code, errOut)
	}
}

// The verbose list names what an installed extension goes without.
func TestTheVerboseListNamesTheCapabilitiesPassedOver(t *testing.T) {
	env := demo(t, nil)
	home := env.Layout.Home
	writeExtension(t, home, "feeds", `{"interface": 2, "name": "feeds", "version": "1.0.0", "brief": "b", "optional": ["weather"],
		"commands": [{"name": "list", "kind": "query", "brief": "b", "run": ["sh"]}], "messages": {"send": "s"}, "weather": {}}`, nil)
	const line = "feeds goes without weather, which this version of nestbox does not run"
	if err := coretest.SaveExtension(env.Layout, "feeds", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: filepath.Join(home, "feeds")}}); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := runDemo(env, "extensions", "-v"); code != 0 || !strings.Contains(out, line) {
		t.Errorf("%d %q %q", code, out, errOut)
	}
	if code, out, _ := runDemo(env, "extensions"); code != 0 || strings.Contains(out, "goes without") {
		t.Errorf("without -v: %d %q", code, out)
	}
}

// manage runs a command that asks, with the lines typed at its yes or no,
// on a terminal that cannot show a menu.
func manage(env console.Env, typed []string, args ...string) (int, string, string) {
	env.Stdin = strings.NewReader(strings.Join(typed, "\n") + "\n")
	env.Folders = func() []string { return []string{"entry", "web", "docs"} }
	return runDemo(env, args...)
}

// inMenu runs a command that shows a menu, with the keys pressed in it.
func inMenu(env console.Env, keys string, args ...string) (int, string, string) {
	env.Stdin = strings.NewReader(keys)
	env.Folders = func() []string { return []string{"entry", "web", "docs"} }
	env.KeysMode = func() (func(), error) { return func() {}, nil }
	return runDemo(env, args...)
}

const (
	up    = "\x1b[A"
	down  = "\x1b[B"
	enter = "\r"
	esc   = "\x1b"
)

var askingManifest = extdir.Head("asks", "1.2.3", "ask for things") + `, "docs": "https://example.com/asks", "needs": {"programs": ["sh"]},
	"settings": [{"key": "dir", "ask": "Where", "type": "path"}, {"key": "port", "ask": "Port", "type": "number", "default": 80},
		{"key": "lan", "ask": "Open it?", "type": "switch"}, {"key": "mode", "ask": "Mode", "choices": ["a", "b"], "optional": true}],
	"commands": [{"name": "see", "kind": "query", "brief": "see", "run": ["sh"]},
		{"name": "put", "kind": "action", "brief": "put", "run": ["sh", "-c", "echo \"$NESTBOX_EXT_SET_DIR $NESTBOX_EXT_SET_PORT $NESTBOX_EXT_SET_LAN ${NESTBOX_EXT_SET_MODE-none}\""]},
		{"name": "drop", "kind": "action", "brief": "drop", "run": ["sh"]}]}`

func TestAddShowsAMenuThenInstalls(t *testing.T) {
	env := demo(t, nil)
	home := env.Layout.Home
	writeExtension(t, home, "asks", askingManifest, nil)

	// Nothing is written before the menu's Add.
	for name, keys := range map[string]string{"esc": esc, "ended": "", "cancel": down + enter} {
		if code, out, _ := inMenu(env, keys, "extensions", "add", "./asks"); code != 0 || !strings.HasSuffix(out, "Not added.\n") {
			t.Errorf("%s: %d\n%s", name, code, out)
		}
		if _, err := os.Stat(env.Layout.Extension("asks")); !os.IsNotExist(err) {
			t.Errorf("%s: something was written", name)
		}
	}
	keys := enter + enter + "my things" + enter + // Add without Where goes to it; then it is typed
		down + enter + "\x7f\x7f8080" + enter + down + enter + down + enter + down + enter + // port, lan on, mode a
		down + enter + down + enter + down + " " + down + " " + enter + // put: only in web and docs
		down + down + enter // Add
	code, out, _ := inMenu(env, keys, "extensions", "add", "./asks")
	want := `asks 1.2.3
  Ask for things
  From:  ~/asks (runs in place)
  Runs:  sh, as your user
  Needs: sh
  Docs:  https://example.com/asks

Commands
  asks see  see
  asks put  put (you choose below whether Claude may)
  asks drop  drop (you choose below whether Claude may)

Permissions: none needed

`
	summary := `Where:            ~/my things
Port:             8080
Open it?:         yes
Mode:             a
Claude can put:   only in web, docs
Claude can drop:  yes

asks was added; run 'nestbox help asks' to see its commands.
`
	if code != 0 || !strings.HasPrefix(out, want) || !strings.HasSuffix(out, summary) || !strings.Contains(out, "\x1b[?25h") {
		t.Errorf("add: %d\n%q\nwant\n%s...%s", code, out, want, summary)
	}
	if _, out, _ := runDemo(env, "asks", "put"); out != home+"/my things 8080 1 a\n" {
		t.Errorf("the settings reach the program as %q", out)
	}
	x, err := coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "asks")
	if err != nil || !x.Record.Allowed["put"].In("docs") || x.Record.Allowed["put"].In("entry") ||
		!x.Record.Allowed["drop"].All {
		t.Errorf("allowed: %+v %v", x.Record.Allowed, err)
	}

	// set starts with the present values; an optional value can go.
	keys = down + down + down + enter + down + down + enter + // mode: none
		down + down + enter + down + down + enter + // drop: no
		down + enter // Save
	if code, out, _ := inMenu(env, keys, "extensions", "set", "asks"); code != 0 || !strings.HasSuffix(out, "Claude can drop:  no\n\nasks was changed.\n") {
		t.Errorf("set: %d\n%s", code, out)
	}
	if _, out, _ := runDemo(env, "asks", "put"); out != home+"/my things 8080 1 none\n" {
		t.Errorf("after set the settings reach the program as %q", out)
	}
	x, _ = coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "asks")
	if !x.Record.Allowed["put"].In("web") || x.Record.Allowed["drop"].All {
		t.Errorf("after set allowed: %+v", x.Record.Allowed)
	}
	if code, out, _ := inMenu(env, esc, "extensions", "set", "asks"); code != 0 || !strings.HasSuffix(out, "Nothing was changed.\n") {
		t.Errorf("set, cancelled: %d\n%s", code, out)
	}

	// Without a menu, a setting without a default cannot be given, and set
	// has nothing to ask.
	if code, _, errOut := manage(env, []string{"y"}, "extensions", "add", "./asks", "--as", "other"); code != 1 ||
		errOut != "error: other needs a value for \"Where\", which is given in a menu, and this terminal cannot show one; run 'nestbox extensions add ./asks --as other' in a terminal window\n" {
		t.Errorf("add without a menu: %d %q", code, errOut)
	}
	if code, _, errOut := manage(env, []string{"y"}, "extensions", "set", "asks"); code != 1 || !strings.Contains(errOut, "error: the settings of asks are changed in a menu, and this terminal cannot show one;") {
		t.Errorf("set without a menu: %d %q", code, errOut)
	}
}

func TestAddRefusesWhatCannotBeInstalled(t *testing.T) {
	env := demo(t, nil)
	writeExtension(t, env.Layout.Home, "empty", "{"+extdir.Interface+"}", nil)
	for _, c := range []struct {
		args, errOut string
		code         int
	}{
		{"./demo", `error: an extension named "demo" is already installed; run 'nestbox extensions add ./demo --as <name>' to give it another name`, 1},
		{"./demo --as status", `error: "status" is a word of nestbox's own; run`, 1},
		{"./demo --as context", `error: "context" is a word of nestbox's own; run`, 1},
		{"./demo --as schedule", `error: "schedule" is a word of nestbox's own; run`, 1},
		{"./demo --as Demo", `error: option --as: "Demo" is not a name for an extension`, 2},
		{"./empty", "error: ~/empty cannot be installed", 1},
		{"./nothing", "error: ~/nothing cannot be installed: there is no nestbox-extension.json", 1},
	} {
		if code, _, errOut := manage(env, nil, append([]string{"extensions", "add"}, strings.Fields(c.args)...)...); code != c.code || !strings.HasPrefix(errOut, c.errOut) {
			t.Errorf("%s: %d %s", c.args, code, errOut)
		}
	}
	for _, args := range []string{"add ./demo --as two", "set demo", "remove demo"} {
		env.Terminal, env.FromClaude = true, func() bool { return true }
		if code, _, errOut := manage(env, []string{"y", "y", "y"}, append([]string{"extensions"}, strings.Fields(args)...)...); code != 3 || !strings.HasPrefix(errOut, "error: not from a terminal of your own") {
			t.Errorf("%s from a session: %d %s", args, code, errOut)
		}
	}
}

func TestTwoOfOneExtensionAreApartAndRemovalKeepsTheData(t *testing.T) {
	env := demo(t, nil)
	if code, out, _ := manage(env, []string{"y"}, "extensions", "add", "./demo", "--as", "demo-two"); code != 0 ||
		!strings.HasPrefix(out, "demo 1.0.0, added as demo-two\n") || !strings.Contains(out, "\nClaude can say something:  yes\n\nAdd demo-two with these settings? [y/N] demo-two was added") {
		t.Fatalf("add --as: %d\n%s", code, out)
	}
	if code, out, _ := runDemo(env, "demo-two", "say", "hi"); code != 0 || out != "user says hi\n" {
		t.Errorf("the second one: %d %s", code, out)
	}
	data := env.Layout.ExtensionData("demo-two")
	if err := os.WriteFile(filepath.Join(data, "kept"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runDemo(env, "extensions"); code != 0 || out != "NAME  VERSION  STATE  SERVICE  REASON  DESCRIPTION\n"+
		"demo  1.0.0  problem  -  \"watch\" is turned off: the field \"stream\" is not known to this version of nestbox; a newer one may know it  show a thing\n"+
		"demo-two  1.0.0  problem  -  \"watch\" is turned off: the field \"stream\" is not known to this version of nestbox; a newer one may know it  show a thing\n" {
		t.Errorf("the list: %d\n%s", code, out)
	}
	for _, args := range [][]string{{"extensions", "--json"}, {"extensions", "--json", "--verbose"}} {
		_, out, _ := runDemo(env, args...)
		if err := docgen.CheckJSON(extensionDecls()[0].Commands()[1], []byte(out), len(args) == 3); err != nil {
			t.Error(err)
		}
	}
	_, out, _ := runDemo(env, "extensions", "--json")
	var l struct{ Rows []extform.Listed }
	if err := json.Unmarshal([]byte(out), &l); err != nil || len(l.Rows) != 2 || !l.Rows[1].Choices.Sessions["say"].All || l.Rows[0].Choices.Sessions["say"].All {
		t.Errorf("as JSON: %v\n%s", err, out)
	}

	if code, out, _ := manage(env, []string{"n"}, "extensions", "remove", "demo-two"); code != 0 || !strings.HasSuffix(out, "Not removed.\n") {
		t.Errorf("remove, no: %d %s", code, out)
	}
	if code, out, _ := manage(env, []string{"y"}, "extensions", "remove", "demo-two"); code != 0 ||
		out != "Remove demo-two and keep its data in ~/data/extensions/demo-two/data.\n\nDeleted: its commands, its settings, what Claude may run\n"+
			"Not touched: the folder it runs in, ~/demo\nApplies at once.\nRemove demo-two? [y/N] demo-two was removed; its data is kept in ~/data/extensions/demo-two/data.\n" {
		t.Errorf("remove: %d %s", code, out)
	}
	if code, _, errOut := runDemo(env, "demo-two", "say", "hi"); code != 2 || !strings.Contains(errOut, `unknown command "demo-two say hi"`) {
		t.Errorf("a removed extension's command: %d %s", code, errOut)
	}
	if _, out, _ := manage(env, []string{"n"}, "extensions", "add", "./demo", "--as", "demo-two"); !strings.Contains(out, "kept from before in ~/data/extensions/demo-two/data, used again") ||
		!strings.HasSuffix(out, "Not added.\n") {
		t.Errorf("added again:\n%s", out)
	}
	// With --json the menu goes to standard error.
	if code, out, errOut := inMenu(env, up+up+enter, "extensions", "set", "demo", "--json"); code != 0 || !strings.Contains(errOut, "Save") ||
		!json.Valid([]byte(out)) || !strings.Contains(out, `"message": "demo was changed."`) {
		t.Errorf("set --json: %d %s%s", code, out, errOut)
	}
	if code, out, _ := manage(env, []string{"y"}, "extensions", "remove", "demo"); code != 0 || !strings.HasPrefix(out, "Remove demo.\n\nDeleted: ") || !strings.HasSuffix(out, "\nRemove demo? [y/N] demo was removed.\n") {
		t.Errorf("remove without data: %d %s", code, out)
	}
	if _, err := os.Stat(env.Layout.Extension("demo")); !os.IsNotExist(err) {
		t.Errorf("the folder of an extension without data stays: %v", err)
	}
}

// A session's proposal ends when the user changes the extension at a terminal, which says so.
func TestAChangeAtATerminalSaysThatItTakesThePlaceOfASessions(t *testing.T) {
	env := demo(t, nil)
	if code, out, errOut := inMenu(env, up+up+enter, "extensions", "set", "demo"); code != 0 || strings.Contains(out, "takes the place") {
		t.Fatalf("set: %d %s%s", code, out, errOut)
	}
	x := changer(env.Layout)
	propose := func() (id string) {
		t.Helper()
		resp := x.Tool("entry", "e", "changes_propose", map[string]any{"kind": extform.KindRemove, "content": map[string]string{"extension": "demo"}})
		var p struct{ ID string }
		if x.Decode(resp, &p); p.ID == "" {
			t.Fatalf("%+v", resp)
		}
		return p.ID
	}
	id := propose()
	if code, out, errOut := inMenu(env, up+up+enter, "extensions", "set", "demo"); code != 0 ||
		!strings.Contains(out, "\nThis takes the place of "+id+", which a session proposed and which was not confirmed yet.\ndemo was changed.\n") {
		t.Errorf("set: %d %s%s", code, out, errOut)
	}
	id = propose()
	if code, out, _ := manage(env, []string{"n"}, "extensions", "remove", "demo"); code != 0 || !strings.Contains(out, "\nReplaces: "+id) || strings.Contains(out, "takes the place") {
		t.Errorf("remove: %d %s", code, out)
	}
}

// installDecl declares install and version as their modules do.
func installDecl() *decl.Decl {
	d := decl.New("setup")
	d.Command(decl.Command{Name: "install", Synopsis: "nestbox install", Kind: decl.CommandChange,
		Flags: []decl.Flag{{Name: "version", Value: "X.Y.Z", Doc: "a release"}}})
	d.Command(decl.Command{Name: "version", Synopsis: "nestbox version", Kind: decl.CommandQuery})
	return d
}

func TestExtensionsCheckWarnsOfANameAnotherExtensionHas(t *testing.T) {
	env := demo(t, nil)
	writeExtension(t, env.Layout.Home, "copy", demoManifest, map[string]string{"demo.sh": demoScript})
	if code, out, errOut := runDemo(env, "extensions", "check", "copy"); code != 0 || out != "demo 1.0.0 can be installed.\n" ||
		!strings.HasSuffix(errOut, "\nwarning: an extension named \"demo\" is already installed, so it is added with --as <name>\n") {
		t.Errorf("another folder: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := runDemo(env, "extensions", "check", "demo"); code != 0 || strings.Contains(errOut, "already installed") {
		t.Errorf("the folder it runs from: %d %q", code, errOut)
	}
}

func TestTheListShowsABackgroundServiceAndHowItLastEnded(t *testing.T) {
	home := t.TempDir()
	writeExtension(t, home, "pinger", extdir.Head("pinger", "1.0.0", "keep in touch")+`,
		"service": {"run": ["sh", "./run.sh"]}}`, map[string]string{"run.sh": "sleep 1\n"})
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	if err := coretest.SaveExtension(lay, "pinger", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: filepath.Join(home, "pinger")}, ServiceAsked: true}); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runExtension(t, home, "extensions"); code != 0 ||
		out != "NAME  VERSION  STATE  SERVICE  REASON  DESCRIPTION\npinger  1.0.0  ok  starting  -  keep in touch\n" {
		t.Errorf("before the warden noted it: %d\n%s", code, out)
	}
	code := 1
	at := time.Date(2026, 12, 20, 1, 2, 0, 0, time.UTC)
	note := extform.ServiceNote{State: ipc.StateBackoff, Since: at, Ends: coretest.EndsOfAProblem,
		LastEnd: &extform.RunEnd{At: at, ExitCode: &code}, Lines: []string{"connecting", "refused: bad token"}}
	stand(lay, "pinger", extform.Stand{Service: note})
	if code, out, _ := runExtension(t, home, "extensions", "-v"); code != 0 ||
		!strings.Contains(out, "pinger  1.0.0  problem  backoff  its background service keeps ending: refused: bad token  keep in touch\n") ||
		!strings.Contains(out, "\npinger: its background service ended at "+textfmt.Time(at, nil)+" with exit code 1\n  connecting\n  refused: bad token\n") {
		t.Errorf("-v after it ended: %d\n%s", code, out)
	}
	refused := ipc.ExitStartRefused
	refusedNote := note
	refusedNote.LastEnd = &extform.RunEnd{At: at, ExitCode: &refused}
	stand(lay, "pinger", extform.Stand{Service: refusedNote})
	if code, out, _ := runExtension(t, home, "extensions", "-v"); code != 0 ||
		!strings.Contains(out, "keeps ending: its program could not be started") ||
		!strings.Contains(out, "\npinger: its background service ended at "+textfmt.Time(at, nil)+" as its program could not be started\n") {
		t.Errorf("-v after a start was refused: %d\n%s", code, out)
	}
	x := extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: filepath.Join(home, "pinger")}, ServiceAsked: true, ServiceOff: true}
	offNote := note
	offNote.State, offNote.LastEnd = ipc.HoldOff, &extform.RunEnd{At: at}
	for want, n := range map[string]extform.ServiceNote{
		" and ran last until " + textfmt.Time(at, nil): offNote,
		"": {State: ipc.HoldOff},
	} {
		if err := coretest.SaveExtension(lay, "pinger", x); err != nil {
			t.Fatal(err)
		}
		stand(lay, "pinger", extform.Stand{Service: n})
		if code, out, _ := runExtension(t, home, "extensions", "-v"); code != 0 ||
			!strings.Contains(out, "\npinger: its background service is off"+want+"; 'nestbox extensions start pinger' starts it\n") ||
			strings.Contains(out, "signal") || strings.Contains(out, "refused: bad token") {
			t.Errorf("-v of one that the user stopped: %d\n%s", code, out)
		}
	}
	x.ServiceOff = false
	if err := coretest.SaveExtension(lay, "pinger", x); err != nil {
		t.Fatal(err)
	}
	stand(lay, "pinger", extform.Stand{Service: note})
	_, out, _ := runExtension(t, home, "extensions", "--json")
	var l struct {
		Rows []extform.Listed `json:"rows"`
	}
	if err := json.Unmarshal([]byte(out), &l); err != nil || len(l.Rows) == 0 || l.Rows[0].Service == nil || l.Rows[0].Service.State != ipc.StateBackoff ||
		!l.Rows[0].Service.Since.Equal(at) || l.Rows[0].Service.LastEnd.ExitCode == nil {
		t.Errorf("as JSON: %v\n%s", err, out)
	}
	if err := coretest.SaveExtension(lay, "pinger", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: filepath.Join(home, "pinger")},
		ServiceOff: true, ServiceAsked: true}); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runExtension(t, home, "extensions"); code != 0 || !strings.Contains(out, "pinger  1.0.0  ok  off  -  keep in touch\n") {
		t.Errorf("turned off: %d\n%s", code, out)
	}
}

func TestTheVerboseListSaysWhenAHealthCheckAnswered(t *testing.T) {
	home := t.TempDir()
	writeExtension(t, home, "share", `{"interface": 2, "name": "share", "version": "1.0.0", "brief": "b",
		"commands": [{"name": "list", "kind": "query", "brief": "b", "run": ["sh"]}], "health": {"run": ["sh"]}}`, nil)
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	if err := coretest.SaveExtension(lay, "share", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: filepath.Join(home, "share")}}); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 20, 1, 2, 0, 0, time.UTC)
	stand(lay, "share", extform.Stand{Health: extform.HealthNote{Last: &extform.Health{State: extform.HealthOK, Message: "connected", At: at}}})
	line := "share said at " + textfmt.Time(at, nil) + ": ok, connected\n"
	if code, out, errOut := runExtension(t, home, "extensions", "-v"); code != 0 || !strings.Contains(out, "\n"+line) {
		t.Errorf("%d %q\n%s", code, errOut, out)
	}
	if _, out, _ := runExtension(t, home, "extensions"); strings.Contains(out, "said at") {
		t.Errorf("without -v:\n%s", out)
	}
}

func TestAServiceAFolderGainsAfterItWasAddedRunsOnlyOnceAllowed(t *testing.T) {
	env := demo(t, nil)
	home := env.Layout.Home
	const see = `"commands": [{"name": "see", "kind": "query", "brief": "see", "run": ["sh"]}]`
	writeExtension(t, home, "pinger", extdir.Head("pinger", "1.0.0", "keep in touch")+`, `+see+`}`, nil)
	if code, out, errOut := manage(env, []string{"y"}, "extensions", "add", "./pinger"); code != 0 || !strings.Contains(out, "pinger was added") {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	writeExtension(t, home, "pinger", extdir.Head("pinger", "1.0.0", "keep in touch")+`, `+see+`,
		"service": {"run": ["sh", "./run.sh"]}}`, map[string]string{"run.sh": "sleep 1\n"})
	if code, out, _ := runDemo(env, "extensions"); code != 0 || !strings.Contains(out,
		"pinger  1.0.0  ok  held  -  keep in touch\n") {
		t.Errorf("the list: %d\n%s", code, out)
	}
	if _, out, _ := runDemo(env, "extensions", "-v"); !strings.Contains(out, "\npinger: its background service is held until you allow it; run 'nestbox extensions update pinger', which asks\n") {
		t.Errorf("the verbose list:\n%s", out)
	}
	if code, out, _ := manage(env, []string{"n"}, "extensions", "update", "pinger"); code != 0 || !strings.HasPrefix(out, "pinger 1.0.0 adds\n  A background service runs all the time") ||
		!strings.HasSuffix(out, "Update pinger with these settings? [y/N] Not updated.\n") {
		t.Errorf("update: %d %q", code, out)
	}
	// The menu says what it needs and starts with it off.
	code, out, _ := inMenu(env, esc, "extensions", "set", "pinger")
	if code != 0 || !strings.Contains(out, "A background service runs all the time and starts with nestbox.") ||
		!strings.Contains(out, "Runs its background service") {
		t.Errorf("set: %d\n%s", code, out)
	}
	if x, _ := coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "pinger"); !x.ServiceHeld() {
		t.Fatal("cancelled, it is allowed")
	}
	if code, out, _ := inMenu(env, enter+up+enter+down+enter, "extensions", "set", "pinger"); code != 0 || !strings.HasSuffix(out, "pinger was changed.\n") {
		t.Errorf("allowed: %d\n%s", code, out)
	}
	if x, _ := coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "pinger"); x.ServiceHeld() || x.Record.ServiceOff {
		t.Errorf("after yes: %+v", x.Record)
	}
}

func TestARemovalWhoseFilesCannotBeDeletedSaysSoAndIsDoneLater(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes and reads where the mode forbids it")
	}
	env := demo(t, nil)
	writeExtension(t, env.Layout.Home, "pinger", extdir.Head("pinger", "1.0.0", "keep in touch")+`,
		"service": {"run": ["sh", "./run.sh"]}}`, map[string]string{"run.sh": "sleep 1\n"})
	if code, out, errOut := manage(env, []string{"y"}, "extensions", "add", "./pinger"); code != 0 {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	dir := env.Layout.Extension("pinger")
	if err := os.MkdirAll(env.Layout.ExtensionDataPrev("pinger"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o700) }()
	code, out, errOut := manage(env, []string{"y"}, "extensions", "remove", "pinger")
	if code != 0 || errOut != "" || !strings.HasSuffix(out, "pinger was removed, and some of its files in ~/data/extensions/pinger could not be deleted yet; nestbox tries again.\n") {
		t.Errorf("remove: %d %q %q", code, out, errOut)
	}
	if _, there := coretest.ExtensionRow(env.Layout, "pinger"); there {
		t.Error("it is still installed")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	changer(env.Layout).Advance(time.Minute)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("its files stay: %v", err)
	}
}

// What a command that starts or stops a service says where it is not simply on or off.
func TestStartingAServiceSaysWhatKeepsItFromRunning(t *testing.T) {
	env := demo(t, nil)
	home := env.Layout.Home
	put := func(more string) {
		t.Helper()
		writeExtension(t, home, "pinger", extdir.Head("pinger", "1.0.0", "keep in touch")+`, "commands": [{"name": "see", "kind": "query", "brief": "see", "run": ["sh"]}]`+more+`}`, map[string]string{"run.sh": "sleep 1\n"})
	}
	put("")
	if code, out, errOut := manage(env, []string{"y"}, "extensions", "add", "./pinger"); code != 0 {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	const service = `, "service": {"run": ["sh", "./run.sh"], "without": "it hears of nothing."}`
	put(service)
	says := func(code int, want string, args ...string) {
		t.Helper()
		got, out, errOut := manage(env, nil, append([]string{"extensions"}, args...)...)
		if text := strings.Join(strings.Fields(out+errOut), " "); got != code || !strings.Contains(text, want) {
			t.Errorf("%v: %d %q, want %d %q", args, got, text, code, want)
		}
	}
	says(1, "pinger gained its background service since it was added, and you have not been asked about it; run 'nestbox extensions update pinger', which shows what it may do and asks", "start", "pinger")
	says(0, "pinger's background service is stopped and stays off: it hears of nothing; 'nestbox extensions start pinger' starts it again.", "stop", "pinger")
	put(service + `, "needs": {"programs": ["no-such-program"]}`)
	says(0, "pinger's background service is on; it runs whenever nestbox does, until 'nestbox extensions stop pinger'. Its state is problem: needs the program \"no-such-program\"", "start", "pinger")
	says(0, "pinger's background service is on already", "start", "pinger")
}
