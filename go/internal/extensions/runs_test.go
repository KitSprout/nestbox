package extensions_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extension"
	"nestbox/internal/extensions"
	"nestbox/internal/fsx"
	"nestbox/internal/manifest"
)

// handTool is the tool process of a session opened by hand, handCommand a command that
// one runs, and runIn a command that a session of folder's service runs.
func handTool() core.Caller { return coretest.HandHookOf("pid:62", "") }

func handCommand() core.Caller {
	c := coretest.Other()
	c.RunHand = "pid:62"
	return c
}

func runIn(folder string) core.Caller {
	c := coretest.Other()
	c.RunFolder, c.RunSession = folder, "cse_1"
	return c
}

func (w *world) run(c core.Caller, tty bool, a extension.RunArgs) (extension.RunReply, *api.Error) {
	w.t.Helper()
	var r extension.RunReply
	resp := w.Call(c, tty, extension.OpRun, a)
	if !resp.OK {
		return r, resp.Error
	}
	w.Decode(resp, &r)
	return r, nil
}

// Who may run which command, by a tool and by a command, however it is asked.
func TestTheWardenSaysWhoMayRunAnExtensionsCommand(t *testing.T) {
	const allowed, notAllowed, scope, gone = "", api.CodeNotAllowed, core.CodeScope, api.CodeNotFound
	everywhere, inWeb := extension.Allowed{All: true, ByHand: true}, extension.Allowed{Folders: []string{"web"}}
	for _, c := range []struct {
		name            string
		caller          core.Caller
		tty             bool
		hand            string // where the session opened by hand is
		tick            extension.Allowed
		look, do, login string
	}{
		{"a person at a terminal", coretest.Terminal(), true, "", extension.Allowed{}, allowed, allowed, allowed},
		{"a script", coretest.Terminal(), false, "", everywhere, allowed, notAllowed, notAllowed},
		{"a tool in the folder ticked", coretest.ToolOf("web", "a"), false, "", inWeb, allowed, allowed, gone},
		{"a tool in another", coretest.ToolOf("docs", "a"), false, "", inWeb, allowed, notAllowed, gone},
		{"a tool where nothing is ticked", coretest.ToolOf("web", "a"), false, "", extension.Allowed{}, allowed, notAllowed, gone},
		{"a command of a session in the folder ticked", runIn("web"), true, "", inWeb, allowed, allowed, notAllowed},
		{"one of a session in another", runIn("docs"), true, "", inWeb, allowed, notAllowed, notAllowed},
		{"one of the entry", runIn(core.EntryFolder), false, "", everywhere, allowed, allowed, notAllowed},
		{"a command of a session nobody knows", coretest.Other(), true, "", everywhere, allowed, notAllowed, notAllowed},
		{"a tool of one opened by hand in the folder", handTool(), false, "web", inWeb, allowed, allowed, gone},
		{"its command", handCommand(), true, "web", inWeb, allowed, allowed, notAllowed},
		{"the former tick of one opened by hand", handCommand(), false, "web", extension.Allowed{ByHand: true}, allowed, notAllowed, notAllowed},
		{"a tool of one opened by hand elsewhere", handTool(), false, "", everywhere, allowed, scope, gone},
		{"its command there", handCommand(), true, "", everywhere, allowed, scope, notAllowed},
	} {
		w := newWorld(t)
		w.hand = c.hand
		w.addActs(c.tick)
		for command, want := range map[string]string{"look": c.look, "do": c.do, "log in": c.login} {
			_, e := w.run(c.caller, c.tty, extension.RunArgs{Extension: "acts", Command: command, Dir: "/"})
			got := ""
			if e != nil {
				got = e.Code
			}
			if got != want || e != nil && want != gone && e.Exit != api.ExitNotAllowed {
				t.Errorf("%s: %s: %+v, want %q", c.name, command, e, want)
			}
		}
		// Each reason is logged once in a while, however often a session tries again.
		refused := map[string]bool{}
		for _, code := range []string{c.look, c.do, c.login} {
			if code == notAllowed || code == scope {
				refused[code] = true
			}
		}
		_, _ = w.run(c.caller, c.tty, extension.RunArgs{Extension: "acts", Command: "do", Dir: "/"})
		if lines := len(w.Logs.Find("core", "core.refuse", "", "")); lines != len(refused) {
			t.Errorf("%s: %d lines in the log, want %d", c.name, lines, len(refused))
		}
	}
}

// While the warden does not know the services yet it says so, for an action of a
// session alone: a query asks for no folder.
func TestAnActionWaitsUntilTheServicesAreKnown(t *testing.T) {
	w := newWorld(t)
	w.addActs(extension.Allowed{All: true})
	c := handCommand()
	c.RunUnknown = true
	if _, e := w.run(c, false, extension.RunArgs{Extension: "acts", Command: "do"}); e == nil || e.Code != api.CodeStarting {
		t.Errorf("an action: %+v", e)
	}
	if _, e := w.run(c, false, extension.RunArgs{Extension: "acts", Command: "look"}); e != nil {
		t.Errorf("a query: %+v", e)
	}
}

// The answer is the whole run, so that who starts it reads nothing of the extension; a
// secret is in it by its file alone, and nothing of what was given is logged.
func TestTheAnswerIsTheWholeRun(t *testing.T) {
	called := []string{}
	b := &beside{}
	w := coretest.New(t, coretest.Options{Folders: []string{"web"}}, extensions.New(), b)
	b.c.On(core.OnNotify(installed.NotifyCalled, core.Observe, func(v any) { called = append(called, fmt.Sprint(v)) }))
	dir := put(t, w.Layout, "notes", extdir.Head("notes", "1.0.0", "b")+`, "settings": [{"key": "place", "ask": "Place"}, {"key": "token", "ask": "Token", "secret": true}],
		"environment": [{"name": "plain", "path": ["bin"]}],
		"commands": [{"name": "add", "kind": "action", "brief": "add", "run": ["./n.sh", "add"], "args": [{"name": "text", "brief": "t"}, {"name": "file", "type": "path", "brief": "f"}],
			"flags": [{"name": "since", "brief": "s"}, {"name": "folder", "brief": "f"}]},
			{"name": "look at", "kind": "query", "timeout": "30s", "brief": "look", "run": ["./n.sh", "look"], "output": {"rows": "found", "columns": ["name"]}}]}`,
		extension.Record{Environment: "plain", Settings: map[string]string{"place": "the-attic"}, Allowed: map[string]extension.Allowed{"add": {All: true}}})
	save(t, w.Layout, "notes", extension.Record{Source: extension.Source{Kind: extension.FromFolder, Address: dir}, Environment: "plain",
		Settings: map[string]string{"place": "the-attic"}, Allowed: map[string]extension.Allowed{"add": {All: true}}})
	secrets := w.Layout.ExtensionSecrets("notes")
	for _, f := range []string{filepath.Join(dir, "bin"), secrets} {
		if err := os.MkdirAll(f, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(secrets, "token"), []byte("hush-hush"), 0o600); err != nil {
		t.Fatal(err)
	}
	ask := func(a extension.RunArgs) (r extension.RunReply, e *api.Error) {
		a.Extension = "notes"
		resp := w.Call(coretest.ToolOf("web", "cse_1"), false, extension.OpRun, a)
		if resp.OK {
			w.Decode(resp, &r)
		}
		return r, resp.Error
	}
	add := extension.RunArgs{Command: "add", Input: json.RawMessage(`{"text": "call Dana", "file": "a.txt", "since": "2026-12-01 09:00", "folder": "web"}`)}.
		From("/work", []string{"PATH=/usr/bin"}, w.Clock.Now(), time.FixedZone("", 8*3600))
	got, e := ask(add)
	want := extension.RunReply{Kind: manifest.Action, Name: "n.sh", Dir: "/work", Path: []extension.Text{extension.Text(filepath.Join(dir, "bin"))},
		Program: []extension.Text{extension.Text(filepath.Join(dir, "n.sh")), "add", "--since", "2026-12-01T01:00:00Z", "--folder", "web", "--", "call Dana", "/work/a.txt"},
		Variables: map[string]extension.Text{"NESTBOX_EXT_NAME": "notes", "NESTBOX_EXT_DIR": extension.Text(dir), "NESTBOX_EXT_DATA": extension.Text(w.Layout.ExtensionData("notes")), "NESTBOX_EXT_CALLER": "session",
			"NESTBOX_EXT_FOLDER": "web", "NESTBOX_EXT_SET_PLACE": "the-attic", "NESTBOX_EXT_SECRET_TOKEN": extension.Text(filepath.Join(secrets, "token")),
			"NESTBOX_EXT_ARG_TEXT": "call Dana", "NESTBOX_EXT_ARG_FILE": "/work/a.txt", "NESTBOX_EXT_ARG_SINCE": "2026-12-01T01:00:00Z", "NESTBOX_EXT_ARG_FOLDER": "web"}}
	if e != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the run: %+v\n%+v\nwant\n%+v", e, got, want)
	}
	if _, err := os.Stat(w.Layout.ExtensionData("notes")); err != nil {
		t.Errorf("its data folder is not there: %v", err)
	}
	look, e := ask(extension.RunArgs{Command: "look at", Dir: "/"})
	if e != nil || look.TimeoutMS != 30_000 || look.Rows() == nil || look.Rows().Rows != "found" || look.Rows().Columns[0].Field != "name" {
		t.Errorf("a query: %+v %+v", e, look)
	}
	if len(called) != 2 || !strings.Contains(called[0], "cse_1") {
		t.Errorf("told of the calls: %q", called)
	}
	for text, input := range map[string]string{
		"'nestbox notes add': missing <text>.":                         `{}`,
		"'nestbox notes add': there is no argument \"more\".":          `{"text": "x", "file": "y", "more": 1}`,
		"'nestbox notes add': option --folder: no folder named \"x\".": `{"text": "x", "file": "y", "folder": "x"}`,
	} {
		if _, e := ask(extension.RunArgs{Command: "add", Dir: "/", Input: json.RawMessage(input)}); e == nil || e.Code != api.CodeBadArgs || e.Message != text {
			t.Errorf("%s: %+v", input, e)
		}
	}
	for _, r := range w.Logs.Records() {
		for _, s := range []string{"hush-hush", "the-attic", "call Dana"} {
			if strings.Contains(fmt.Sprintf("%+v", r), s) {
				t.Errorf("%q is in the log: %+v", s, r)
			}
		}
	}
}

// What a program needs is looked for in the PATH of who starts it.
func TestARunLooksForItsNeedsInTheCallersPath(t *testing.T) {
	w := coretest.New(t, coretest.Options{}, extensions.New())
	put(t, w.Layout, "notes", extdir.Head("notes", "1.0.0", "b")+`, "needs": {"programs": ["only-here"]}`+query+`]}`, extension.Record{})
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "only-here"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if r := w.Call(coretest.Terminal(), false, extension.OpRun, extension.RunArgs{Extension: "notes", Command: "list"}.From("/", []string{"PATH=/usr/bin:" + bin}, w.Clock.Now(), nil)); !r.OK {
		t.Errorf("with it: %+v", r.Error)
	}
	const lacks = `notes cannot be used: needs the program "only-here", which is not in PATH`
	for text, c := range map[string]core.Caller{lacks: coretest.Terminal(), lacks + ".": coretest.ToolOf("web", "a")} {
		if r := w.Call(c, false, extension.OpRun, extension.RunArgs{Extension: "notes", Command: "list", Path: "/usr/bin"}); r.OK || r.Error.Message != text || r.Error.Code != extension.CodeUnusable {
			t.Errorf("%s: %+v", c.Class, r.Error)
		}
	}
}

// From the moment a command is about to move an extension's data until it is through
// none of its commands is run, also not by a warden that was started meanwhile; while a
// new version is only prepared they are.
func TestNoCommandRunsWhileTheExtensionIsChanged(t *testing.T) {
	w := newWorld(t)
	w.addActs(extension.Allowed{All: true})
	args := extension.RunArgs{Extension: "acts", Command: "look"}
	runs := func(when, code string) {
		t.Helper()
		_, e := w.run(coretest.Terminal(), true, args)
		got := ""
		if e != nil {
			got = e.Code
		}
		if got != code {
			t.Errorf("%s: %+v, want %q", when, e, code)
		}
	}
	hold := func(path string) func() {
		t.Helper()
		release, err := fsx.TryLock(path)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	stop := func() {
		t.Helper()
		if r := w.Call(coretest.Terminal(), true, extension.OpServiceStop, extension.ServiceArgs{Extension: "acts"}); !r.OK {
			t.Fatalf("the stop: %+v", r)
		}
	}
	own := hold(w.Layout.ExtensionLock("acts"))
	runs("while a new version is prepared", "")
	stop()
	runs("before the data is moved", extension.CodeChanging)
	all := hold(w.Layout.ExtensionsLock())
	w.Advance(time.Minute)
	runs("while the data is moved", extension.CodeChanging)
	w.Restart()
	runs("while it is moved, by another warden", extension.CodeChanging)
	all()
	own()
	runs("after an update that was cut off", "")
	stop()
	runs("after one cut off before it moved anything", "")
	w.Advance(time.Minute)
	own = hold(w.Layout.ExtensionLock("acts"))
	runs("while the next one prepares", "")
	stop()
	core.Extensions(w.c).Changed("acts")
	w.Settle()
	runs("once it is through", "")
	own()
	if err := extension.Remove(w.Layout, "acts"); err != nil {
		t.Fatal(err)
	}
	runs("while it is removed", api.CodeNotFound)
	args.Extension = "nope"
	runs("one that is not installed", api.CodeNotFound)
}

// What is no UTF-8 reaches the program as it was given.
func TestARunKeepsTheBytesItWasGiven(t *testing.T) {
	w := newWorld(t)
	put(t, w.Layout, "notes", extdir.Head("notes", "1.0.0", "b")+`, "commands": [{"name": "show", "kind": "query", "brief": "s", "run": ["sh"], "args": [{"name": "file", "type": "path", "brief": "f"}]}]}`, extension.Record{})
	a := extension.RunArgs{Extension: "notes", Command: "show"}.Given(nil, []string{"caf\xe9.txt"}).From("/w\xe9", nil, w.Clock.Now(), nil)
	r, e := w.run(coretest.Terminal(), true, a)
	p := r.Start(nil)
	if e != nil || p.Dir != "/w\xe9" || p.Args[len(p.Args)-1] != "/w\xe9/caf\xe9.txt" || p.Variables["NESTBOX_EXT_ARG_FILE"] != "/w\xe9/caf\xe9.txt" {
		t.Errorf("%+v: %+v", e, p)
	}
}
