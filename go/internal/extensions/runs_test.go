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
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
)

// handTool is the tool process of a session opened by hand, handCommand a command that
// one runs, while the session is in dir, and runIn a command that a session of
// folder's service runs.
func handTool(dir string) core.Caller { return coretest.HandToolOf("pid:62", dir) }

func handCommand(dir string) core.Caller {
	c := coretest.Other()
	c.RunHand, c.Dir = "pid:62", dir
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
	everywhere, inWeb := extension.Allowed{All: true}, extension.Allowed{Folders: []string{"web"}}
	for _, c := range []struct {
		name            string
		caller          core.Caller
		tty             bool
		tick            extension.Allowed
		look, do, login string
	}{
		{"a person at a terminal", coretest.Terminal(), true, extension.Allowed{}, allowed, allowed, allowed},
		{"a script", coretest.Terminal(), false, everywhere, allowed, notAllowed, notAllowed},
		{"a tool in the folder ticked", coretest.ToolOf("web", "a"), false, inWeb, allowed, allowed, gone},
		{"a tool in another", coretest.ToolOf("docs", "a"), false, inWeb, allowed, notAllowed, gone},
		{"a tool where nothing is ticked", coretest.ToolOf("web", "a"), false, extension.Allowed{}, allowed, notAllowed, gone},
		{"a command of a session in the folder ticked", runIn("web"), true, inWeb, allowed, allowed, notAllowed},
		{"one of a session in another", runIn("docs"), true, inWeb, allowed, notAllowed, notAllowed},
		{"one of the entry", runIn(core.EntryFolder), false, everywhere, allowed, allowed, notAllowed},
		{"a command of a session nobody knows", coretest.Other(), true, everywhere, allowed, notAllowed, notAllowed},
		{"a tool of one opened by hand in the folder", handTool("/x/web/sub"), false, inWeb, allowed, allowed, gone},
		{"its command", handCommand("/x/web/sub"), true, inWeb, allowed, allowed, notAllowed},
		{"the former tick of one opened by hand", handCommand("/x/web"), false, extension.Allowed{}, allowed, notAllowed, notAllowed},
		{"a tool of one opened by hand elsewhere", handTool("/x"), false, everywhere, allowed, scope, gone},
		{"its command there", handCommand("/x"), true, everywhere, allowed, scope, notAllowed},
		{"a tool of one whose folder could not be read", handTool(""), false, everywhere, allowed, scope, gone},
		{"its command", handCommand(""), true, everywhere, allowed, scope, notAllowed},
	} {
		w := newWorld(t)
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

// The tool process of a session opened by hand stays where the session was opened: its
// program runs where the session is now, and the refusal says when that is not known. A
// command has a folder of its own.
func TestTheProgramOfASessionOpenedByHandRunsWhereTheSessionIs(t *testing.T) {
	w := newWorld(t)
	w.addActs(extension.Allowed{All: true})
	for _, c := range []struct {
		name   string
		caller core.Caller
		dir    extension.Text
	}{
		{"its tool", handTool("/x/web/sub"), "/x/web/sub"},
		{"its tool, the folder not read", handTool(""), "/opened"},
		{"its command", handCommand("/x/web/sub"), "/opened"},
		{"a service's tool", coretest.ToolOf("web", "a"), "/opened"},
	} {
		r, e := w.run(c.caller, false, extension.RunArgs{Extension: "acts", Command: "look", Dir: "/opened"})
		if e != nil || r.Dir != c.dir {
			t.Errorf("%s: in %q, want %q (%+v)", c.name, r.Dir, c.dir, e)
		}
	}
	for dir, want := range map[string]string{"": "could not read which folder", "/elsewhere": "opened outside the folders"} {
		for _, c := range []core.Caller{handTool(dir), handCommand(dir)} {
			if _, e := w.run(c, false, extension.RunArgs{Extension: "acts", Command: "do", Dir: "/"}); e == nil || !strings.Contains(e.Message, want) {
				t.Errorf("in %q: %+v, want %q", dir, e, want)
			}
		}
	}
}

// While the warden does not know the services yet it says so, for an action of a
// session alone: a query asks for no folder.
func TestAnActionWaitsUntilTheServicesAreKnown(t *testing.T) {
	w := newWorld(t)
	w.addActs(extension.Allowed{All: true})
	c := handCommand("")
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

// From the moment the extension's data is to be moved until it is through a command
// waits for that, some seconds at most; also with a warden that was started meanwhile.
func TestACommandWaitsWhileTheExtensionsDataIsMoved(t *testing.T) {
	w := newWorld(t)
	w.addActs(extension.Allowed{All: true})
	args := extension.RunArgs{Extension: "acts", Command: "look"}
	ask := func() *api.Response {
		t.Helper()
		req, err := api.NewRequest(extension.OpRun, "", args)
		if err != nil {
			t.Fatal(err)
		}
		req.TTY = true
		got := new(*api.Response)
		w.W.Request(coretest.Terminal(), req, func(r api.Response) { *got = &r })
		w.Settle()
		if *got != nil {
			t.Fatalf("answered at once: %+v", (*got).Error)
		}
		w.Advance(4 * time.Second)
		return *got
	}
	w.rests("acts")
	if r := ask(); r != nil {
		t.Fatalf("while it is moved: %+v", r.Error)
	}
	// Once it is through the command that waits runs.
	req, _ := api.NewRequest(extension.OpRun, "", args)
	req.TTY = true
	var late *api.Response
	w.W.Request(coretest.Terminal(), req, func(r api.Response) { late = &r })
	w.Settle()
	core.Extensions(w.c).Changed("acts")
	w.Settle()
	if late == nil || !late.OK {
		t.Fatalf("after it: %+v", late)
	}
	// It is not waited for long.
	w.rests("acts")
	late = nil
	w.W.Request(coretest.Terminal(), req, func(r api.Response) { late = &r })
	w.Settle()
	w.Advance(6 * time.Second)
	if late == nil || late.OK || late.Error.Code != extension.CodeChanging || late.Error.Message != "acts is being changed; try again when that is done" {
		t.Fatalf("a move that takes long: %+v", late)
	}
	if err := coretest.RemoveExtension(w.Layout, "acts"); err != nil {
		t.Fatal(err)
	}
	core.Extensions(w.c).Changed("acts")
	w.Settle()
	for _, name := range []string{"acts", "nope"} {
		args.Extension = name
		if _, e := w.run(coretest.Terminal(), true, args); e == nil || e.Code != api.CodeNotFound {
			t.Errorf("%s: %+v", name, e)
		}
	}
}

// A run that began is known until its process ends, or until the tool process says so.
func TestWhatRunsOfAnExtensionIsKnown(t *testing.T) {
	w := newWorld(t)
	w.addActs(extension.Allowed{All: true})
	tool := coretest.ToolOf("web", "s")
	tool.PID = os.Getpid()
	first, second := logx.NewCID(time.Unix(1, 0)), logx.NewCID(time.Unix(2, 0))
	w.CID = first
	if _, e := w.run(tool, false, extension.RunArgs{Extension: "acts", Command: "look"}); e != nil {
		t.Fatal(e)
	}
	quiet := func() (done bool, why error) {
		w.mod.Quiet("acts", func(err error) { done, why = true, err })
		w.Settle()
		return done, why
	}
	if done, _ := quiet(); done {
		t.Fatal("it is not known")
	}
	other := tool
	other.PID++
	w.Call(other, false, extension.OpRunEnded, extension.RunEndedArgs{Extension: "acts", Run: first})
	if done, _ := quiet(); done {
		t.Fatal("another process ended it")
	}
	w.Call(tool, false, extension.OpRunEnded, extension.RunEndedArgs{Extension: "acts", Run: first})
	if done, why := quiet(); !done || why != nil {
		t.Fatalf("after its end: %v %v", done, why)
	}
	w.CID = second
	// One that does not end is named after a while, and one whose process is gone counts no more.
	if _, e := w.run(tool, false, extension.RunArgs{Extension: "acts", Command: "look"}); e != nil {
		t.Fatal(e)
	}
	var why error
	w.mod.Quiet("acts", func(err error) { why = err })
	w.Advance(time.Minute)
	if why == nil || why.Error() != "'nestbox acts look' still runs" {
		t.Errorf("%v", why)
	}
	gone := coretest.Terminal()
	gone.PID = 1 << 30 // above what any system gives out: the real processes are asked
	if _, e := w.run(gone, true, extension.RunArgs{Extension: "acts", Command: "look"}); e != nil {
		t.Fatal(e)
	}
	w.Call(tool, false, extension.OpRunEnded, extension.RunEndedArgs{Extension: "acts", Run: second})
	if done, why := quiet(); !done || why != nil {
		t.Errorf("one of a process that is gone: %v %v", done, why)
	}
	// The end of one that the tool process gave up can come before the run is noted.
	w.CID = logx.NewCID(time.Unix(3, 0))
	w.Call(tool, false, extension.OpRunEnded, extension.RunEndedArgs{Extension: "acts", Run: w.CID})
	if _, e := w.run(tool, false, extension.RunArgs{Extension: "acts", Command: "look"}); e != nil {
		t.Fatal(e)
	}
	if done, why := quiet(); !done || why != nil {
		t.Errorf("one whose end was told first: %v %v", done, why)
	}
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
