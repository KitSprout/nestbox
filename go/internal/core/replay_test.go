package core_test

import (
	"encoding/json"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/socket"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

func TestASpooledSignalIsPlacedByItsAncestorsAndItsIDCheckedAgainstLiveSignals(t *testing.T) {
	var got []core.Signal
	var c core.Core
	m := &testModule{name: "sessions", start: func(cc core.Core) error {
		c = cc
		cc.On(core.OnSignal("Stop", core.Observe, func(s core.Signal) { got = append(got, s) }))
		return nil
	}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, m)
	start := coretest.Start.Add(-time.Hour)
	h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: 500, Start: start})
	h.Settle()
	at := coretest.Start.Add(-time.Minute)
	sp := socket.Spooled{Event: "Stop", ID: "s1", At: at, Payload: json.RawMessage(`{}`),
		Ancestors: []socket.SpooledAncestor{{PID: 700, PPID: 600}, {PID: 600, PPID: 500, BackendID: "cse_1"},
			{PID: 500, PPID: 1, Start: start}}}
	if r := c.ReplaySignal(sp); r != core.ReplayPlaced {
		t.Fatalf("result %v", r)
	}
	if len(got) != 1 || got[0].Folder != "web" || got[0].Session != "cse_1" || !got[0].At.Equal(at) {
		t.Fatalf("got %+v", got)
	}
	if r := c.ReplaySignal(sp); r != core.ReplayRepeated {
		t.Fatalf("a second copy: %v", r)
	}
	// A service started at another time is another process with the same pid.
	sp.ID = "s2"
	sp.Ancestors[2].Start = start.Add(time.Minute)
	if r := c.ReplaySignal(sp); r != core.ReplayUnplaced {
		t.Fatalf("another process: %v", r)
	}
	// No session above a held service, and no backend id: the pid names it.
	sp.ID = "s3"
	sp.Ancestors = []socket.SpooledAncestor{{PID: 600, PPID: 500}, {PID: 500, Start: start}}
	if r := c.ReplaySignal(sp); r != core.ReplayPlaced || got[1].Session != "pid:600" {
		t.Fatalf("result %v, got %+v", r, got)
	}
	sp.ID = "s4"
	sp.Ancestors = []socket.SpooledAncestor{{PID: 600, PPID: 501}, {PID: 501}}
	if r := c.ReplaySignal(sp); r != core.ReplayUnplaced {
		t.Fatalf("no held service: %v", r)
	}
}
