package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/coretest/progtest"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

var demoManifest = extdir.Head("demo", "1.0.0", "show a thing") + `, "commands": [
	{"name": "list", "kind": "query", "brief": "list things", "run": ["./demo.sh", "list"],
	 "flags": [{"name": "all", "type": "switch", "brief": "every thing"}, {"name": "kind", "brief": "only these", "choices": ["red", "blue"]}],
	 "output": {"format": "tab", "columns": ["name", {"field": "size", "as": "bytes"}, {"field": "at", "as": "time"}]}},
	{"name": "bad", "kind": "query", "brief": "print a bad row", "run": ["./demo.sh", "bad"],
	 "output": {"format": "tab", "columns": ["name", "size"]}},
	{"name": "say", "kind": "action", "brief": "say something", "help": "Says it at once.\nTwice if need be.", "run": ["./demo.sh", "say"],
	 "args": [{"name": "text", "brief": "what to say"}], "examples": ["say hello"]},
	{"name": "log in", "kind": "change", "brief": "log in", "run": ["./demo.sh", "login"]},
	{"name": "watch", "kind": "query", "brief": "watch it", "run": ["./demo.sh"], "stream": true}]}`

const demoScript = `case $1 in
list) [ "$NESTBOX_EXT_ARG_ALL" = 1 ] || { [ "$NESTBOX_EXT_ARG_KIND" = blue ] && echo "error: blue is out" >&2 && exit 6; exit 0; }
  printf 'one\t1536\t2026-12-20T01:02:03Z\ntwo\t\t\n' ;;
bad) echo one ;;
say) echo "$NESTBOX_EXT_CALLER says $NESTBOX_EXT_ARG_TEXT" ;;
login) read -r name; echo "Hello $name" ;;
esac
`

// demo installs the demonstration extension in a home folder and gives the
// environment its commands run in.
func demo(t *testing.T, allowed map[string]extform.Allowed) console.Env {
	t.Helper()
	home := t.TempDir()
	if allowed == nil { // asked about, and nowhere
		allowed = map[string]extform.Allowed{"say": {}}
	}
	writeExtension(t, home, "demo", demoManifest, nil)
	progtest.Script(t, filepath.Join(home, "demo", "demo.sh"), demoScript)
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	if err := coretest.SaveExtension(lay, "demo", extform.Record{Allowed: allowed,
		Source: extform.Source{Kind: extform.FromFolder, Address: filepath.Join(home, "demo")}}); err != nil {
		t.Fatal(err)
	}
	return console.Env{Decls: extensionDecls(), Client: extWarden{t: t, lay: lay}, Version: "0.3.0", Terminal: true, Layout: lay, Zone: time.FixedZone("", 8*3600), Host: func() string { return "studio" },
		Installed: func() map[string]string { return installedIn(lay) },
		Getwd:     func() (string, error) { return home, nil }, Signals: func() (<-chan os.Signal, func()) { return make(chan os.Signal), func() {} }}
}

func runDemo(env console.Env, args ...string) (int, string, string) {
	var o, e strings.Builder
	env.Stdout, env.Stderr = &o, &e
	code := Run(env, args)
	return code, o.String(), e.String()
}

func TestAnExtensionsCommandsRunLikeNestboxsOwn(t *testing.T) {
	env := demo(t, nil)
	for _, c := range []struct {
		args, out, errOut string
		code              int
	}{
		{"demo list --all", "NAME  SIZE  AT\none  1.5 KB  2026-12-20 09:02\ntwo  -  -\n", "", 0},
		{"demo list", "", "No rows.\n", 0},
		{"demo list --all -q", "one\ntwo\n", "", 0},
		{"demo list --all --json", `{"rows":[{"at":"2026-12-20T01:02:03Z","name":"one","size":1536},{"at":null,"name":"two","size":null}],"schema":1}`, "", 0},
		{"demo list --all --json --fields name", `{"rows":[{"name":"one"},{"name":"two"}],"schema":1}`, "", 0},
		{"--json demo list --kind blue", `{"error":{"code":"extension_failed","message":"blue is out","exit":6}}`, "", 6},
		{"demo list --kind blue", "", "error: blue is out\n", 6},
		{"demo list --kind green", "", "error: option --kind: \"green\" is none of red, blue\nUsage: nestbox demo list [--all] [--kind <kind>]\n", 2},
		{"demo list --kind red --kind blue", "", "error: option --kind is given twice\nUsage: nestbox demo list [--all] [--kind <kind>]\n", 2},
		{"demo bad", "", "error: 'nestbox demo bad' printed what its extension does not declare: line 1 has 1 value, not 2\n", 1},
		{"demo say hello", "user says hello\n", "", 0},
		{"demo say hello --json", `{"host":"studio","schema":1,"text":"user says hello\n"}`, "", 0},
		{"demo say", "", "error: missing <text>\nUsage: nestbox demo say <text>\n", 2},
		{"demo log in", "Hello Dana\n", "", 0},
		{"demo shout", "", "error: unknown command \"demo shout\"\nUsage: nestbox demo <command> [options]\n", 2},
	} {
		env.Stdin = strings.NewReader("Dana\n")
		code, out, errOut := runDemo(env, strings.Fields(c.args)...)
		var b bytes.Buffer
		if strings.Contains(c.args, "--json") && json.Compact(&b, []byte(out)) == nil {
			out = b.String() // a terminal's JSON is indented
		}
		if code != c.code || out != c.out || errOut != c.errOut {
			t.Errorf("%s: exit %d\n%s%s\nwant %d\n%s%s", c.args, code, out, errOut, c.code, c.out, c.errOut)
		}
	}
	code, _, errOut := runDemo(env, "demo", "watch")
	if code != 1 || !strings.HasPrefix(errOut, `error: 'nestbox demo watch' is turned off: the field "stream" is not known`) {
		t.Errorf("a command of a newer form: %d %s", code, errOut)
	}
}

func TestWhoMayRunAnExtensionsCommand(t *testing.T) {
	refused := "error: 'nestbox demo say' is not allowed for Claude here; run 'nestbox extensions set demo' in a terminal to allow it\n"
	outside := "error: this session was opened outside the folders nestbox lists, so it can only ask, not act; open it in a listed folder, or list this folder with 'nestbox add <path>'\n"
	web, hand := coretest.RunCaller{Session: true, Folder: "web"}, coretest.RunCaller{Session: true, Hand: true}
	byHand := coretest.RunCaller{Session: true, Hand: true, Folder: "web"}
	noTerminal := "error: not from a terminal of your own; run it in your own terminal on the host\n"
	for _, c := range []struct {
		name              string
		terminal          bool
		who               coretest.RunCaller
		allowed           extform.Allowed
		args, out, errOut string
		code              int
	}{
		{"a script's query", false, coretest.RunCaller{}, extform.Allowed{}, "demo list -q --all", "one\ntwo\n", "", 0},
		{"a script's action", false, coretest.RunCaller{}, extform.Allowed{}, "demo say x", "", noTerminal, 3},
		{"a person's action", true, coretest.RunCaller{}, extform.Allowed{}, "demo say x", "user says x\n", "", 0},
		{"a session's query", false, web, extform.Allowed{}, "demo list -q --all", "one\ntwo\n", "", 0},
		{"a session's action", true, web, extform.Allowed{}, "demo say x", "", refused, 3},
		{"allowed everywhere", false, web, extform.Allowed{All: true}, "demo say x", "session says x\n", "", 0},
		{"allowed here", false, web, extform.Allowed{Folders: []string{"web"}}, "demo say x", "session says x\n", "", 0},
		{"allowed elsewhere", false, web, extform.Allowed{Folders: []string{"docs"}}, "demo say x", "", refused, 3},
		{"one opened by hand counts as its folder", false, byHand, extform.Allowed{Folders: []string{"web"}}, "demo say x", "session says x\n", "", 0},
		{"the former tick of those opened by hand counts for nothing", false, byHand, extform.Allowed{}, "demo say x", "", refused, 3},
		{"one opened by hand elsewhere", false, hand, extform.Allowed{All: true}, "demo say x", "", outside, 3},
		{"its query", false, hand, extform.Allowed{}, "demo list -q --all", "one\ntwo\n", "", 0},
		{"a session that is not known", false, coretest.RunCaller{Session: true}, extform.Allowed{All: true}, "demo say x", "", refused, 3},
		{"a session's change", true, web, extform.Allowed{All: true}, "demo log in", "", noTerminal, 3},
	} {
		env := demo(t, map[string]extform.Allowed{"say": c.allowed, "log in": c.allowed})
		env.Terminal, env.Client = c.terminal, extWarden{t: t, lay: env.Layout, who: c.who}
		if code, out, errOut := runDemo(env, strings.Fields(c.args)...); code != c.code || out != c.out || errOut != c.errOut {
			t.Errorf("%s: exit %d %q %q, want %d %q %q", c.name, code, out, errOut, c.code, c.out, c.errOut)
		}
	}
}

// Nothing is run without the warden's answer, also where it said a moment before that
// the command is there; and what it answers is run as it says, whatever the list had.
func TestNothingIsRunWithoutTheWardensAnswer(t *testing.T) {
	env := demo(t, nil)
	for name, c := range map[string]struct {
		err    error
		errOut string
		code   int
	}{
		"it went away": {wardenDown(""), notRunning, 4},
		"it was taken away": {&api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: coretest.RunGone("demo", "say").Message},
			"error: 'nestbox demo say' is gone: the extension was changed meanwhile\n", 1},
		"it is being changed": {coretest.RunChanging(coretest.RunCaller{}, "demo"), "error: demo is being changed; try again when that is done\n", 1},
	} {
		env.Client = extWarden{t: t, lay: env.Layout, run: c.err}
		if code, out, errOut := runDemo(env, "demo", "say", "x"); code != c.code || out != "" || errOut != c.errOut {
			t.Errorf("%s: exit %d %q %q", name, code, out, errOut)
		}
	}
}

// What the warden answers is shown as that says, also where the list was made before the
// command was declared otherwise.
func TestACommandIsShownAsTheAnswerDeclaresIt(t *testing.T) {
	env := demo(t, nil)
	env.Client = extWarden{t: t, lay: env.Layout, answers: func(r *extrun.RunReply) { r.Output, r.RowsOf = nil, "" }}
	if code, out, errOut := runDemo(env, "demo", "list", "--all"); code != 0 || !strings.HasPrefix(out, "one\t1536\t") {
		t.Errorf("one that gives no rows any more: %d %q %q", code, out, errOut)
	}
}

func TestTheHelpGrowsWithAnExtension(t *testing.T) {
	env := demo(t, nil)
	_, out, _ := runDemo(env, "help")
	if want := "\n\nExtensions:\n  demo                        show a thing\n\nOthers"; !strings.Contains(out, want) {
		t.Errorf("help:\n%s", out)
	}
	_, out, _ = runDemo(env, "help", "demo", "say")
	for _, want := range []string{"Say something.\n\nSays it at once.\nTwice if need be.\n", "Usage: nestbox demo say <text>\n", "<text>  what to say", "nestbox demo say hello"} {
		if !strings.Contains(out, want) {
			t.Errorf("the command's help lacks %q:\n%s", want, out)
		}
	}
	for _, args := range [][]string{{"help", "demo"}, {"demo"}, {"demo", "--help"}} {
		code, out, _ := runDemo(env, args...)
		if code != 0 || !strings.HasPrefix(out, "Show a thing.\n\nUsage: nestbox demo <command> [options]\n") ||
			!strings.Contains(out, "demo watch  watch it (turned off: it needs a newer nestbox)") {
			t.Errorf("%v: %d\n%s", args, code, out)
		}
	}
	_, out, _ = runDemo(env, "help", "all")
	if !strings.Contains(out, "Extension demo: show a thing\n  demo list [options]  list things\n") {
		t.Errorf("help all:\n%s", out)
	}

	// Where its document is: an address as it is, a file of its folder in full.
	for docs, want := range map[string]string{"https://example.com/demo": "https://example.com/demo", "./docs/x.md": "~/demo/docs/x.md"} {
		writeExtension(t, env.Layout.Home, "demo", strings.Replace(demoManifest, `"commands"`, `"docs": "`+docs+`", "commands"`, 1), nil)
		if _, out, _ := runDemo(env, "help", "demo"); !strings.Contains(out, "\n\nDocumentation: "+want+"\n\nRun 'nestbox help <command>'") {
			t.Errorf("help of one with docs %s:\n%s", docs, out)
		}
		full := strings.Replace(want, "~", env.Layout.Home, 1)
		if _, out, _ := runDemo(env, "extensions", "--json", "--verbose"); !strings.Contains(out, `"docs": "`+full+`"`) || !strings.Contains(out, `"reason": "\"watch\" is turned off`) {
			t.Errorf("the listing of one with docs %s:\n%s", docs, out)
		}
	}

	// None of its commands has a name this nestbox can read.
	writeExtension(t, env.Layout.Home, "demo", extdir.Head("demo", "1.0.0", "show a thing")+`, "commands": [{"kind": "query"}]}`, nil)
	if code, out, _ := runDemo(env, "demo"); code != 0 || !strings.HasPrefix(out, "Show a thing.\n") {
		t.Errorf("one without a named command: %d\n%s", code, out)
	}

	// A broken manifest shows in its line only.
	if err := os.WriteFile(filepath.Join(env.Layout.Home, "demo", manifest.File), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runDemo(env, "help"); code != 0 || !strings.Contains(out, "  demo                        problem; run 'nestbox extensions' to see it\n") {
		t.Errorf("help with a broken extension: %d\n%s", code, out)
	}
	for _, args := range [][]string{{"demo", "list"}, {"demo"}, {"help", "demo"}} {
		if code, _, errOut := runDemo(env, args...); code != 1 || !strings.HasPrefix(errOut, "error: demo cannot be used: nestbox-extension.json is not valid JSON") {
			t.Errorf("%v: %d %s", args, code, errOut)
		}
	}
	code, out, _ := runDemo(env, "demo", "list", "--json")
	var e struct{ Error struct{ Code string } }
	if json.Unmarshal([]byte(out), &e) != nil || code != 1 || e.Error.Code != "extension_unusable" {
		t.Errorf("as JSON: %d %s", code, out)
	}
}
