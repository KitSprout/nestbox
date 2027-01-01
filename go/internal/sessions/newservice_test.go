package sessions_test

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/sessions"
	"nestbox/internal/switchlog"
)

// keeperPID is the keeper's pid in the socket world: the parent of every
// service it starts.
const keeperPID = 4900

// socketWorld is a warden with the sessions module serving its local socket,
// with web's service running as pid 500 under the keeper.
func socketWorld(t *testing.T) *world {
	t.Helper()
	p := coretest.NewFakeProc()
	v := &versions{v: map[string]string{"web": "2.1.356", "docs": "2.1.356"}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web", "docs"}, Socket: true, KeeperPID: keeperPID},
		v, sessions.New(sessions.WithProc(p)))
	w := &world{Harness: h, t: t, proc: p, c: v.c}
	w.serviceUp()
	return w
}

// hookUnder puts this test process in the warden's process table as the
// hook program of the session named session (pid 7001) under service srv, whose
// parent is parent.
func (w *world) hookUnder(srv, parent int, session, event string) {
	w.t.Helper()
	exe := filepath.Join(w.Layout.Data, "versions", "nestbox", "1.0.0", "nestbox")
	if err := os.MkdirAll(filepath.Dir(exe), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(exe, nil, 0o700); err != nil {
		w.t.Fatal(err)
	}
	uid := os.Getuid()
	args := []string{"claude"}
	if session != "" {
		args = append(args, "--session-id", session)
	}
	w.Proc.Add(proc.Info{PID: os.Getpid(), PPID: 7000, UID: uid, Exe: exe, Args: []string{"nestbox", "hook", event}},
		proc.Info{PID: 7000, PPID: 7001, UID: uid, Exe: "/bin/sh", Args: []string{"/bin/sh", "-c", "x"}},
		proc.Info{PID: 7001, PPID: srv, UID: uid, Exe: "/usr/local/bin/claude", Args: args},
		proc.Info{PID: srv, PPID: parent, UID: uid, Exe: "/usr/local/bin/claude",
			Args: []string{"claude", "remote-control"}, Start: coretest.Start})
}

// socketSignal sends a hook signal over the local socket while the test
// turns the warden's loop, and returns the answer.
func (w *world) socketSignal(args coredecl.SignalArgs) api.Response {
	w.t.Helper()
	conn, err := net.Dial("unix", w.Layout.Socket())
	if err != nil {
		w.t.Fatal(err)
	}
	defer conn.Close()
	req, err := api.NewRequest(coredecl.OpSignal, "", args)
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
	for i := 0; ; i++ {
		w.W.RunPending()
		select {
		case r := <-got:
			w.Settle()
			return r
		default:
		}
		if i > 10_000_000 {
			w.t.Fatal("no answer")
		}
		runtime.Gosched()
	}
}

// spoolAs writes the signal to the spool as the hook program does when the
// warden asks it to come back: with its ancestors, its session's
// backend id among them.
func (w *world) spoolAs(id, event string, payload json.RawMessage, session string, srv, parent int) {
	w.t.Helper()
	b, _ := json.Marshal(map[string]any{"v": 1, "id": id, "event": event, "t": w.Clock.Now(), "pid": os.Getpid(),
		"pv": api.PluginProtocol, "payload": payload,
		"ancestors": []map[string]any{
			{"pid": 7000, "ppid": 7001},
			{"pid": 7001, "ppid": srv, "backend_id": session},
			{"pid": srv, "ppid": parent, "start": coretest.Start}}})
	if err := os.MkdirAll(w.Layout.Spool(), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Layout.Spool(), id+".json"), b, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// A service the keeper has just started (here web's, started again as pid
// 600) can run a session whose first hook reaches the warden before the
// keeper's message about the service is handled. That hook is asked to come
// back, as before the keeper's first message, and is placed once the
// service's state is known: it never makes a session opened by hand.
func TestAHookOfANewServiceBeforeItsStateIsHandledIsPlacedOnceItIsAndMakesNoHandRecord(t *testing.T) {
	t.Parallel()
	w := socketWorld(t)
	w.hookUnder(600, keeperPID, "cse_new", "SessionStart")
	payload := json.RawMessage(`{"session_id":"local-9","cwd":"/srv/web","hook_event_name":"SessionStart","source":"startup"}`)
	r := w.socketSignal(coredecl.SignalArgs{Event: "SessionStart", ID: "sig-first", Payload: payload})
	if !r.OK {
		if r.Error == nil || r.Error.Code != api.CodeStarting {
			t.Fatalf("the hook was refused: %+v", r.Error)
		}
		w.spoolAs("sig-first", "SessionStart", payload, "cse_new", 600, keeperPID)
	}
	for _, e := range w.list(true) {
		if e.Kind == "by_hand" {
			t.Fatalf("a hook under the keeper's new service made a session opened by hand: %+v", e)
		}
	}
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: 600, Start: coretest.Start})
	w.Settle()
	var got []entry
	for _, e := range w.list(true) {
		if e.ID == "cse_new" || e.ID == "local-9" || e.Kind == "by_hand" {
			got = append(got, e)
		}
	}
	if len(got) != 1 || got[0].ID != "cse_new" || got[0].Folder != "web" || got[0].Kind == "by_hand" ||
		got[0].State != "active" {
		t.Fatalf("after the service's state was handled: %+v", got)
	}
	if f := spoolFiles(t, w.Layout); len(f) != 0 {
		t.Fatalf("spool files left: %v", f)
	}
}

// After a conversion the spool is read only once the new version has passed: a
// signal taken before would be lost when the data goes back.
func TestTheSpoolWaitsUntilANewVersionOnConvertedDataHasPassed(t *testing.T) {
	t.Parallel()
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "0.9.0", To: "1.0.0", Driver: &switchlog.Driver{PID: 1}}
	j.Begin(switchlog.StageStart, coretest.Start)
	w := newWorld(t, "2.1.350", func(lay layout.Layout) { coretest.PlantJournal(t, lay, j) })
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: 600, Start: coretest.Start})
	w.spoolAs("sig-1", "SessionStart", json.RawMessage(`{"session_id":"local-9","source":"startup"}`), "cse_new", 600, keeperPID)
	w.Advance(2 * time.Minute)
	if f := spoolFiles(t, w.Layout); len(f) != 1 || len(w.list(true)) != 0 {
		t.Fatalf("the spool was read before: %v is left, sessions %+v", f, w.list(true))
	}
	j.End(switchlog.OutcomeDone, "", "", w.Clock.Now())
	w.SwitchGoesTo(j)
	if got := w.list(true); len(spoolFiles(t, w.Layout)) != 0 || len(got) != 1 || got[0].ID != "cse_new" {
		t.Errorf("after it: %v is left, sessions %+v", spoolFiles(t, w.Layout), got)
	}
}

// A session the user opened by hand in a listed folder while its plugin had
// hooks, under no service the keeper started, stays one opened by hand when its
// hook comes over the socket.
func TestAHookOfASessionOpenedByHandOverTheSocketIsTakenForNoServicesSession(t *testing.T) {
	t.Parallel()
	w := socketWorld(t)
	w.withHooks("local-7", "web")
	w.hookUnder(610, 1, "", "SessionStart")
	payload := json.RawMessage(`{"session_id":"local-7","cwd":"/srv/web","hook_event_name":"SessionStart","source":"startup"}`)
	if r := w.socketSignal(coredecl.SignalArgs{Event: "SessionStart", ID: "sig-hand", Payload: payload}); !r.OK {
		t.Fatalf("the hand hook: %+v", r.Error)
	}
	var got []entry
	for _, e := range w.list(true) {
		got = append(got, e)
	}
	if len(got) != 1 || got[0].ID != "local-7" || got[0].Kind != "by_hand" || got[0].Folder != "web" || got[0].LastSignalAt.IsZero() {
		t.Fatalf("listed: %+v", got)
	}
}

// On Linux a process's start is worked out from the boot time, which moves
// when the host's clock is set. A keeper that has run since before that gives
// its services' starts by the old one, a warden started after it reads the
// new one, and the service is the same all the same.
func TestAServiceIsKnownToAWardenStartedAfterTheClockWasSet(t *testing.T) {
	t.Parallel()
	w := socketWorld(t)
	w.hookUnder(500, keeperPID, "cse_a", "SessionStart")
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: 500, Start: coretest.Start.Add(-3 * time.Hour)})
	w.Settle()
	payload := json.RawMessage(`{"session_id":"local-9","cwd":"/srv/web","hook_event_name":"SessionStart","source":"startup"}`)
	if r := w.socketSignal(coredecl.SignalArgs{Event: "SessionStart", ID: "sig-a", Payload: payload}); !r.OK {
		t.Fatalf("the hook was refused: %+v", r.Error)
	}
	for _, e := range w.list(true) {
		if e.ID == "cse_a" && e.Kind != "by_hand" && e.Folder == "web" {
			return
		}
	}
	t.Fatalf("the service's session is not known as its own: %+v", w.list(true))
}
