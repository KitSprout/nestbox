package core_test

import (
	"context"
	"runtime"
	"testing"

	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

// endingKeeper takes a switch and ends the warden at once, before the warden
// has its answer.
type endingKeeper struct {
	w     *core.Warden
	clk   *clocktest.Fake
	end   context.CancelFunc
	timer int
}

func (k *endingKeeper) Send(m ipc.Message) error {
	switch m.Type {
	case ipc.TypeHello:
		go k.w.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHello, Version: "1.0.0", KnownGoodWarden: "1.0.0"})
	case ipc.TypeSwitch:
		k.end()
		go func() {
			k.clk.BlockUntil(k.timer) // the warden, told to end, waits for the answer
			k.w.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeAck, ID: m.ID, OK: true})
		}()
	}
	return nil
}

func TestAWardenEndedByASwitchStillPassesTheKeepersAnswerOn(t *testing.T) {
	clk := clocktest.New(coretest.Start)
	ctx, cancel := context.WithCancel(t.Context())
	k := &endingKeeper{clk: clk, end: cancel, timer: 2} // the loop's own timer and that of the wait
	answered := make(chan ipc.Message, 1)
	mod := &testModule{name: "switcher"}
	mod.start = func(c core.Core) error {
		c.Services().Keeper(ipc.Message{Type: ipc.TypeSwitch, Journal: "/j"}, func(m ipc.Message) { answered <- m })
		return nil
	}
	w, err := core.New(core.Options{Layout: coretest.TempLayout(t), Version: "1.0.0", Reader: 1, Host: "box", Clock: clk, Proc: coretest.NewFakeProc(), KeeperLink: k}, mod)
	if err != nil {
		t.Fatal(err)
	}
	k.w = w
	ended := make(chan error, 1)
	go func() { ended <- w.Run(ctx) }()
	select {
	case m := <-answered:
		if !m.OK {
			t.Errorf("answered %+v", m)
		}
	case <-ended:
		t.Fatal("the warden ended without the keeper's answer")
	}
	for {
		select {
		case err := <-ended:
			if err != nil {
				t.Error(err)
			}
			return
		default:
			clk.Advance(core.ExitGrace)
			runtime.Gosched()
		}
	}
}
