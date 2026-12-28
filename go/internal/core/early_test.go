package core_test

import (
	"context"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

// A warden on trial is refused everything before its hello, so what its
// modules send while they start goes after it, in order, and a restart that
// waited for idle is not lost.
func TestNothingGoesToTheKeeperBeforeTheHello(t *testing.T) {
	waiting := -1
	m := &testModule{name: "sessions", start: func(c core.Core) error {
		c.Contribute(core.BeforeHello("self", func(context.Context) error { return nil }, func(error) {
			waiting = len(c.Services().Waits(ipc.Folder("web")))
		}))
		c.Services().Keeper(ipc.Message{Type: ipc.TypeStop, Service: ipc.Folder("notes")}, nil)
		c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "update"})
		c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
		return nil
	}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web", "notes"}}, m)
	h.Settle()
	if waiting != 1 {
		t.Errorf("%d actions waited before the hello, want the restart still stored", waiting)
	}
	all := h.Keeper.Sent("")
	if len(all) == 0 || all[0].Type != ipc.TypeHello {
		t.Fatalf("first message: %+v", all)
	}
	if n := len(h.Keeper.Sent(ipc.TypeStop)); n != 1 {
		t.Errorf("%d stops sent after the hello", n)
	}
	if n := len(h.Keeper.Sent(ipc.TypeRestart)); n != 1 {
		t.Errorf("%d restarts sent after the hello", n)
	}
}
