package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func testDecls() []*decl.Decl {
	d := decl.New("sample")
	d.Op(decl.Op{Name: "get", Kind: decl.Query, Doc: "Read."},
		decl.Op{Name: "restart", Kind: decl.Action, Doc: "Restart."},
		decl.Op{Name: "set", Kind: decl.Change, Doc: "Change."},
		decl.Op{Name: "peek", Kind: decl.Query, Doc: "Peek."})
	d.Tool(
		decl.Tool{Name: "get_it", Description: "Show it.", Op: "get"},
		decl.Tool{Name: "restart_it", Description: "Restart it.", Op: "restart", Schema: json.RawMessage(`{"type":"object","properties":{"folder":{"type":"string"}}}`)},
		decl.Tool{Name: "set_it", Description: "Propose it.", Op: "set"},
		decl.Tool{Name: "peek_entry", Description: "Show the entry's.", Op: "peek", EntryOnly: true},
		decl.Tool{Name: "read_secret", Description: "Read one kept item.", Op: "get", Confirm: decl.Asks})
	return []*decl.Decl{d}
}

type run struct {
	out   []map[string]any
	code  int
	lay   layout.Layout
	trace []byte
}

// runMCP feeds the lines to the tool process and collects its replies.
func runMCP(t *testing.T, lay layout.Layout, role string, lines ...string) run {
	t.Helper()
	var out bytes.Buffer
	code := Run(context.Background(), Env{Decls: testDecls(), Layout: lay, Role: role, Version: "1.2.3",
		Clock: clocktest.New(t0), Stdin: strings.NewReader(strings.Join(lines, "\n") + "\n"), Stdout: &out, PID: 77})
	r := run{code: code, lay: lay}
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("reply %q: %v", l, err)
		}
		r.out = append(r.out, m)
	}
	r.trace, _ = os.ReadFile(lay.ToolTrace(t0))
	return r
}

func (r run) byID(t *testing.T, id float64) map[string]any {
	t.Helper()
	for _, m := range r.out {
		if m["id"] == id {
			return m
		}
	}
	t.Fatalf("no reply with id %v in %v", id, r.out)
	return nil
}

func toolNames(t *testing.T, m map[string]any) []string {
	t.Helper()
	var names []string
	for _, x := range m["result"].(map[string]any)["tools"].([]any) {
		names = append(names, x.(map[string]any)["name"].(string))
	}
	return names
}

func callLine(id int, name, args string) string {
	return `{"jsonrpc":"2.0","id":` + string(rune('0'+id)) + `,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
}

const (
	initLine = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`
	listLine = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
)

// fakeWarden serves the tool socket of lay, one reply function per
// connection, and returns the requests it read.
func fakeWarden(t *testing.T, lay layout.Layout, reply func(api.Request) (api.Response, bool)) func() []api.Request {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(lay.Socket()), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", lay.Socket())
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []api.Request
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var req api.Request
				if api.ReadMessage(c, &req) != nil || req.Op == extension.OpToolsList {
					return
				}
				mu.Lock()
				got = append(got, req)
				mu.Unlock()
				if resp, ok := reply(req); ok {
					_ = api.WriteMessage(c, resp)
				}
			}()
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return func() []api.Request { mu.Lock(); defer mu.Unlock(); return append([]api.Request(nil), got...) }
}

func ok(t *testing.T, data any) api.Response {
	t.Helper()
	r, err := api.Reply(data)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTheHandshakeAndListAnswerWithNoWardenAndExitZero(t *testing.T) {
	lay := coretest.TempLayout(t)
	r := runMCP(t, lay, RoleEntry, initLine, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, listLine,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`, `{"jsonrpc":"2.0","id":4,"method":"server/discover"}`)
	if r.code != 0 {
		t.Fatalf("exit %d", r.code)
	}
	res := r.byID(t, 1)["result"].(map[string]any)
	if res["protocolVersion"] != "2025-11-25" || res["serverInfo"].(map[string]any)["version"] != "1.2.3" {
		t.Errorf("initialize: %v", res)
	}
	if len(r.out) != 4 {
		t.Errorf("the notification was answered: %d replies", len(r.out))
	}
	if e := r.byID(t, 4)["error"].(map[string]any); e["code"] != float64(codeNoMethod) {
		t.Errorf("unknown method: %v", e)
	}
	if len(r.byID(t, 3)["result"].(map[string]any)) != 0 {
		t.Error("ping result not empty")
	}
}

// Claude Code probes a stdio server with server/discover before the
// handshake (seen in the 2.1.339 program file) and falls back to initialize
// when the probe is answered method not found: the tool process answers so
// and then takes the handshake.
func TestTheDiscoveryProbeBeforeTheHandshakeIsMethodNotFound(t *testing.T) {
	lay := coretest.TempLayout(t)
	r := runMCP(t, lay, RoleEntry, `{"jsonrpc":"2.0","id":0,"method":"server/discover"}`, initLine)
	if e, _ := r.byID(t, 0)["error"].(map[string]any); e == nil || e["code"] != float64(codeNoMethod) {
		t.Errorf("the probe: %v", r.byID(t, 0))
	}
	if res, _ := r.byID(t, 1)["result"].(map[string]any); res == nil || res["serverInfo"] == nil {
		t.Errorf("the handshake after the probe: %v", r.byID(t, 1))
	}
}

func TestTheEntryListsEveryToolAndAFolderNotTheEntryOnesOrTheChangeOnes(t *testing.T) {
	lay := coretest.TempLayout(t)
	entry := toolNames(t, runMCP(t, lay, RoleEntry, listLine).byID(t, 2))
	if strings.Join(entry, ",") != "get_it,restart_it,set_it,peek_entry,read_secret" {
		t.Errorf("entry: %v", entry)
	}
	for role, want := range map[string]string{RoleFolder: "get_it,restart_it,read_secret", RoleHand: "get_it,read_secret"} {
		if got := toolNames(t, runMCP(t, lay, role, listLine).byID(t, 2)); strings.Join(got, ",") != want {
			t.Errorf("role %q: %v", role, got)
		}
	}
}

func TestAToolListsItsSchemaAndTheMarkOfAnAlwaysAskedTool(t *testing.T) {
	lay := coretest.TempLayout(t)
	var by = map[string]map[string]any{}
	for _, x := range runMCP(t, lay, RoleEntry, listLine).byID(t, 2)["result"].(map[string]any)["tools"].([]any) {
		m := x.(map[string]any)
		by[m["name"].(string)] = m
	}
	if _, has := by["restart_it"]["inputSchema"].(map[string]any)["properties"].(map[string]any)["folder"]; !has {
		t.Errorf("declared schema lost: %v", by["restart_it"])
	}
	if by["get_it"]["inputSchema"].(map[string]any)["type"] != "object" {
		t.Errorf("default schema: %v", by["get_it"])
	}
	if by["read_secret"]["_meta"].(map[string]any)["anthropic/requiresUserInteraction"] != true {
		t.Errorf("mark missing: %v", by["read_secret"])
	}
	if _, has := by["get_it"]["_meta"]; has {
		t.Error("a plain tool is marked")
	}
}

func TestACallIsRelayedAsAToolCallAndItsReplyBecomesTheText(t *testing.T) {
	lay := coretest.TempLayout(t)
	reqs := fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return ok(t, map[string]string{"state": "idle"}), true })
	r := runMCP(t, lay, RoleFolder, callLine(5, "restart_it", `{"folder":"web"}`))
	res := r.byID(t, 5)["result"].(map[string]any)
	if res["isError"] != false {
		t.Fatalf("%v", res)
	}
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, `"state": "idle"`) || res["structuredContent"] != nil {
		t.Errorf("result: %v", res)
	}
	got := reqs()
	if len(got) != 1 || got[0].Op != "tool_call" || got[0].PV != api.PluginProtocol || got[0].CID == "" {
		t.Fatalf("request: %+v", got)
	}
	var a callArgs
	if err := got[0].DecodeArgs(&a); err != nil || a.Name != "restart_it" || string(a.Args) != `{"folder":"web"}` {
		t.Errorf("args: %+v %v", a, err)
	}
	if !strings.Contains(string(r.trace), `"tool":"restart_it"`) || !strings.Contains(string(r.trace), `"outcome":"sent"`) ||
		strings.Contains(string(r.trace), "web") {
		t.Errorf("trace: %s", r.trace)
	}
}

func TestATextReplyIsPassedOnAsItIs(t *testing.T) {
	lay := coretest.TempLayout(t)
	fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return ok(t, "all well"), true })
	res := runMCP(t, lay, RoleEntry, callLine(5, "get_it", `{}`)).byID(t, 5)["result"].(map[string]any)
	if res["content"].([]any)[0].(map[string]any)["text"] != "all well" || res["structuredContent"] != nil {
		t.Errorf("%v", res)
	}
}

func callText(t *testing.T, r run, id float64) (string, bool) {
	t.Helper()
	res := r.byID(t, id)["result"].(map[string]any)
	return res["content"].([]any)[0].(map[string]any)["text"].(string), res["isError"].(bool)
}

func TestACallWithNoWardenIsAnAnswerWithTheReasonAndTheProcessEndsZero(t *testing.T) {
	lay := coretest.TempLayout(t)
	r := runMCP(t, lay, RoleEntry, callLine(5, "get_it", `{}`))
	text, isErr := callText(t, r, 5)
	if !isErr || !strings.Contains(text, "not installed") || r.code != 0 {
		t.Errorf("%q %v exit %d", text, isErr, r.code)
	}
	if err := os.MkdirAll(lay.Data, 0o700); err != nil {
		t.Fatal(err)
	}
	text, isErr = callText(t, runMCP(t, lay, RoleEntry, callLine(5, "get_it", `{}`)), 5)
	if !isErr || !strings.Contains(text, "not running") {
		t.Errorf("%q", text)
	}
	if tr := string(runMCP(t, lay, RoleEntry, callLine(5, "get_it", `{}`)).trace); !strings.Contains(tr, `"code":"warden_down"`) {
		t.Errorf("trace: %s", tr)
	}
}

func TestAWardenThatRefusesOrIsStartingIsAnAnswerWithItsReason(t *testing.T) {
	cases := []struct {
		name string
		e    api.Error
		want []string
	}{
		{"starting", api.Error{Code: api.CodeStarting, Message: "starting"}, []string{"just started", "try again"}},
		{"refused", api.Error{Code: api.CodeNotAllowed, Message: "Not from here.", Where: "Use the entry."}, []string{"Not from here. Use the entry."}},
		{"newer", api.Error{Code: "database_newer", Message: "The database is newer."}, []string{"The database is newer."}},
		{"protocol", api.Error{Code: api.CodePluginProtocol, Message: "The plugin's protocol 9 is newer."}, []string{"protocol 9"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lay := coretest.TempLayout(t)
			fakeWarden(t, lay, func(api.Request) (api.Response, bool) { e := c.e; return api.Fail(&e), true })
			r := runMCP(t, lay, RoleFolder, callLine(5, "get_it", `{}`))
			text, isErr := callText(t, r, 5)
			if !isErr || r.code != 0 {
				t.Errorf("isError %v exit %d", isErr, r.code)
			}
			for _, w := range c.want {
				if !strings.Contains(text, w) {
					t.Errorf("%q lacks %q", text, w)
				}
			}
			if !strings.Contains(string(r.trace), `"code":"`+c.e.Code+`"`) {
				t.Errorf("trace: %s", r.trace)
			}
		})
	}
}

func TestAConnectionThatBreaksAfterTheRequestIsSaidToBeUncertain(t *testing.T) {
	lay := coretest.TempLayout(t)
	fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return api.Response{}, false })
	text, isErr := callText(t, runMCP(t, lay, RoleEntry, callLine(5, "restart_it", `{}`)), 5)
	if !isErr || !strings.Contains(text, "not certain whether it finished") {
		t.Errorf("%q", text)
	}
}

func TestABadMessageIsAnErrorReplyAndTheProcessGoesOn(t *testing.T) {
	lay := coretest.TempLayout(t)
	r := runMCP(t, lay, RoleEntry, `not json`, `[1]`, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{}}`, listLine)
	if len(r.out) != 4 || r.byID(t, 7)["error"].(map[string]any)["code"] != float64(codeInvalidParams) || r.byID(t, 2)["result"] == nil {
		t.Errorf("%v", r.out)
	}
}

func TestAnEndedContextEndsTheProcessWithZeroWhileACallWaits(t *testing.T) {
	var lay layout.Layout
	t.Run("run", func(t *testing.T) {
		lay = coretest.TempLayout(t)
		arrived := make(chan struct{}, 1)
		fakeWarden(t, lay, func(api.Request) (api.Response, bool) { arrived <- struct{}{}; select {} })
		pr, pw := ioPipe()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan int)
		var out bytes.Buffer
		go func() {
			done <- Run(ctx, Env{Decls: testDecls(), Layout: lay, Role: RoleEntry, Clock: clocktest.New(t0), Stdin: pr, Stdout: &out})
		}()
		pw.Write([]byte(callLine(5, "get_it", `{}`) + "\n"))
		<-arrived
		cancel()
		if code := <-done; code != 0 {
			t.Errorf("exit %d", code)
		}
		pw.Close()
		// Run returns at once when its context ends; the call that was waiting
		// unwinds on its own and writes its trace line a moment later. Wait for
		// that line, so that nothing is written once the temporary home is gone.
		waitForFile(t, lay.ToolTrace(t0))
	})
	if _, err := os.Stat(lay.ToolTrace(t0)); err == nil {
		t.Errorf("the temporary home was written to after its clean-up: %s", lay.ToolTrace(t0))
	}
}

// waitForFile yields until the file exists. A file that never comes ends
// with the test's own timeout.
func waitForFile(t *testing.T, path string) {
	t.Helper()
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		runtime.Gosched()
	}
}

func TestACallToTheRealWardenFromOutsideAServiceIsRefusedWithItsReason(t *testing.T) {
	h := coretest.New(t, coretest.Options{Socket: true, NoKeeper: true}, coretest.NewSample())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.W.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	decls := h.W.Declarations()
	var out bytes.Buffer
	Run(context.Background(), Env{Decls: decls, Layout: h.Layout, Role: RoleEntry, Clock: clocktest.New(t0),
		Stdin: strings.NewReader(listLine + "\n" + callLine(5, "whoami", `{}`) + "\n"), Stdout: &out})
	var names []string
	var call map[string]any
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		_ = json.Unmarshal([]byte(l), &m)
		switch m["id"] {
		case 2.0:
			names = toolNames(t, m)
		case 5.0:
			call = m
		}
	}
	if !contains(names, "changes_propose") || !contains(names, "changes_reject") {
		t.Errorf("the core's tools are not listed: %v", names)
	}
	res := call["result"].(map[string]any)
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	if res["isError"] != true || !strings.Contains(text, "Only the hook program and the tool process") {
		t.Errorf("%v", res)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
