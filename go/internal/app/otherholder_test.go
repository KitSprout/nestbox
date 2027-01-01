package app

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/claudeway"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/ipc"
	"nestbox/internal/online"
	"nestbox/internal/proc"
	"nestbox/internal/sessions"
)

// hosted gives the folders a program and a place.
type hosted struct{ c core.Core }

func (m *hosted) Name() string       { return "hosted" }
func (m *hosted) Declare(*decl.Decl) {}
func (m *hosted) Start(c core.Core) error {
	m.c = c
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) { d.Exe, d.Cwd = "/c/claude", "/p/"+folder }))
	return nil
}

// besideKeeper is a warden with its socket whose folder web is served by a holder
// beside the keeper, and one session in it.
type besideKeeper struct {
	*coretest.Harness
	t      *testing.T
	c      core.Core
	holder *coretest.FakeHolder
}

// The numbers of the processes that are pretended beside this one, which has its own: no
// system gives a process one as high.
const (
	sessionPID   = 5_008_001
	untoldServer = 5_007_999
)

// as makes this process a program of nestbox's plugin below the session.
func (w *besideKeeper) as(role ...string) {
	w.t.Helper()
	server, _ := w.holder.Runs("web")
	w.asOf(server, role...)
}

func (w *besideKeeper) asOf(server int, role ...string) {
	w.t.Helper()
	exe := filepath.Join(w.Layout.Data, "versions", "nestbox", "1.0.0", "nestbox")
	putFile(w.t, exe, "")
	uid := os.Getuid()
	w.Proc.Add(proc.Info{PID: os.Getpid(), PPID: sessionPID, UID: uid, Exe: exe, Args: append([]string{"nestbox"}, role...)},
		proc.Info{PID: sessionPID, PPID: server, UID: uid, Exe: "/c/claude", Args: []string{"claude", "--session-id", "cse_1"}},
		proc.Info{PID: server, PPID: w.holder.PID, UID: uid, Exe: "/c/claude", Args: []string{"claude", "remote-control"}},
		proc.Info{PID: w.holder.PID, PPID: 1, UID: uid, Exe: "/c/holder", Args: []string{"holder"}})
}

// ask sends a request over the socket while the warden's loop turns.
func (w *besideKeeper) ask(op string, args any) api.Response {
	w.t.Helper()
	conn, err := net.Dial("unix", w.Layout.Socket())
	if err != nil {
		w.t.Fatal(err)
	}
	defer conn.Close()
	req, err := api.NewRequest(op, "", args)
	if err != nil {
		w.t.Fatal(err)
	}
	req.PV = api.PluginProtocol
	got := make(chan api.Response, 1)
	go func() {
		r, err := api.Call(conn, req)
		if err != nil {
			w.t.Error(err)
		}
		got <- r
	}()
	for {
		w.W.RunPending()
		select {
		case r := <-got:
			w.Settle()
			return r
		default:
			runtime.Gosched()
		}
	}
}

func (w *besideKeeper) tool(name string, args any) string {
	w.t.Helper()
	w.as("mcp")
	raw, err := json.Marshal(args)
	if err != nil {
		w.t.Fatal(err)
	}
	r := w.ask(coredecl.OpToolCall, coredecl.ToolCallArgs{Name: name, Args: raw})
	var text string
	w.Decode(r, &text)
	return text
}

func (w *besideKeeper) hook(event string, payload map[string]string) {
	w.t.Helper()
	w.as("hook", event)
	raw, _ := json.Marshal(payload)
	if r := w.ask(coredecl.OpSignal, coredecl.SignalArgs{Event: event, ID: "sig-" + event, Payload: raw}); !r.OK {
		w.t.Fatalf("%s was refused: %+v", event, r.Error)
	}
}

// A folder whose server another than the keeper holds is a folder as any other: it
// comes online, and a session under it has its address, its tools and its messages.
func TestASessionUnderAnotherHoldersServerHasItsAddressItsToolsAndItsMessages(t *testing.T) {
	m := &hosted{}
	holder := coretest.NewFakeHolder(t, "web")
	folders := "schema = 2\n[[folder]]\nshort = \"api\"\npath = \"/p/api\"\n[[folder]]\nshort = \"web\"\npath = \"/p/web\"\ndeliver = [{way = \"next_turn\"}]\n"
	procs := coretest.NewFakeProc()
	h := coretest.New(t, coretest.Options{Folders: []string{"api", "web"}, Socket: true, KeeperPID: 4900, Holder: holder},
		m, sessions.New(sessions.WithProc(procs)), online.New(online.WithProbe(func(context.Context, string) error { return nil })), claudeway.New(), inbox.New())
	w := &besideKeeper{Harness: h, t: t, c: m.c, holder: holder}
	putFile(t, h.Layout.FolderSettings(), folders)
	if _, err := w.c.SettingsFiles().Reload(); err != nil {
		t.Fatal(err)
	}
	h.Settle()

	holder.Prints("web", "·✔︎· Connected · box/web\n")
	h.Advance(api.OnlineWait)
	if v := w.c.Facts().Online(ipc.Folder("web")); v.State != online.StateOnline {
		t.Errorf("the folder is %+v", v)
	}

	// A session of a server that its holder has just started and not told of.
	w.asOf(untoldServer, "mcp")
	if r := w.ask(coredecl.OpToolCall, coredecl.ToolCallArgs{Name: sessions.ToolWhoami}); r.OK || r.Error.Code != api.CodeStarting {
		t.Errorf("a server not told of yet: %+v", r)
	}

	w.hook(decl.HookSessionStart, map[string]string{"session_id": "local-1", "cwd": "/p/web", "hook_event_name": "SessionStart", "source": "startup"})
	s, ok := w.c.Facts().Session("cse_1")
	if !ok || s.Folder != "web" || !strings.HasPrefix(s.Address, "box/web/") {
		t.Fatalf("the session is %+v, %v", s, ok)
	}
	if who := w.tool(sessions.ToolWhoami, struct{}{}); !strings.Contains(who, "Address:     "+strings.TrimPrefix(s.Address, "box/")+"\n") {
		t.Errorf("whoami says %q", who)
	}

	sent := h.Tool("api", "cse_9", "inbox_send", messaging.SendArgs{To: s.Address, Text: "please run the build"})
	if !sent.OK {
		t.Fatalf("the message was refused: %+v", sent.Error)
	}
	w.hook(decl.HookUserPromptSubmit, map[string]string{"session_id": "local-1", "prompt": "go on"})
	if in := w.c.Text(hooktext.Request{Event: decl.HookUserPromptSubmit, Folder: s.Folder, Session: s.ID, Login: true}); !strings.Contains(in.Context, "please run the build") {
		t.Errorf("the turn begins with %q", in.Context)
	}

	// The keeper has heard nothing of it, and a stop by nestbox reaches the holder.
	for _, sent := range h.Keeper.Sent("") {
		if sent.Name == "web" {
			t.Errorf("the keeper was asked for web's server: %+v", sent)
		}
	}
	holder.Asked()
	h.SetEnabled("web", false)
	if got := holder.Asked(); len(got) != 1 || got[0] != "stop web" {
		t.Errorf("the holder was asked %q", got)
	}
}
