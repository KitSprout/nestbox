package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

func switchAt(t *testing.T, kind, stage string, change func(*switchlog.Journal)) layout.Layout {
	t.Helper()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	j := &switchlog.Journal{ID: "sw-1", Kind: kind, From: "0.4.1", To: "0.5.0"}
	j.Begin(stage, switchTime)
	if change != nil {
		change(j)
	}
	writeSwitch(t, lay, j)
	return lay
}

func writeSwitch(t *testing.T, lay layout.Layout, j *switchlog.Journal) {
	t.Helper()
	putFile(t, lay.SwitchJournal(), "{}")
	if err := switchlog.Write(lay.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
}

func locked(t *testing.T, lay layout.Layout) bool {
	t.Helper()
	free, err := fsx.TryLock(lay.SwitchLock())
	if err == nil {
		free()
	} else if !errors.Is(err, fsx.ErrLocked) {
		t.Fatal(err)
	}
	return err != nil
}

// Only the start after a conversion keeps the stored data to itself, until it
// is let go; letting go twice does no harm.
func TestAWardenHoldsTheStoredDataWhileItMayGoBack(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		lay  layout.Layout
		held bool
	}{
		"no switch":     {layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}, false},
		"converted":     {switchAt(t, switchlog.KindConversion, switchlog.StageStart, nil), true},
		"not converted": {switchAt(t, switchlog.KindRolling, switchlog.StageStart, nil), false},
		"passed":        {switchAt(t, switchlog.KindConversion, switchlog.StageDone, nil), false},
		"ended": {switchAt(t, switchlog.KindConversion, switchlog.StageStart, func(j *switchlog.Journal) {
			j.End(switchlog.OutcomeReturned, switchlog.CodeCutOff, "", switchTime)
		}), false},
	} {
		release, err := holdStoredData(context.Background(), c.lay)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if locked(t, c.lay) != c.held {
			t.Errorf("%s: held %v, want %v", name, !c.held, c.held)
		}
		release()
		release()
		if locked(t, c.lay) {
			t.Errorf("%s: still held", name)
		}
	}
}

// The version before put the data back while a warden waited for the lock: that
// warden opens nothing and lets the lock go.
func TestAWardenThatComesAfterTheReturnOfTheDataEnds(t *testing.T) {
	t.Parallel()
	lay := switchAt(t, switchlog.KindConversion, switchlog.StageStart, nil)
	_, err := holdWith(lay, func() (func(), error) {
		j, err := switchlog.Read(lay.SwitchJournal())
		if err != nil {
			t.Fatal(err)
		}
		j.End(switchlog.OutcomeReturned, switchlog.CodeCutOff, "", switchTime)
		writeSwitch(t, lay, j)
		return switchlog.Lock(context.Background(), clock.Real(), lay)
	})
	if !errors.Is(err, errSwitchOver) || locked(t, lay) {
		t.Errorf("it gave %v; still held: %v", err, locked(t, lay))
	}
}

// A warden that cannot be told what the switch does opens nothing.
func TestAWardenEndsWhenTheJournalCannotBeRead(t *testing.T) {
	t.Parallel()
	lay := switchAt(t, switchlog.KindConversion, switchlog.StageStart, nil)
	hide := func() {
		if err := errors.Join(os.Remove(lay.SwitchJournal()), os.Symlink(lay.SwitchJournal(), lay.SwitchJournal())); err != nil {
			t.Fatal(err)
		}
	}
	_, err := holdWith(lay, func() (func(), error) { hide(); return switchlog.Lock(context.Background(), clock.Real(), lay) })
	if !switchlog.ForNow(err) || locked(t, lay) {
		t.Errorf("while it waited: %v; still held: %v", err, locked(t, lay))
	}
	if _, err := holdStoredData(context.Background(), lay); !switchlog.ForNow(err) {
		t.Errorf("from the start: %v", err)
	}
}

// A warden whose keeper is gone has a while to end in order; then it is ended.
func TestAnOrphanedWardenEndsWithinItsLimit(t *testing.T) {
	t.Parallel()
	clk := clocktest.New(switchTime)
	var keeper atomic.Int64
	keeper.Store(7)
	exits, over := make(chan time.Time, 1), make(chan struct{})
	go func() {
		defer close(over)
		endOrphan(clk, nil, func() int { return int(keeper.Load()) }, orphanLimit, func() { exits <- clk.Now() })
	}()
	for clk.Waiters() == 0 {
		runtime.Gosched()
	}
	step := func(n int) {
		for range n {
			clk.Advance(orphanLook)
			for range 200 {
				runtime.Gosched()
			}
		}
	}
	step(60)
	if len(exits) != 0 {
		t.Fatal("it was ended beside a keeper that runs")
	}
	keeper.Store(1)
	left := clk.Now()
	for i := 0; i < 1000 && len(exits) == 0; i++ {
		step(1)
	}
	<-over
	if at := (<-exits).Sub(left); at < orphanLimit {
		t.Errorf("it was ended after %s", at)
	}
}
