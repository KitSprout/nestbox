package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

var toolManifest = extdir.Head("demo", "1.0.0", "show things") + `, "commands": [
	{"name": "list", "kind": "query", "brief": "list things", "run": ["./demo.sh", "list"],
	 "flags": [{"name": "since", "brief": "from"}, {"name": "all", "type": "switch", "brief": "all"}],
	 "output": {"format": "tab", "columns": ["name", {"field": "size", "as": "bytes"}]}},
	{"name": "issue add", "kind": "action", "brief": "add one", "help": "Adds it.", "run": ["./demo.sh", "add"],
	 "args": [{"name": "n", "type": "number", "brief": "how many"}, {"name": "words", "brief": "text", "optional": true, "many": true}]},
	{"name": "where", "kind": "query", "brief": "where", "run": ["./demo.sh", "where"]},
	{"name": "hang", "kind": "query", "brief": "hang", "run": ["./demo.sh", "hang"]},
	{"name": "log in", "kind": "change", "brief": "log in", "run": ["./demo.sh"]},
	{"name": "watch", "kind": "query", "brief": "watch", "run": ["./demo.sh"], "stream": true}]}`

const toolScript = `#!/bin/sh
case $1 in
list) [ -z "$NESTBOX_EXT_ARG_ALL" ] || printf 'one\t12\n' ;;
add) shift 2; echo "$NESTBOX_EXT_CALLER of $NESTBOX_EXT_FOLDER, $NESTBOX_EXT_SESSION: $*"; [ "$1" != 9 ] || { echo "error: nine is too many" >&2; exit 1; } ;;
where) pwd -P ;;
hang) echo $$ >"$NESTBOX_EXT_DATA/up"; exec sleep 60 ;;
esac
`

func addDemo(t *testing.T, lay layout.Layout) {
	t.Helper()
	dir := filepath.Join(lay.Home, "demo")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{manifest.File: toolManifest, "demo.sh": toolScript} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := extension.Save(lay, "demo", extension.Record{Source: extension.Source{Kind: extension.FromFolder, Address: dir}}); err != nil {
		t.Fatal(err)
	}
}

// talk is a tool process whose input stays open, as a session's does.
type talk struct {
	t   *testing.T
	in  *io.PipeWriter
	out *bufio.Reader
	end chan struct{}
}

func startTalk(t *testing.T, lay layout.Layout, clk clock.Clock) *talk {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	k := &talk{t: t, in: inW, out: bufio.NewReader(outR), end: make(chan struct{})}
	go func() {
		Run(context.Background(), Env{Layout: lay, Role: RoleFolder, Version: "0.3.0", Clock: clk, Stdin: inR, Stdout: outW})
		outW.Close()
		close(k.end)
	}()
	t.Cleanup(func() { inW.Close(); go io.Copy(io.Discard, outR); <-k.end })
	return k
}

func (k *talk) say(line string) {
	k.t.Helper()
	if _, err := io.WriteString(k.in, line+"\n"); err != nil {
		k.t.Fatal(err)
	}
}

func (k *talk) hear() map[string]any {
	k.t.Helper()
	l, err := k.out.ReadString('\n')
	var m map[string]any
	if err != nil || json.Unmarshal([]byte(l), &m) != nil {
		k.t.Fatalf("heard %q %v", l, err)
	}
	return m
}

func (k *talk) call(name, args string) (text string, isError bool) {
	k.t.Helper()
	k.say(callLine(7, name, args))
	res := k.hear()["result"].(map[string]any)
	return res["content"].([]any)[0].(map[string]any)["text"].(string), res["isError"].(bool)
}

func toolLayout(t *testing.T) layout.Layout {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "nbm") // a socket's path must stay short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	return layout.Layout{Home: home, Data: filepath.Join(home, "data")}
}

// napClock tells of each timer that a wait begins. The limit of a connection is
// none of them, so a test that moves the clock after one knows what waits.
type napClock struct {
	*clocktest.Fake
	naps chan time.Duration
}

func (c *napClock) NewTimer(d time.Duration) clock.Timer {
	tm := c.Fake.NewTimer(d)
	c.naps <- d
	return tm
}

// The warden holds the request for the list open and answers it once the list is
// another; the session is told then, and never asks at intervals.
func TestAnOpenSessionFollowsTheListTheWardenGives(t *testing.T) {
	lay := toolLayout(t)
	clk := &napClock{Fake: clocktest.New(t0), naps: make(chan time.Duration, 8)}
	next := make(chan extension.ToolsListReply, 1)
	give := func(mark string, names ...string) {
		r := extension.ToolsListReply{Mark: mark}
		for _, n := range names {
			r.Tools = append(r.Tools, decl.ListedTool{Name: n, InputSchema: json.RawMessage(`{}`)})
		}
		next <- r
	}
	asked := make(chan string, 4)
	ln := listWarden(t, lay, func(mark string) extension.ToolsListReply { asked <- mark; return <-next })
	give("m1", "status_show", "ext_demo_list")
	k := startTalk(t, lay, clk)
	k.say(listLine)
	if names := strings.Join(toolNames(t, k.hear()), " "); names != "status_show ext_demo_list" {
		t.Errorf("the first list: %s", names)
	}
	if first, second := <-asked, <-asked; first != "" || second != "m1" {
		t.Errorf("asked with the marks %q, %q", first, second)
	}
	give("m2", "status_show")
	if m := k.hear(); m["method"] != "notifications/tools/list_changed" {
		t.Fatalf("after the change: %v", m)
	}
	k.say(listLine)
	if names := strings.Join(toolNames(t, k.hear()), " "); names != "status_show" {
		t.Errorf("the list after the change: %s", names)
	}
	if mark := <-asked; mark != "m2" {
		t.Errorf("asked with the mark %q", mark)
	}
	// While the warden is away the last list stands, and it is asked again with its
	// mark once it is back.
	ln.Close()
	give("m2")
	for <-clk.naps != againFirst { // the wait before it asks again, not the one for the first list
	}
	k.say(listLine)
	if names := strings.Join(toolNames(t, k.hear()), " "); names != "status_show" {
		t.Errorf("the list without a warden: %s", names)
	}
	listWarden(t, lay, func(mark string) extension.ToolsListReply { asked <- mark; return <-next })
	give("m3", "status_show", "ext_demo_list")
	clk.Advance(againFirst)
	if m := k.hear(); m["method"] != "notifications/tools/list_changed" {
		t.Fatalf("once the warden is back: %v", m)
	}
	if mark := <-asked; mark != "m2" {
		t.Errorf("asked with the mark %q", mark)
	}
}

// A warden too busy to answer in time gives a list later: Claude Code has one by
// then, so it is told.
func TestAFirstListThatComesLateIsTold(t *testing.T) {
	lay := toolLayout(t)
	clk := clocktest.New(t0)
	next, asked := make(chan extension.ToolsListReply), make(chan string, 4)
	listWarden(t, lay, func(mark string) extension.ToolsListReply { asked <- mark; return <-next })
	k := startTalk(t, lay, clk)
	<-asked
	clk.BlockUntil(1)
	clk.Advance(firstListWait)
	k.say(listLine)
	if names := toolNames(t, k.hear()); len(names) != 0 {
		t.Errorf("before the first list: %v", names)
	}
	next <- extension.ToolsListReply{Mark: "m1", Tools: []decl.ListedTool{{Name: "status_show"}}}
	if m := k.hear(); m["method"] != "notifications/tools/list_changed" {
		t.Fatalf("after the late list: %v", m)
	}
}

// listWarden answers the requests for the list of tools alone.
func listWarden(t *testing.T, lay layout.Layout, list func(mark string) extension.ToolsListReply) net.Listener {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(lay.Socket()), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", lay.Socket())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var req api.Request
				var a extension.ToolsListArgs
				if api.ReadMessage(c, &req) != nil || req.Op != extension.OpToolsList || json.Unmarshal(req.Args, &a) != nil {
					return
				}
				r, _ := api.Reply(list(a.Mark))
				_ = api.WriteMessage(c, r)
			}()
		}
	}()
	return ln
}

func TestAToolOfAnExtensionThatWasRemovedSaysSo(t *testing.T) {
	lay := toolLayout(t)
	k := startTalk(t, lay, clocktest.New(t0))
	if text, isError := k.call("ext_demo_list", `{}`); !isError || !strings.Contains(text, "was removed or changed") {
		t.Errorf("a removed tool: %s", text)
	}
}

func TestAnActionRunsOnlyWhereTheUserLetIt(t *testing.T) {
	lay := toolLayout(t)
	addDemo(t, lay)
	k := startTalk(t, lay, clock.Real())

	// Without the warden nothing runs.
	const query = `{"all": true, "since": "3h"}`
	for tool, args := range map[string]string{"ext_demo_list": query, "ext_demo_issue_add": `{"n": 1}`} {
		if text, isError := k.call(tool, args); !isError || !strings.Contains(text, "warden is not running") {
			t.Errorf("%s without the warden: %s", tool, text)
		}
	}
	allowed := false
	got := fakeWarden(t, lay, func(api.Request) (api.Response, bool) {
		return ok(t, extension.CallerReply{Allowed: allowed, Folder: "web", Session: "studio/web/2"}), true
	})
	if text, isError := k.call("ext_demo_issue_add", `{"n": 1}`); !isError ||
		text != "'nestbox demo issue add' is not allowed for Claude here; run 'nestbox extensions set demo' in a terminal to allow it." {
		t.Errorf("an action not allowed: %s", text)
	}
	if text, isError := k.call("ext_demo_list", query); isError || text != `{"rows":[{"name":"one","size":12}],"schema":1}` {
		t.Errorf("a query, which needs no leave: %s", text)
	}
	allowed = true
	if text, isError := k.call("ext_demo_issue_add", `{"n": 15, "words": ["a b", "--x"]}`); isError ||
		text != `{"schema":1,"text":"session of web, studio/web/2: 15 a b --x\n"}` {
		t.Errorf("an action allowed: %s", text)
	}
	if reqs := got(); len(reqs) != 3 || reqs[0].Op != extension.OpCaller || string(reqs[0].Args) != `{"extension":"demo","command":"issue add"}` {
		t.Errorf("the warden was asked %+v", reqs)
	}
	for args, want := range map[string]string{`{"n": 9}`: "nine is too many", `{}`: "missing <n>", `{"n": "x"}`: "not a number",
		`{"n": 1, "more": 2}`: `no argument "more"`} {
		if text, isError := k.call("ext_demo_issue_add", args); !isError || !strings.Contains(text, want) {
			t.Errorf("%s: %s", args, text)
		}
	}
	if text, isError := k.call("ext_demo_log_in", `{}`); !isError || !strings.Contains(text, "no tool") {
		t.Errorf("a change as a tool: %s", text)
	}
}

// The tool process stays where a session was opened, the session does not.
func TestAnExtensionsProgramRunsInTheFolderASessionOpenedByHandIsInNow(t *testing.T) {
	lay := toolLayout(t)
	addDemo(t, lay)
	now, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := now
	fakeWarden(t, lay, func(api.Request) (api.Response, bool) {
		return ok(t, extension.CallerReply{Folder: "web", Dir: dir}), true
	})
	k := startTalk(t, lay, clock.Real())
	if text, isError := k.call("ext_demo_where", `{}`); isError || !strings.Contains(text, `"text":"`+now+`\n"`) {
		t.Errorf("by hand: %s, want %s", text, now)
	}
	dir = ""
	if text, isError := k.call("ext_demo_where", `{}`); isError || !strings.Contains(text, `"text":"`+here+`\n"`) {
		t.Errorf("in a service: %s, want %s", text, here)
	}
}

// A call Claude Code cancels, and one whose session has ended, does not leave
// its program running.
func TestACancelledCallEndsItsProgram(t *testing.T) {
	lay := toolLayout(t)
	addDemo(t, lay)
	fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return ok(t, extension.CallerReply{Folder: "web"}), true })
	k := startTalk(t, lay, clock.Real())
	k.say(callLine(5, "ext_demo_hang", `{}`))
	up := filepath.Join(lay.ExtensionData("demo"), "up")
	var pid int
	for range 7500 { // a host may hold a new file's first start for seconds
		if b, err := os.ReadFile(up); err == nil && strings.HasSuffix(string(b), "\n") {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			break
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 2*time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("the program did not start")
	}
	k.say(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":5}}`)
	// The cancel alone ends it: the server's input stays open meanwhile.
	ended := false
	for range 2500 {
		if ended = errors.Is(syscall.Kill(pid, 0), syscall.ESRCH); ended {
			break
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 2*time.Millisecond)
	}
	if !ended {
		t.Errorf("the program %d still runs after the cancel", pid)
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	k.in.Close() // Run returns only once the call has ended
	<-k.end
}

func TestAServerEndedByASignalEndsTheProgramsItRuns(t *testing.T) {
	lay := toolLayout(t)
	addDemo(t, lay)
	fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return ok(t, extension.CallerReply{Folder: "web"}), true })
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go io.Copy(io.Discard, outR)
	ctx, signalled := context.WithCancel(context.Background())
	end := make(chan struct{})
	go func() {
		Run(ctx, Env{Layout: lay, Role: RoleFolder, Version: "0.3.0", Clock: clock.Real(), Stdin: inR, Stdout: outW})
		close(end)
	}()
	t.Cleanup(func() { inW.Close(); outW.Close() })
	if _, err := io.WriteString(inW, callLine(5, "ext_demo_hang", `{}`)+"\n"); err != nil {
		t.Fatal(err)
	}
	up := filepath.Join(lay.ExtensionData("demo"), "up")
	var pid int
	for range 7500 { // a host may hold a new file's first start for seconds
		if b, err := os.ReadFile(up); err == nil && strings.HasSuffix(string(b), "\n") {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			break
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 2*time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("the program did not start")
	}
	signalled()
	<-end
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("the program %d still runs after the server ended: %v", pid, err)
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}
