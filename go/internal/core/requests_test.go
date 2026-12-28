package core_test

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/socket"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/proc"
)

func TestAHookSignalReachesItsSubscribersWithTheHooksOwnEvent(t *testing.T) {
	var got []core.Signal
	m := &testModule{name: "sessions", start: func(c core.Core) error {
		c.On(core.OnSignal("Stop", core.Observe, func(s core.Signal) { got = append(got, s) }))
		return nil
	}}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	h.Signal("web", "cse_9", "Stop", map[string]string{"x": "y"})
	if len(got) != 1 || got[0].Folder != "web" || got[0].Session != "cse_9" || string(got[0].Payload) != `{"x":"y"}` {
		t.Fatalf("got %+v", got)
	}
	// The event of the hook's command line counts, not the arguments.
	r := h.Call(coretest.HookOf("web", "cse_9", "Stop"), false, coredecl.OpSignal, coredecl.SignalArgs{Event: "SessionEnd"})
	if !r.OK || len(got) != 2 {
		t.Fatalf("answer %+v, got %d", r, len(got))
	}
}

func TestASignalOfASessionOpenedByHandReachesOnlyItsOwnSubscribers(t *testing.T) {
	var served, hand []core.Signal
	m := &testModule{name: "sessions", start: func(c core.Core) error {
		c.On(core.OnSignal("Stop", core.Observe, func(s core.Signal) { served = append(served, s) }))
		c.On(core.OnHandSignal("Stop", core.Observe, func(s core.Signal) { hand = append(hand, s) }))
		return nil
	}}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	r := h.Call(coretest.HandHookOf("pid:62", "Stop"), false, coredecl.OpSignal, coredecl.SignalArgs{Payload: json.RawMessage(`{"cwd":"/w"}`)})
	if !r.OK || len(served) != 0 || len(hand) != 1 || hand[0].Session != "pid:62" || hand[0].Folder != "" {
		t.Fatalf("answer %+v, served %+v, hand %+v", r, served, hand)
	}
}

// The tool process of a session opened by hand in a listed folder calls as
// that folder's session; outside every listed folder it reads and queries
// only, and anything else is refused as out of scope with what to do.
func TestAToolCallOfASessionOpenedByHandIsPlacedByItsFolder(t *testing.T) {
	var seen []core.Caller
	m := &testModule{name: "sessions",
		declare: func(d *decl.Decl) {
			d.Op(decl.Op{Name: "status_look", Kind: decl.Query, Args: struct{}{}, Reply: struct{}{}, Doc: "Look."})
			d.Tool(decl.Tool{Name: "status_look", Op: "status_look", Alone: "it is a test", Group: "status", Description: "Look.", Schema: json.RawMessage(`{"type":"object"}`)})
		},
		start: func(c core.Core) error {
			c.Contribute(core.HandPlacer(func(session string) (string, string, bool) {
				switch session {
				case "pid:62":
					return "web", "local-1", false
				case "cse_7":
					return "", "", true
				}
				return "", "", false
			}))
			c.Handle("status_look", func(call *core.Call) { seen = append(seen, call.Caller); call.Reply(struct{}{}) })
			return nil
		}}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	tool := func(session, name string) api.Response {
		c := coretest.HandHookOf(session, "")
		return h.Call(c, false, coredecl.OpToolCall, coredecl.ToolCallArgs{Name: name, Args: json.RawMessage(`{}`)})
	}
	if r := tool("pid:62", "status_look"); !r.OK || seen[0].Class != decl.ToolProcess || seen[0].Folder != "web" || seen[0].Session != "local-1" {
		t.Fatalf("in a listed folder: %+v %+v", r, seen)
	}
	if r := tool("pid:63", "status_look"); !r.OK || seen[1].Class != decl.Other || seen[1].Folder != "" {
		t.Fatalf("a query outside: %+v %+v", r, seen)
	}
	r := tool("pid:63", coredecl.ToolCheckUpdate)
	if r.OK || r.Error.Code != core.CodeScope || r.Error.Exit != api.ExitNotAllowed || !strings.Contains(r.Error.Error(), "nestbox add") {
		t.Fatalf("an action outside: %+v", r)
	}
	// A service's session whose service is gone is told what it was told before.
	if r := tool("cse_7", coredecl.ToolCheckUpdate); r.OK || r.Error.Code != api.CodeNotAllowed {
		t.Fatalf("a service's session: %+v", r)
	}
	if ev := h.EventsOf("change_refused"); len(ev) != 0 {
		t.Fatalf("an action is no change: %+v", ev)
	}
	// Its other plugin requests stay refused.
	if r := h.Call(coretest.HandHookOf("pid:62", "Stop"), false, coredecl.OpUpdateNw, nil); r.OK {
		t.Fatalf("an action of its own: %+v", r)
	}
}

func TestPluginRequestsComeOnlyFromTheirOwnPrograms(t *testing.T) {
	h := coretest.New(t, coretest.Options{NoKeeper: true})
	cases := []struct {
		caller core.Caller
		op     string
	}{
		{coretest.Terminal(), coredecl.OpSignal},
		{coretest.Other(), coredecl.OpToolCall},
		{coretest.ToolOf("web", "c"), coredecl.OpSignal},
		{coretest.HookOf("web", "c", "Stop"), coredecl.OpToolCall},
	}
	for _, c := range cases {
		r := h.Call(c.caller, true, c.op, nil)
		if r.OK || r.Error.Code != api.CodeNotAllowed {
			t.Errorf("%s from %s: %+v", c.op, c.caller.Class, r)
		}
	}
	// A refused plugin request is logged once per operation and reason in
	// the interval.
	h.Call(coretest.Terminal(), true, coredecl.OpSignal, nil)
	// two operations, one reason: two lines for five refusals
	if n := len(h.Logs.Find("core", "core.refuse", "refused_caller", "")); n != 2 {
		t.Fatalf("%d refusal lines", n)
	}
}

func TestAPluginRequestOfAnUnservedProtocolIsRefused(t *testing.T) {
	h := coretest.New(t, coretest.Options{NoKeeper: true})
	req, _ := api.NewRequest(coredecl.OpSignal, "", coredecl.SignalArgs{Event: "Stop"})
	req.PV = api.PluginProtocol + 1
	var got api.Response
	h.W.Request(coretest.HookOf("web", "c", "Stop"), req, func(r api.Response) { got = r })
	h.Settle()
	// A signal is acknowledged when queued; the refusal is the loop's log.
	if !got.OK {
		t.Fatalf("%+v", got)
	}
	if len(h.Logs.Find("core", "core.refuse", "refused_plugin_protocol", "")) != 1 {
		t.Fatal("not logged")
	}
	req, _ = api.NewRequest(coredecl.OpToolCall, "", coredecl.ToolCallArgs{Name: coredecl.ToolCheckUpdate})
	req.PV = 99
	h.W.Request(coretest.ToolOf("web", "c"), req, func(r api.Response) { got = r })
	h.Settle()
	if got.OK || got.Error.Code != api.CodePluginProtocol {
		t.Fatalf("%+v", got)
	}
}

// A program on the host, started outside Claude Code, has no terminal.
func TestAnActionWithoutATerminalNeedsTheSetting(t *testing.T) {
	m := &testModule{name: "m", start: func(core.Core) error { return nil }}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	r := h.Call(coretest.Terminal(), false, coredecl.OpUpdateNw, nil)
	want := "N" + decl.NotOwnTerminal[1:] + "; run it in your own terminal on the host, or turn on actions.unattended to let programs on this host do it."
	if r.OK || r.Error.Code != api.CodeNotAllowed || r.Error.Message != want {
		t.Fatalf("with the setting off: %+v, want %q", r.Error, want)
	}
	h.AllowUnattended(m.c)
	if r := h.Call(coretest.Terminal(), false, coredecl.OpUpdateNw, nil); !r.OK {
		t.Fatalf("with the setting on: %+v", r.Error)
	}
	if r := h.Call(coretest.Other(), false, coredecl.OpUpdateNw, nil); r.OK {
		t.Fatal("a command a session runs may do it")
	}
	unsure := coretest.Terminal()
	unsure.Partial = true
	if r := h.Call(unsure, false, coredecl.OpUpdateNw, nil); r.OK {
		t.Fatal("a caller whose ancestors could not all be read may do it")
	}
	if r := h.Call(coretest.Terminal(), false, coredecl.OpRevert, nil); r.OK || r.Error.Code != api.CodeNotAllowed {
		t.Fatalf("a change without a terminal: %+v", r)
	}
}

func TestQueriesRunAnywhereAndActionsNeedARealTerminal(t *testing.T) {
	h := coretest.New(t, coretest.Options{NoKeeper: true})
	if r := h.Call(coretest.Other(), false, coredecl.OpUpdate, nil); !r.OK {
		t.Fatalf("a query: %+v", r)
	}
	if r := h.Call(coretest.Other(), true, coredecl.OpUpdateNw, nil); r.OK || r.Error.Exit != api.ExitNotAllowed {
		t.Fatalf("an action from a session's command: %+v", r)
	}
	if r := h.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, nil); !r.OK {
		t.Fatalf("an action from a real terminal: %+v", r)
	}
	// The refusal says what to do, in a terminal and in a session.
	r := h.Call(coretest.Other(), true, coredecl.OpUpdateNw, nil)
	if got, want := r.Error.Error(), "N"+decl.NotOwnTerminal[1:]+"; run it in your own terminal on the host. In a session nestbox started the tool update_run does it."; got != want {
		t.Fatalf("the refusal reads %q, want %q", got, want)
	}
	if n := len(h.EventsOf("change_refused")); n != 0 {
		t.Fatalf("a refused action is no refused change (%d)", n)
	}
}

func TestUpdateNowAsksEveryModuleAndAnswersWhenAllHave(t *testing.T) {
	var later *core.UpdateRequest
	a := &testModule{name: "claudever", start: func(c core.Core) error {
		c.On(core.OnUpdate(func(r *core.UpdateRequest) {
			if r.Now {
				r.Answer("claudever", "checking Claude Code")
			} else {
				r.Answer("claudever", "2.1.350")
			}
		}))
		return nil
	}}
	b := &testModule{name: "selfupdate", start: func(c core.Core) error {
		c.On(core.OnUpdate(func(r *core.UpdateRequest) { later = r }))
		return nil
	}}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, a, b)
	req, _ := api.NewRequest(coredecl.OpToolCall, "", coredecl.ToolCallArgs{Name: coredecl.ToolCheckUpdate})
	req.PV = api.PluginProtocol
	var got *api.Response
	h.W.Request(coretest.ToolOf("web", "c"), req, func(r api.Response) { got = &r })
	h.Settle()
	if got != nil || later == nil || !later.Now {
		t.Fatal("answered before every module did")
	}
	later.Answer("selfupdate", "checking nestbox")
	h.Settle()
	var out coredecl.UpdateReply
	h.Decode(*got, &out)
	want := []coredecl.UpdatePart{{Module: "claudever", Text: "checking Claude Code"},
		{Module: "selfupdate", Text: "checking nestbox"}}
	if !slices.Equal(out.Parts, want) {
		t.Fatalf("parts %+v", out.Parts)
	}
}

func TestAToolCallRunsTheToolsOperation(t *testing.T) {
	h := coretest.New(t, coretest.Options{NoKeeper: true})
	r := h.Tool("web", "c", "no_such_tool", map[string]any{})
	if r.OK || r.Error.Code != api.CodeUnknownOp {
		t.Fatalf("%+v", r)
	}
	r = h.Tool("web", "c", coredecl.ToolCheckUpdate, json.RawMessage(`{}`))
	if !r.OK {
		t.Fatalf("%+v", r)
	}
}

func TestTheLocalSocketCarriesRequestsToTheLoop(t *testing.T) {
	h := coretest.New(t, coretest.Options{NoKeeper: true, Socket: true})
	got := make(chan api.Response, 1)
	go func() {
		conn, err := net.Dial("unix", h.Layout.Socket())
		if err != nil {
			t.Error(err)
			got <- api.Response{}
			return
		}
		defer conn.Close()
		req, _ := api.NewRequest(coredecl.OpList, "", nil)
		r, err := api.Call(conn, req)
		if err != nil {
			t.Error(err)
		}
		got <- r
	}()
	for i := 0; ; i++ {
		h.W.RunPending()
		select {
		case r := <-got:
			if !r.OK {
				t.Fatalf("%+v", r)
			}
			return
		default:
		}
		if i > 10_000_000 {
			t.Fatal("no answer")
		}
		runtime.Gosched()
	}
}

// toolChain puts the test process into the fake process table as the tool
// process of a session under the service of pid service, and makes its
// executable a nestbox of the data location's versions folder.
func toolChain(t *testing.T, h *coretest.Harness, service int) {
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
	h.Proc.Add(proc.Info{PID: os.Getpid(), PPID: 7001, UID: uid, Exe: exe, Args: []string{"nestbox", "mcp"}},
		proc.Info{PID: 7001, PPID: service, UID: uid, Exe: claude, Args: []string{"claude", "--session-id", "cse_1"}},
		proc.Info{PID: service, PPID: 1, UID: uid, Exe: claude, Args: []string{"claude", "remote-control"}})
}

// The socket identifies each request against the services the warden knows
// then: a tool process keeps one connection for its session's life, and
// its calls are refused only while its service is not known to run.
func TestEachRequestOnTheSocketIsIdentifiedAgainstTheCurrentServices(t *testing.T) {
	exe := "/c/claude"
	h := coretest.New(t, coretest.Options{Socket: true, Folders: []string{"web"}}, exeModule(&exe))
	web := h.Keeper.Services()[1]
	toolChain(t, h, web.PID)
	conn, err := net.Dial("unix", h.Layout.Socket())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	call := func() api.Response {
		t.Helper()
		raw, _ := json.Marshal(struct{}{})
		req, _ := api.NewRequest(coredecl.OpToolCall, "", coredecl.ToolCallArgs{Name: coredecl.ToolCheckUpdate, Args: raw})
		req.PV = api.PluginProtocol
		got := make(chan api.Response, 1)
		go func() {
			r, err := api.Call(conn, req)
			if err != nil {
				t.Error(err)
			}
			got <- r
		}()
		for i := 0; ; i++ {
			h.W.RunPending()
			select {
			case r := <-got:
				return r
			default:
			}
			if i > 10_000_000 {
				t.Fatal("no answer")
			}
			runtime.Gosched()
		}
	}
	if r := call(); !r.OK {
		t.Fatalf("the tool call was refused: %+v", r.Error)
	}
	h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	h.Settle()
	// Under no service it is one of a session opened by hand, here outside every listed folder.
	if r := call(); r.OK || r.Error.Code != core.CodeScope {
		t.Fatalf("a tool process under no running service: %+v", r)
	}
	h.Keeper.Report(web)
	h.Settle()
	if r := call(); !r.OK {
		t.Fatalf("on the same connection once its service runs again: %+v", r.Error)
	}
}

// A would-be hook or tool process the warden cannot place because it does
// not know the keeper's services yet gets its own answer: the hook spools the
// signal as when no warden answers, the tool process says to try again.
func TestAPluginRequestBeforeTheServicesAreKnownIsAskedToComeBack(t *testing.T) {
	h := coretest.New(t, coretest.Options{NoKeeper: true})
	c := core.Caller{Class: decl.Other, PID: 4005, UID: os.Getuid(), Why: socket.WhyServicesUnknown}
	for _, op := range []string{coredecl.OpSignal, coredecl.OpToolCall} {
		r := h.Call(c, false, op, nil)
		if r.OK || r.Error.Code != api.CodeStarting {
			t.Fatalf("%s: %+v", op, r)
		}
	}
	if r := h.Call(c, false, coredecl.OpList, nil); !r.OK {
		t.Fatalf("a query from it: %+v", r.Error)
	}
}

func TestAFolderOnAnOlderPluginProtocolIsMarkedUntilItsRequestsAreServed(t *testing.T) {
	// Five protocols later: protocol 1 is no longer served.
	h := coretest.New(t, coretest.Options{NoKeeper: true, Folders: []string{"web", "api"},
		PluginProtocol: api.PluginProtocol + 5})
	send := func(folder string, pv int) {
		req, _ := api.NewRequest(coredecl.OpToolCall, "", coredecl.ToolCallArgs{Name: coredecl.ToolCheckUpdate})
		req.PV = pv
		h.W.Request(coretest.ToolOf(folder, "c"), req, func(api.Response) {})
		h.Settle()
	}
	send("web", api.PluginProtocol)
	if !h.W.Facts().PluginBehind(ipc.Folder("web")) || h.W.Facts().PluginBehind(ipc.Folder("api")) {
		t.Fatal("the folder on the old protocol is not marked, or another is")
	}
	// A protocol newer than the warden's is not an older plugin.
	send("api", 99)
	if h.W.Facts().PluginBehind(ipc.Folder("api")) {
		t.Fatal("a newer protocol marks the folder")
	}
	// After its restart the service's plugin speaks the current protocol.
	send("web", api.PluginProtocol+5)
	if h.W.Facts().PluginBehind(ipc.Folder("web")) {
		t.Fatal("the mark stays after a served request")
	}
}

func TestAHookSignalWhoseIDWasAlreadyTakenIsDropped(t *testing.T) {
	var got []core.Signal
	m := &testModule{name: "sessions", start: func(c core.Core) error {
		c.On(core.OnSignal("Stop", core.Observe, func(s core.Signal) { got = append(got, s) }))
		return nil
	}}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	send := func(id string) {
		t.Helper()
		r := h.Call(coretest.HookOf("web", "c", "Stop"), false, coredecl.OpSignal, coredecl.SignalArgs{Event: "Stop", ID: id})
		if !r.OK {
			t.Fatalf("signal %q: %+v", id, r.Error)
		}
	}
	send("20261212T080000.000Z-a1")
	send("20261212T080000.000Z-a1") // the same signal again, say from the spool
	send("20261212T080000.000Z-b2")
	send("")
	send("") // signals without an id are never taken for one another
	var ids []string
	for _, s := range got {
		ids = append(ids, s.ID)
	}
	if want := []string{"20261212T080000.000Z-a1", "20261212T080000.000Z-b2", "", ""}; !slices.Equal(ids, want) {
		t.Fatalf("signals handed out %q, want %q", ids, want)
	}
	if len(h.Logs.Find("core", "core.signal_repeated", "", "")) != 1 {
		t.Error("the dropped signal is not logged once")
	}
}

// A plugin of the protocol before the tools and operations had the names of
// their commands is told to start again, whatever it asks for.
func TestAPluginThatKnowsTheFormerNamesIsToldToStartAgain(t *testing.T) {
	h := coretest.New(t, coretest.Options{NoKeeper: true})
	for name, call := range map[string]struct {
		c  core.Caller
		op string
	}{
		"a tool":         {coretest.ToolOf("web", "cse_1"), coredecl.OpToolCall},
		"a hook's text":  {coretest.HookOf("web", "cse_1", decl.HookUserPromptSubmit), "hook_turn_text"},
		"another's name": {coretest.Other(), "hook_turn_text"},
	} {
		req, err := api.NewPluginRequest(call.op, "", coredecl.ToolCallArgs{Name: "status"})
		if err != nil {
			t.Fatal(err)
		}
		req.PV = 1
		var r api.Response
		h.W.Request(call.c, req, func(got api.Response) { r = got })
		h.Settle()
		if r.Error == nil || r.Error.Code != api.CodePluginProtocol || !strings.Contains(r.Error.Message, "until the session starts again") {
			t.Errorf("%s: %+v", name, r.Error)
		}
	}
}
