package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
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
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

const toolManifest = `{"interface": 1, "name": "demo", "version": "1.0.0", "brief": "show things", "commands": [
	{"name": "list", "kind": "query", "brief": "list things", "run": ["./demo.sh", "list"],
	 "flags": [{"name": "since", "brief": "from"}, {"name": "all", "type": "switch", "brief": "all"}],
	 "output": {"format": "tab", "columns": ["name", {"field": "size", "as": "bytes"}]}},
	{"name": "issue add", "kind": "action", "brief": "add one", "help": "Adds it.", "run": ["./demo.sh", "add"],
	 "args": [{"name": "n", "type": "number", "brief": "how many"}, {"name": "words", "brief": "text", "optional": true, "many": true}]},
	{"name": "hang", "kind": "query", "brief": "hang", "run": ["./demo.sh", "hang"]},
	{"name": "log in", "kind": "change", "brief": "log in", "run": ["./demo.sh"]},
	{"name": "watch", "kind": "query", "brief": "watch", "run": ["./demo.sh"], "stream": true}]}`

const toolScript = `#!/bin/sh
case $1 in
list) [ -z "$NESTBOX_EXT_ARG_ALL" ] || printf 'one\t12\n' ;;
add) shift 2; echo "$NESTBOX_EXT_CALLER of $NESTBOX_EXT_FOLDER, $NESTBOX_EXT_SESSION: $*"; [ "$1" != 9 ] || { echo "error: nine is too many" >&2; exit 1; } ;;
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

func TestAnExtensionsCommandsAreToolsOfAnOpenSession(t *testing.T) {
	lay := toolLayout(t)
	clk := clocktest.New(t0)
	k := startTalk(t, lay, clk)
	k.say(listLine)
	if names := toolNames(t, k.hear()); len(names) != 0 {
		t.Errorf("tools before: %v", names)
	}
	addDemo(t, lay)
	clk.BlockUntil(1) // the watch's ticker
	clk.Advance(extensionsRecheck)
	if m := k.hear(); m["method"] != "notifications/tools/list_changed" {
		t.Fatalf("after the add: %v", m)
	}
	k.say(listLine)
	m := k.hear()
	if names := strings.Join(toolNames(t, m), " "); names != "ext_demo_list ext_demo_issue_add ext_demo_hang" {
		t.Errorf("tools after: %s", names)
	}
	b, _ := json.Marshal(m["result"].(map[string]any)["tools"].([]any)[1])
	if want := `{"description":"Add one (demo: show things). Adds it.","inputSchema":{"properties":{"n":{"description":"how many","type":"number"},` +
		`"words":{"description":"text","items":{"type":"string"},"type":"array"}},"required":["n"],"type":"object"},"name":"ext_demo_issue_add"}`; string(b) != want {
		t.Errorf("the tool is\n%s\nwant\n%s", b, want)
	}
	if err := extension.Remove(lay, "demo"); err != nil {
		t.Fatal(err)
	}
	clk.Advance(extensionsRecheck)
	if m := k.hear(); m["method"] != "notifications/tools/list_changed" {
		t.Fatalf("after the removal: %v", m)
	}
	if text, isError := k.call("ext_demo_list", `{}`); !isError || !strings.Contains(text, "was removed or changed") {
		t.Errorf("a removed tool: %s", text)
	}
}

func TestAnActionRunsOnlyWhereTheUserLetIt(t *testing.T) {
	lay := toolLayout(t)
	addDemo(t, lay)
	k := startTalk(t, lay, clock.Real())

	// Without the warden a query runs and an action does not.
	if text, isError := k.call("ext_demo_list", `{"all": true, "since": "3h"}`); isError || text != `{"rows":[{"name":"one","size":12}],"schema":1}` {
		t.Errorf("a query: %s", text)
	}
	if text, isError := k.call("ext_demo_issue_add", `{"n": 1}`); !isError || !strings.Contains(text, "warden is not running") {
		t.Errorf("an action without the warden: %s", text)
	}
	allowed := false
	got := fakeWarden(t, lay, func(api.Request) (api.Response, bool) {
		return ok(t, extension.CallerReply{Allowed: allowed, Folder: "web", Session: "studio/web/2"}), true
	})
	if text, isError := k.call("ext_demo_issue_add", `{"n": 1}`); !isError ||
		text != "'nestbox demo issue add' is not allowed for Claude here; run 'nestbox extensions set demo' in a terminal to allow it." {
		t.Errorf("an action not allowed: %s", text)
	}
	allowed = true
	if text, isError := k.call("ext_demo_issue_add", `{"n": 15, "words": ["a b", "--x"]}`); isError ||
		text != `{"schema":1,"text":"session of web, studio/web/2: 15 a b --x\n"}` {
		t.Errorf("an action allowed: %s", text)
	}
	if reqs := got(); len(reqs) != 2 || reqs[0].Op != extension.OpCaller || string(reqs[0].Args) != `{"extension":"demo","command":"issue add"}` {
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

// A call Claude Code cancels, and one whose session has ended, does not leave
// its program running.
func TestACancelledCallEndsItsProgram(t *testing.T) {
	lay := toolLayout(t)
	addDemo(t, lay)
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

func TestTheSendToolNamesTheExtensionsThatTakeMessages(t *testing.T) {
	x := func(name string, from extension.Allowed, kinds ...string) *extension.Installed {
		s := &extension.Sending{From: from}
		for _, k := range kinds {
			s.Subscribe = append(s.Subscribe, manifest.Take{Kind: k})
		}
		return &extension.Installed{Name: name, Manifest: &manifest.Manifest{Brief: "does " + name}, Record: extension.Record{Messages: s}}
	}
	all := extension.Allowed{All: true}
	list := []*extension.Installed{x("ci", all, manifest.TakesMessage), x("asks", all, manifest.TakesReply),
		x("closed", extension.Allowed{}, manifest.TakesMessage), x("chat", extension.Allowed{Folders: []string{"web"}}, manifest.TakesMessage),
		{Name: "broken"}}
	if got := receivers(list); got != " Extensions that take messages, as to: extension:ci (does ci); extension:chat (does chat)." {
		t.Errorf("receivers: %q", got)
	}
	if got := receivers(list[1:3]); got != "" || strings.Contains(receivers(list), "person:") {
		t.Errorf("none: %q", got)
	}
	// An inbox extension adds people, and names itself.
	relay := x("relay", all, manifest.TakesMessage, manifest.TakesReply)
	relay.Manifest.Inbox = &manifest.Inbox{Kinds: []string{manifest.KindPerson}}
	relay.Record.Messages.Inbox = relay.Manifest.Inbox
	if got := receivers([]*extension.Installed{relay}); !strings.Contains(got, "through the inbox extension relay, as to: person:<name>") ||
		!strings.Contains(got, "inbox_targets") || strings.Contains(got, "extension:relay") {
		t.Errorf("people: %q", got)
	}
}
