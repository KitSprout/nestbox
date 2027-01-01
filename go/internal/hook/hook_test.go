package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

const stopInput = `{"session_id":"sess-1","hook_event_name":"Stop","transcript_path":"/x/t.jsonl"}`

type run struct {
	code   int
	stdout string
}

func runHook(t *testing.T, lay layout.Layout, clk *clocktest.Fake, event, input string) run {
	t.Helper()
	var out bytes.Buffer
	o := Options{Layout: lay, Clock: clk, Stdin: strings.NewReader(input), Stdout: &out, PID: os.Getpid()}
	code := Run(context.Background(), event, o)
	return run{code, out.String()}
}

// runWithWarden runs the hook while the test turns the warden's loop, which
// answers every request but the signal (acknowledged when queued).
func runWithWarden(t *testing.T, h *coretest.Harness, event, input string) run {
	t.Helper()
	done := make(chan run, 1)
	go func() { done <- runHook(t, h.Layout, h.Clock, event, input) }()
	for i := 0; ; i++ {
		h.W.RunPending()
		select {
		case r := <-done:
			h.Settle()
			return r
		default:
		}
		if i > 10_000_000 {
			t.Fatal("the hook did not end")
		}
		runtime.Gosched()
	}
}

func traces(t *testing.T, lay layout.Layout, day time.Time) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(lay.HookTrace(day))
	if err != nil {
		t.Fatalf("trace: %v", err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("trace line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func spooled(t *testing.T, lay layout.Layout) []Spooled {
	t.Helper()
	ents, err := os.ReadDir(lay.Spool())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []Spooled
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(lay.Spool(), e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var s Spooled
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatalf("spool file %s: %v", e.Name(), err)
		}
		out = append(out, s)
	}
	return out
}

func TestWithNoWardenTheSignalIsSpooledAndTheSessionGoesOn(t *testing.T) {
	lay := coretest.TempLayout(t)
	clk := clocktest.New(t0)
	r := runHook(t, lay, clk, "Stop", stopInput)
	if r.code != 0 || r.stdout != "" {
		t.Fatalf("exit %d, stdout %q; want 0 and nothing", r.code, r.stdout)
	}
	sp := spooled(t, lay)
	if len(sp) != 1 {
		t.Fatalf("%d spool files, want 1", len(sp))
	}
	s := sp[0]
	if s.V != 1 || s.Event != "Stop" || s.PV != api.PluginProtocol || !logx.ValidCID(s.ID) ||
		s.LocalSession != "sess-1" || string(s.Payload) != stopInput || !s.T.Equal(t0) || s.PID != os.Getpid() {
		t.Fatalf("spooled %+v", s)
	}
	tr := traces(t, lay, t0)
	if len(tr) != 1 || tr[0]["outcome"] != logx.Spooled || tr[0]["event"] != "Stop" || tr[0]["session"] != "sess-1" ||
		tr[0]["cid"] != s.ID || tr[0]["input_bytes"] != float64(len(stopInput)) || tr[0]["pv"] != float64(api.PluginProtocol) {
		t.Fatalf("trace %v", tr)
	}
	if strings.Contains(fileText(t, lay.HookTrace(t0)), "transcript_path") {
		t.Fatal("the hook input reached the trace")
	}
}

func fileText(t *testing.T, path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEachSpooledSignalHasItsOwnFile(t *testing.T) {
	lay := coretest.TempLayout(t)
	clk := clocktest.New(t0)
	for i := 0; i < 3; i++ {
		runHook(t, lay, clk, "PreToolUse", `{"session_id":"s","tool_name":"Bash"}`)
	}
	sp := spooled(t, lay)
	if len(sp) != 3 || sp[0].ID == sp[1].ID || sp[1].ID == sp[2].ID {
		t.Fatalf("spooled %+v", sp)
	}
}

// hookChain puts the test process into the warden's fake process table as
// the hook program of a session under the service of pid service, run by
// the plugin's one-line shell.
func hookChainB(b *testing.B, h *coretest.Harness) {
	b.Helper()
	hookChainTB(b, h, h.Keeper.Services()[1].PID, "Stop")
}

func hookChain(t *testing.T, h *coretest.Harness, service int, event string) {
	t.Helper()
	hookChainTB(t, h, service, event)
}

func hookChainTB(t testing.TB, h *coretest.Harness, service int, event string) {
	t.Helper()
	exe := filepath.Join(h.Layout.Data, "versions", "nestbox", "1.0.0", "nestbox")
	if err := os.MkdirAll(filepath.Dir(exe), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(h.Layout.Data, "versions", "claude", "2.1.350", "claude")
	uid := os.Getuid()
	h.Proc.Add(proc.Info{PID: os.Getpid(), PPID: 7000, UID: uid, Exe: exe, Args: []string{"nestbox", "hook", event}},
		proc.Info{PID: 7000, PPID: 7001, UID: uid, Exe: "/bin/sh", Args: []string{"/bin/sh", "-c", "x"}},
		proc.Info{PID: 7001, PPID: service, UID: uid, Exe: claude, Args: []string{"claude", "--session-id", "cse_1"}},
		proc.Info{PID: service, PPID: 1, UID: uid, Exe: claude, Args: []string{"claude", "remote-control"}})
}

func TestWithAWardenTheSignalReachesItsSubscribers(t *testing.T) {
	sigs := coretest.NewSignalLog("Stop")
	h := coretest.New(t, coretest.Options{Socket: true, Folders: []string{"web"}}, sigs, coretest.Launcher("/c/claude"))
	hookChain(t, h, h.Keeper.Services()[1].PID, "Stop")
	r := runWithWarden(t, h, "Stop", stopInput)
	if r.code != 0 || r.stdout != "" {
		t.Fatalf("exit %d, stdout %q", r.code, r.stdout)
	}
	h.Settle()
	got := sigs.Got()
	if len(got) != 1 || got[0].Event != "Stop" || got[0].Folder != "web" || got[0].Session != "cse_1" ||
		string(got[0].Payload) != stopInput {
		t.Fatalf("signals %+v", got)
	}
	tr := traces(t, h.Layout, h.Clock.Now())
	if len(tr) != 1 || tr[0]["outcome"] != logx.Sent || tr[0]["cid"] != got[0].CID {
		t.Fatalf("trace %v, signal cid %s", tr, got[0].CID)
	}
	if sp := spooled(t, h.Layout); len(sp) != 0 {
		t.Fatalf("spooled %+v beside a sent signal", sp)
	}
}

func TestARefusedSignalIsNotSpooled(t *testing.T) {
	// The test process is not in the warden's process table: not a hook.
	h := coretest.New(t, coretest.Options{Socket: true, Folders: []string{"web"}})
	r := runWithWarden(t, h, "Stop", stopInput)
	if r.code != 0 {
		t.Fatalf("exit %d", r.code)
	}
	if sp := spooled(t, h.Layout); len(sp) != 0 {
		t.Fatalf("a refused signal was spooled: %+v", sp)
	}
	tr := traces(t, h.Layout, h.Clock.Now())
	if len(tr) != 1 || tr[0]["outcome"] != logx.Refused || tr[0]["code"] != api.CodeNotAllowed {
		t.Fatalf("trace %v", tr)
	}
}

// fakeWarden answers each request on the layout's socket with answer.
func fakeWarden(t *testing.T, lay layout.Layout, answer func(api.Request) (api.Response, bool)) <-chan api.Request {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(lay.Socket()), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", lay.Socket())
	if err != nil {
		t.Fatal(err)
	}
	reqs := make(chan api.Request, 16)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				for {
					var req api.Request
					if api.ReadMessage(c, &req) != nil {
						return
					}
					reqs <- req
					resp, ok := answer(req)
					if !ok {
						io.Copy(io.Discard, c) // never answers
						return
					}
					api.WriteMessage(c, resp)
				}
			}()
		}
	}()
	return reqs
}

func failWith(code string) func(api.Request) (api.Response, bool) {
	return func(api.Request) (api.Response, bool) {
		return api.Fail(&api.Error{Code: code, Message: "x", Exit: 1}), true
	}
}

func TestAWardenThatIsStartingGetsTheSignalLater(t *testing.T) {
	lay := coretest.TempLayout(t)
	reqs := fakeWarden(t, lay, failWith(api.CodeStarting))
	r := runHook(t, lay, clocktest.New(t0), "Stop", stopInput)
	if r.code != 0 {
		t.Fatalf("exit %d", r.code)
	}
	req := <-reqs
	if req.Op != OpSignal || req.PV != api.PluginProtocol || !logx.ValidCID(req.CID) {
		t.Fatalf("request %+v", req)
	}
	var a signalArgs
	if err := req.DecodeArgs(&a); err != nil || a.Event != "Stop" || a.ID != req.CID || !a.T.Equal(t0) || string(a.Payload) != stopInput {
		t.Fatalf("arguments %+v, %v", a, err)
	}
	sp := spooled(t, lay)
	if len(sp) != 1 || sp[0].ID != req.CID {
		t.Fatalf("spooled %+v", sp)
	}
	if tr := traces(t, lay, t0); tr[0]["outcome"] != logx.Spooled || tr[0]["code"] != api.CodeStarting {
		t.Fatalf("trace %v", tr)
	}
}

func TestAWardenThatDoesNotReadItsDatabaseGetsTheSignalLater(t *testing.T) {
	for _, code := range []string{"database_newer", "database_older", "data_too_old", "copies_unreadable"} {
		lay := coretest.TempLayout(t)
		fakeWarden(t, lay, failWith(code))
		if r := runHook(t, lay, clocktest.New(t0), "Stop", stopInput); r.code != 0 {
			t.Fatalf("%s: exit %d", code, r.code)
		}
		if sp := spooled(t, lay); len(sp) != 1 {
			t.Fatalf("%s: spooled %+v", code, sp)
		}
	}
}

func TestAWardenThatDoesNotAnswerInTimeGetsTheSignalSpooled(t *testing.T) {
	lay := coretest.TempLayout(t)
	reqs := fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return api.Response{}, false })
	clk := clocktest.New(t0)
	done := make(chan run, 1)
	go func() { done <- runHook(t, lay, clk, "Stop", stopInput) }()
	<-reqs
	clk.Advance(callBudget(Deadline("Stop")))
	r := <-done
	if r.code != 0 {
		t.Fatalf("exit %d", r.code)
	}
	if sp := spooled(t, lay); len(sp) != 1 {
		t.Fatalf("spooled %+v", sp)
	}
	if tr := traces(t, lay, clk.Now()); tr[0]["code"] != codeNoAnswer {
		t.Fatalf("trace %v", tr)
	}
}

func TestPastItsOwnDeadlineTheHookExitsOne(t *testing.T) {
	lay := coretest.TempLayout(t)
	clk := clocktest.New(t0)
	pr, pw := io.Pipe() // standard input that never ends
	defer pw.Close()
	done := make(chan int, 1)
	go func() {
		done <- Run(context.Background(), "Stop", Options{Layout: lay, Clock: clk, Stdin: pr, Stdout: io.Discard,
			PID: 1})
	}()
	clk.BlockUntil(1)
	clk.Advance(Deadline("Stop"))
	if code := <-done; code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if Deadline("Stop") >= api.HookTimeout || Deadline("SessionStart") >= api.HookTimeoutSessionStart {
		t.Fatal("the hook's own deadline is not below Claude Code's limit")
	}
}

func TestASpoolThatCannotBeWrittenFailsTheRunWithStatusOne(t *testing.T) {
	lay := coretest.TempLayout(t)
	if err := os.MkdirAll(filepath.Dir(lay.Spool()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lay.Spool(), nil, 0o600); err != nil { // a file where the folder belongs
		t.Fatal(err)
	}
	r := runHook(t, lay, clocktest.New(t0), "Stop", stopInput)
	if r.code != 1 || r.stdout != "" {
		t.Fatalf("exit %d, stdout %q; want 1", r.code, r.stdout)
	}
	if tr := traces(t, lay, t0); tr[0]["outcome"] != logx.Failed || tr[0]["code"] != codeSpoolFailed {
		t.Fatalf("trace %v", tr)
	}
}

func TestAFullSpoolDropsTheSignal(t *testing.T) {
	lay := coretest.TempLayout(t)
	sp := Spooled{V: spoolFormat, Event: "Stop"}
	for _, id := range []string{"a", "b"} {
		sp.ID = id
		if c := spool(lay, sp, 2); c != "" {
			t.Fatalf("spool %s: %s", id, c)
		}
	}
	sp.ID = "c"
	if c := spool(lay, sp, 2); c != codeSpoolFull {
		t.Fatalf("a third signal over a limit of two: %q", c)
	}
	if n := len(spooled(t, lay)); n != 2 {
		t.Fatalf("%d spool files", n)
	}
}

func TestATraceThatCannotBeWrittenDoesNotStopTheHook(t *testing.T) {
	lay := coretest.TempLayout(t)
	if err := os.MkdirAll(lay.Logs(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lay.HookLogs(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := runHook(t, lay, clocktest.New(t0), "Stop", stopInput); r.code != 0 {
		t.Fatalf("exit %d", r.code)
	}
	if sp := spooled(t, lay); len(sp) != 1 {
		t.Fatalf("spooled %+v", sp)
	}
}

func TestInputThatIsNotJSONIsSentWithoutPayload(t *testing.T) {
	lay := coretest.TempLayout(t)
	reqs := fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return api.Response{V: 1, OK: true}, true })
	if r := runHook(t, lay, clocktest.New(t0), "Stop", "not json"); r.code != 0 {
		t.Fatalf("exit %d", r.code)
	}
	var a signalArgs
	(<-reqs).DecodeArgs(&a)
	if a.Payload != nil || a.Event != "Stop" {
		t.Fatalf("arguments %+v", a)
	}
	if tr := traces(t, lay, t0); tr[0]["outcome"] != logx.Sent || tr[0]["code"] != codeInputInvalid {
		t.Fatalf("trace %v", tr)
	}
}

func TestInputTooLargeIsSentWithoutPayload(t *testing.T) {
	lay := coretest.TempLayout(t)
	reqs := fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return api.Response{V: 1, OK: true}, true })
	big := `{"session_id":"s","x":"` + strings.Repeat("a", maxInput) + `"}`
	if r := runHook(t, lay, clocktest.New(t0), "PreToolUse", big); r.code != 0 {
		t.Fatalf("exit %d", r.code)
	}
	var a signalArgs
	(<-reqs).DecodeArgs(&a)
	if a.Payload != nil {
		t.Fatal("an oversized input was sent")
	}
	if tr := traces(t, lay, t0); tr[0]["code"] != codeInputTooLarge || tr[0]["input_bytes"] != float64(len(big)) {
		t.Fatalf("trace %v", tr)
	}
}

func TestSessionStartBringsTheWardensTextAndTitle(t *testing.T) {
	lay := coretest.TempLayout(t)
	long := strings.Repeat("e", api.TurnTextMax+100)
	reqs := fakeWarden(t, lay, func(req api.Request) (api.Response, bool) {
		if req.Op == OpSessionStartText {
			r, _ := api.Reply(textReply{Context: long, Title: "box/web 1"})
			return r, true
		}
		return api.Response{V: 1, OK: true}, true
	})
	r := runHook(t, lay, clocktest.New(t0), "SessionStart", `{"session_id":"s","source":"startup"}`)
	if r.code != 0 {
		t.Fatalf("exit %d", r.code)
	}
	if (<-reqs).Op != OpSignal {
		t.Fatal("the signal was not sent first")
	}
	textReq := <-reqs
	if textReq.Op != OpSessionStartText || textReq.PV != api.PluginProtocol {
		t.Fatalf("text request %+v", textReq)
	}
	var out struct {
		Specific struct {
			Name    string `json:"hookEventName"`
			Context string `json:"additionalContext"`
			Title   string `json:"sessionTitle"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatalf("stdout %q: %v", r.stdout, err)
	}
	if out.Specific.Name != "SessionStart" || len([]rune(out.Specific.Context)) != api.TurnTextMax ||
		out.Specific.Title != "box/web 1" {
		t.Fatalf("output %+v", out.Specific)
	}
}

func TestATurnsStartAndAnAnswerAskForTheirText(t *testing.T) {
	for _, c := range []struct{ event, op, input string }{
		{"UserPromptSubmit", OpTurnText, `{"session_id":"s","prompt":"hi"}`},
		{"PostToolUse", OpAnswerText, `{"session_id":"s","tool_name":"AskUserQuestion","tool_response":{"answers":{"q":"Bring it in"}}}`},
	} {
		lay := coretest.TempLayout(t)
		reqs := fakeWarden(t, lay, func(req api.Request) (api.Response, bool) {
			if req.Op == c.op {
				r, _ := api.Reply(textReply{Context: "1 new message"})
				return r, true
			}
			return api.Response{V: 1, OK: true}, true
		})
		r := runHook(t, lay, clocktest.New(t0), c.event, c.input)
		if r.code != 0 || !strings.Contains(r.stdout, `"additionalContext":"1 new message"`) ||
			!strings.Contains(r.stdout, `"hookEventName":"`+c.event+`"`) {
			t.Fatalf("%s: exit %d, stdout %q", c.event, r.code, r.stdout)
		}
		var got []string
		for len(reqs) > 0 {
			got = append(got, (<-reqs).Op)
		}
		if want := []string{OpSignal, c.op, OpDelivered}; !slices.Equal(got, want) {
			t.Fatalf("%s: requests %v", c.event, got)
		}
	}
}

func TestAWardenWithoutTheTextOperationGivesNoText(t *testing.T) {
	sigs := coretest.NewSignalLog("SessionStart")
	h := coretest.New(t, coretest.Options{Socket: true, Folders: []string{"web"}}, sigs, coretest.Launcher("/c/claude"))
	hookChain(t, h, h.Keeper.Services()[1].PID, "SessionStart")
	r := runWithWarden(t, h, "SessionStart", `{"session_id":"s"}`)
	if r.code != 0 || r.stdout != "" {
		t.Fatalf("exit %d, stdout %q", r.code, r.stdout)
	}
}

func TestEventsWithoutTextGiveNoOutput(t *testing.T) {
	lay := coretest.TempLayout(t)
	reqs := fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return api.Response{V: 1, OK: true}, true })
	for _, ev := range []string{"Stop", "StopFailure", "Interrupt", "SubagentStart", "SubagentStop", "Notification",
		"PreToolUse", "ConfigChange", "SessionEnd"} {
		if r := runHook(t, lay, clocktest.New(t0), ev, `{"session_id":"s"}`); r.code != 0 || r.stdout != "" {
			t.Fatalf("%s: exit %d, stdout %q", ev, r.code, r.stdout)
		}
		if req := <-reqs; req.Op != OpSignal {
			t.Fatalf("%s sent %s", ev, req.Op)
		}
		select {
		case req := <-reqs:
			t.Fatalf("%s sent a second request %s", ev, req.Op)
		default:
		}
	}
}

// The warden runs the self-test every minute: a line for each passed one would
// bury the lines of the real events.
func TestTheSelfTestAnswersWithoutTheWardenAndLeavesNoTrace(t *testing.T) {
	lay := coretest.TempLayout(t)
	r := runHook(t, lay, clocktest.New(t0), SelfTestEvent, "")
	if r.code != 0 {
		t.Fatalf("exit %d", r.code)
	}
	var out struct {
		OK bool `json:"ok"`
		PV int  `json:"pv"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || !out.OK || out.PV != api.PluginProtocol {
		t.Fatalf("stdout %q", r.stdout)
	}
	if sp := spooled(t, lay); len(sp) != 0 {
		t.Fatal("the self-test spooled a signal")
	}
	if _, err := os.Stat(lay.HookTrace(t0)); !os.IsNotExist(err) {
		t.Fatalf("a passed self-test left a trace file (%v)", err)
	}
}

func TestAPanicInTheSelfTestIsTraced(t *testing.T) {
	lay := coretest.TempLayout(t)
	code := Run(context.Background(), SelfTestEvent, Options{Layout: lay, Clock: clocktest.New(t0), Stdout: panicWriter{}})
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if tr := traces(t, lay, t0); len(tr) != 1 || tr[0]["code"] != codePanic || tr[0]["event"] != SelfTestEvent {
		t.Fatalf("trace %v", tr)
	}
}

func TestAPanicInsideTheHookExitsOne(t *testing.T) {
	lay := coretest.TempLayout(t)
	code := Run(context.Background(), "Stop", Options{Layout: lay, Clock: clocktest.New(t0), Stdin: panicReader{},
		Stdout: io.Discard})
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
}

type panicReader struct{}

func (panicReader) Read([]byte) (int, error) { panic("boom") }

type panicWriter struct{}

func (panicWriter) Write([]byte) (int, error) { panic("boom") }

func TestAfterWritingATurnsTextTheHookReportsItDeliveredAndWithoutTextItDoesNot(t *testing.T) {
	for _, c := range []struct{ text, shown, out, want string }{
		{"1 new message", "", `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"1 new message"}}`, OpSignal + "," + OpTurnText + "," + OpDelivered},
		{"for Claude", "for the user\nand more", `{"systemMessage":"for the user\nand more","hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"for Claude"}}`,
			OpSignal + "," + OpTurnText + "," + OpDelivered},
		{"", "for the user", `{"systemMessage":"for the user","hookSpecificOutput":{"hookEventName":"UserPromptSubmit"}}`, OpSignal + "," + OpTurnText + "," + OpDelivered},
		{"", "", "", OpSignal + "," + OpTurnText},
	} {
		lay := coretest.TempLayout(t)
		text := c.text
		reqs := fakeWarden(t, lay, func(req api.Request) (api.Response, bool) {
			if req.Op == OpTurnText {
				r, _ := api.Reply(textReply{Context: text, Shown: c.shown})
				return r, true
			}
			return api.Response{V: 1, OK: true}, true
		})
		r := runHook(t, lay, clocktest.New(t0), "UserPromptSubmit", `{"session_id":"s","prompt":"hi"}`)
		if strings.TrimSpace(r.stdout) != c.out {
			t.Errorf("text %q, shown %q: written %s", c.text, c.shown, r.stdout)
		}
		var got []string
		for len(reqs) > 0 {
			got = append(got, (<-reqs).Op)
		}
		if r.code != 0 || strings.Join(got, ",") != c.want {
			t.Fatalf("text %q: exit %d, requests %v", c.text, r.code, got)
		}
	}
}

// A spooled signal names the starts of its ancestors, so that the service is known again
// after the host's clock was set.
func TestASpooledSignalNamesTheStartsOfItsAncestors(t *testing.T) {
	procs := coretest.NewFakeProc()
	procs.Add(proc.Info{PID: 9, PPID: 8, Run: "boot-b:300"}, proc.Info{PID: 8, PPID: 7, Run: "boot-b:200"},
		proc.Info{PID: 7, PPID: 0, Run: "boot-b:100"})
	b, err := json.Marshal(ancestors(procs, 9))
	if err != nil || !strings.Contains(string(b), `"run":"boot-b:200"`) || !strings.Contains(string(b), `"run":"boot-b:100"`) {
		t.Errorf("%s, %v", b, err)
	}
}

// It records as far up as the warden looks for a session above a hook and the service
// above that, and which of them are Claude Code. The version before reads it as its own.
func TestASpooledSignalNamesTheClaudeCodeAboveIt(t *testing.T) {
	procs := coretest.NewFakeProc()
	claude := func(pid, ppid int) proc.Info {
		return proc.Info{PID: pid, PPID: ppid, Exe: "/c/claude", Args: []string{"claude"}}
	}
	shell := func(pid, ppid int) proc.Info {
		return proc.Info{PID: pid, PPID: ppid, Exe: "/bin/sh", Args: []string{"sh"}}
	}
	procs.Add(shell(9, 8), shell(8, 7), shell(7, 6), claude(6, 5), claude(5, 4), shell(4, 0))
	b, err := json.Marshal(Spooled{V: spoolFormat, Ancestors: ancestors(procs, 9)})
	if err != nil {
		t.Fatal(err)
	}
	var before struct {
		V         int
		Ancestors []struct {
			PID, PPID int
			Start     time.Time
			Run       string
			BackendID string `json:"backend_id"`
		}
	}
	var now Spooled
	if err := errors.Join(json.Unmarshal(b, &before), json.Unmarshal(b, &now)); err != nil {
		t.Fatal(err)
	}
	var got []string
	for i, a := range now.Ancestors {
		got = append(got, fmt.Sprint(a.PID, a.Claude))
		if before.Ancestors[i].PID != a.PID || before.Ancestors[i].PPID != a.PPID {
			t.Errorf("read by the version before: %+v", before)
		}
	}
	if s := strings.Join(got, ", "); s != "8 false, 7 false, 6 true, 5 true" || before.V != 1 {
		t.Errorf("%s: %s", s, b)
	}
	// Nothing above the parent of the nearest one: the version before would go on from there
	// to the session that started it.
	procs.Add(shell(4, 3), claude(3, 2), claude(2, 1), claude(1, 0))
	procs.Add(shell(20, 19), shell(19, 3))
	if a := ancestors(procs, 20); len(a) != 3 || a[2].PID != 2 {
		t.Errorf("recorded: %+v", a)
	}
}
