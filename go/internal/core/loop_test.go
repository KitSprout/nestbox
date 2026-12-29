package core_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

type pingArgs struct {
	N int `json:"n"`
}

func pingModule(handled *[]string) *testModule {
	return &testModule{name: "pinger",
		declare: func(d *decl.Decl) {
			d.Op(decl.Op{Name: "ping", Kind: decl.Query, Args: pingArgs{}, Reply: pingArgs{}, Doc: "Answer."})
		},
		start: func(c core.Core) error {
			c.Handle("ping", func(call *core.Call) {
				var a pingArgs
				if err := call.Args(&a); err != nil {
					call.FailErr(err)
					return
				}
				*handled = append(*handled, call.Caller.Class.String())
				call.Reply(pingArgs{N: a.N + 1})
			})
			return nil
		}}
}

func TestDeclarationsHoldTheCoreAndEveryModule(t *testing.T) {
	var h []string
	ds := core.Decls(pingModule(&h))
	var names []string
	for _, d := range ds {
		names = append(names, d.Module())
	}
	if !slices.Equal(names, []string{"store", "events", "core", "pinger"}) {
		t.Fatalf("modules %v", names)
	}
	if errs := decl.Check(ds...); len(errs) > 0 {
		t.Fatal(errs)
	}
	tools := map[string]decl.Tool{}
	for _, tl := range ds[2].Tools() {
		tools[tl.Name] = tl
	}
	for _, n := range []string{coredecl.ToolPropose, coredecl.ToolConfirm, coredecl.ToolReject} {
		if tools[n].EntryOnly != (n == coredecl.ToolPropose) || tools[n].OwnOnly == tools[n].EntryOnly {
			t.Errorf("%s: %+v", n, tools[n])
		}
	}
	if tools[coredecl.ToolConfirm].Confirm != decl.Asks || tools[coredecl.ToolPropose].Confirm != decl.Propose {
		t.Error("changes_confirm must always ask, changes_propose confirms what it proposes")
	}
	if tools[coredecl.ToolCheckUpdate].EntryOnly {
		t.Error("update_run is for every session")
	}
}

func TestAModuleServesItsDeclaredOperation(t *testing.T) {
	var handled []string
	h := coretest.New(t, coretest.Options{NoKeeper: true}, pingModule(&handled))
	r := h.Call(coretest.Other(), false, "ping", pingArgs{N: 1})
	var out pingArgs
	h.Decode(r, &out)
	if out.N != 2 || !slices.Equal(handled, []string{"other"}) {
		t.Fatalf("reply %+v, handled %v", out, handled)
	}
	r = h.Call(coretest.Other(), false, "no_such_op", nil)
	if r.OK || r.Error.Code != api.CodeUnknownOp {
		t.Fatalf("unknown operation answered %+v", r)
	}
}

func TestAHandlerForAnUndeclaredOperationIsAProgrammingError(t *testing.T) {
	m := &testModule{name: "bad", start: func(c core.Core) error {
		defer func() { recover() }()
		c.Handle("never_declared", func(*core.Call) {})
		t.Error("no panic")
		return nil
	}}
	coretest.New(t, coretest.Options{NoKeeper: true}, m)
}

func TestTimersDueTogetherRunInPhaseOrder(t *testing.T) {
	var order []string
	at := coretest.Start.Add(time.Minute)
	a := &testModule{name: "reporter", start: func(c core.Core) error {
		c.At(at, core.Report, "r", func() { order = append(order, "report") })
		return nil
	}}
	b := &testModule{name: "observer", start: func(c core.Core) error {
		c.At(at, core.Observe, "o", func() { order = append(order, "observe") })
		c.At(at, core.Act, "a", func() { order = append(order, "act") })
		return nil
	}}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, a, b)
	h.Advance(59 * time.Second)
	if len(order) != 0 {
		t.Fatalf("early: %v", order)
	}
	h.Advance(time.Second)
	if !slices.Equal(order, []string{"observe", "act", "report"}) {
		t.Fatalf("order %v", order)
	}
}

func TestARearmedTimerFiresAtEachDueTime(t *testing.T) {
	var fired []time.Duration
	m := &testModule{name: "ticker"}
	m.start = func(c core.Core) error {
		var arm func()
		arm = func() {
			c.At(c.Now().Add(30*time.Second), core.Observe, "tick", func() {
				fired = append(fired, c.Now().Sub(coretest.Start))
				arm()
			})
		}
		arm()
		return nil
	}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	h.Advance(2 * time.Minute)
	want := []time.Duration{30 * time.Second, time.Minute, 90 * time.Second, 2 * time.Minute}
	if !slices.Equal(fired, want) {
		t.Fatalf("fired %v", fired)
	}
}

func TestAStoppedTimerDoesNotFire(t *testing.T) {
	fired := false
	m := &testModule{name: "stopper", start: func(c core.Core) error {
		tm := c.At(c.Now().Add(time.Second), core.Act, "x", func() { fired = true })
		if !tm.Stop() {
			t.Error("not armed")
		}
		return nil
	}}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	h.Advance(time.Minute)
	if fired {
		t.Fatal("fired")
	}
}

func TestAWorkerResultComesBackToTheLoopAndAnswersLater(t *testing.T) {
	m := &testModule{name: "slow",
		declare: func(d *decl.Decl) {
			d.Op(decl.Op{Name: "slow_read", Kind: decl.Query, Args: pingArgs{}, Reply: pingArgs{}, Doc: "Read slowly."})
		},
		start: func(c core.Core) error {
			c.Handle("slow_read", func(call *core.Call) {
				var a pingArgs
				call.Args(&a)
				call.Later()
				core.Go(c, "double", time.Second, a.N, func(_ context.Context, n int) (int, error) {
					return n * 2, nil
				}, func(n int, err error) { call.Reply(pingArgs{N: n}) })
			})
			return nil
		}}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	var out pingArgs
	h.Decode(h.Call(coretest.Other(), false, "slow_read", pingArgs{N: 21}), &out)
	if out.N != 42 {
		t.Fatalf("got %d", out.N)
	}
}

func TestAHandlerThatPanicsDoesNotStopTheLoop(t *testing.T) {
	m := &testModule{name: "panicky",
		declare: func(d *decl.Decl) {
			d.Op(decl.Op{Name: "boom", Kind: decl.Query, Args: struct{}{}, Reply: struct{}{}, Doc: "Fail."})
		},
		start: func(c core.Core) error {
			c.Handle("boom", func(*core.Call) { panic("broken") })
			return nil
		}}
	var handled []string
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m, pingModule(&handled))
	r := h.Call(coretest.Other(), false, "boom", nil)
	if r.OK || len(h.Logs.Find("core", "core.request", "handler_panic", "")) != 1 {
		t.Fatalf("answer %+v", r)
	}
	if r := h.Call(coretest.Other(), false, "ping", nil); !r.OK {
		t.Fatal("the loop stopped")
	}
}

func TestAFactHasOneWriter(t *testing.T) {
	a := &testModule{name: "online"}
	b := &testModule{name: "intruder"}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, a, b)
	a.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "online"}))
	b.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "down"}))
	h.Settle()
	if got := h.W.Facts().Online(ipc.Folder("web")); got.State != "online" {
		t.Fatalf("verdict %+v", got)
	}
	if len(h.Logs.Find("core", "core.fact", "fact_writer", "")) != 1 {
		t.Fatal("the second writer was not logged")
	}
}

func TestFactSubscribersRunAfterTheWriteInPhaseOrder(t *testing.T) {
	var seen []string
	w := &testModule{name: "writer"}
	r := &testModule{name: "reader", start: func(c core.Core) error {
		c.On(core.OnFact(facts.FactLogin, core.Report, func(ch facts.Change) { seen = append(seen, "report") }))
		c.On(core.OnFact(facts.FactLogin, core.Judge, func(ch facts.Change) {
			seen = append(seen, "judge")
			if ch.New != false || ch.Old != nil {
				t.Errorf("change %+v", ch)
			}
		}))
		return nil
	}}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, w, r)
	w.c.Publish(facts.SetLogin(false))
	if len(seen) != 0 {
		t.Fatal("ran inside the write")
	}
	h.Settle()
	w.c.Publish(facts.SetLogin(false)) // no change, no notification
	h.Settle()
	if !slices.Equal(seen, []string{"judge", "report"}) {
		t.Fatalf("seen %v", seen)
	}
	if v, known := h.W.Facts().Login(); v || !known {
		t.Fatal("login fact")
	}
}

func TestNotificationsReachTheirSubscribers(t *testing.T) {
	var got []any
	a := &testModule{name: "sender"}
	b := &testModule{name: "listener", start: func(c core.Core) error {
		c.On(core.OnNotify("thing", core.Act, func(d any) { got = append(got, d) }))
		return nil
	}}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, a, b)
	a.c.Notify("thing", 7)
	h.Settle()
	if !slices.Equal(got, []any{7}) {
		t.Fatalf("got %v", got)
	}
}

func TestBusyIsTheOrOfItsSources(t *testing.T) {
	m := &testModule{name: "sessions"}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	f := h.W.Facts()
	if !f.Busy(ipc.Folder("web")) {
		t.Fatal("with no source a folder counts as busy")
	}
	m.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	if f.Busy(ipc.Folder("web")) {
		t.Fatal("the only source says idle")
	}
	m.c.Publish(facts.SetBusy(facts.BusyRuns, ipc.Folder("web"), true))
	if !f.Busy(ipc.Folder("web")) {
		t.Fatal("a second source is busy")
	}
	m.c.Publish(facts.SetBusy(facts.BusyRuns, ipc.Folder("web"), false))
	if f.Busy(ipc.Folder("web")) || !f.Busy(ipc.Folder("other")) {
		t.Fatal("busy is per folder")
	}
}

func TestAModuleThatFailsToStartStopsTheWarden(t *testing.T) {
	m := &testModule{name: "broken", start: func(core.Core) error { return errors.New("no") }}
	w, err := core.New(core.Options{Layout: coretest.TempLayout(t), Version: "1", Reader: 1, InlineWorkers: true}, m)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := w.Start(t.Context()); err == nil {
		t.Fatal("started")
	}
}

func TestATickThatFollowsAReArmLeavesOneClockTimer(t *testing.T) {
	var h *coretest.Harness
	m := &testModule{name: "racer",
		declare: func(d *decl.Decl) {
			d.Op(decl.Op{Name: "race", Kind: decl.Query, Args: struct{}{}, Reply: struct{}{}, Doc: "Race."})
		},
		start: func(c core.Core) error {
			first := c.At(c.Now().Add(10*time.Second), core.Act, "first", func() {})
			c.At(c.Now().Add(time.Minute), core.Act, "second", func() {})
			c.Handle("race", func(call *core.Call) {
				// The clock timer fires and posts a tick; before the tick
				// runs, the only timer due is withdrawn, which arms the
				// later one.
				h.Clock.Advance(10 * time.Second)
				first.Stop()
				call.Reply(struct{}{})
			})
			return nil
		}}
	h = coretest.New(t, coretest.Options{NoKeeper: true}, m)
	if n := h.Clock.Waiters(); n != 1 {
		t.Fatalf("before: %d clock timers", n)
	}
	h.Call(coretest.Other(), false, "race", nil)
	h.Settle()
	if n := h.Clock.Waiters(); n != 1 {
		t.Fatalf("%d clock timers armed, want 1", n)
	}
}
