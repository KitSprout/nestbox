package claude

import (
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/layout"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

const spareV = "2.1.348" // a version that nothing needs

func withSpare(t *testing.T) func(layout.Layout) {
	return func(l layout.Layout) { plant(t, l, spareV, content(spareV)) }
}

func (e *env) sweep() { e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.Clock.Now()}) }

func (e *env) hasFiles(v string) bool {
	_, err := os.Stat(e.Layout.ClaudeExe(v))
	return err == nil
}

// counted has the next sweep that is made up for be counted, and says of one that runs
// while the versions are not to be swept.
func (e *env) counted() *int {
	ran := new(int)
	e.m.passedOver = func() {
		if _, now := e.m.Shelf(); !now || !e.m.known() {
			e.T.Error("made up for too soon")
		}
		*ran++
	}
	return ran
}

func TestASweepThatMeetsACheckOfTheFilesIsMadeUpForOnceAfterIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: withSpare(t)})
	e.m.checkFiles()
	if _, now := e.m.Shelf(); now {
		t.Fatal("no check is under way")
	}
	e.sweep()
	e.Settle()
	if e.hasFiles(spareV) || !e.hasFiles(oldV) {
		t.Errorf("after the check %s is there %v, %s, which is in use, %v", spareV, e.hasFiles(spareV), oldV, e.hasFiles(oldV))
	}

	ran := e.counted()
	for range 3 {
		e.Advance(executableCheckInterval)
	}
	if *ran != 1 {
		t.Errorf("made up for %d times over three checks", *ran)
	}
}

// One that runs after it, before the check, leaves nothing to make up for.
func TestASweepThatAnotherOneFollowsIsNotMadeUpFor(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	ran := e.counted()
	e.sweep()
	e.Settle()
	e.Advance(executableCheckInterval)
	if *ran != 0 {
		t.Errorf("made up for %d times", *ran)
	}
}

func TestASweepIsNotMadeUpForDuringAFetchOrARepair(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.m.taking.Store(true)
	ran := e.counted()
	e.Advance(executableCheckInterval)
	if *ran != 0 {
		t.Error("made up for during a fetch")
	}
	e.m.taking.Store(false)
	e.Advance(executableCheckInterval)
	if *ran != 1 {
		t.Errorf("made up for %d times after the fetch", *ran)
	}

	if err := os.Chmod(e.Layout.ClaudeExe(e.m.active), 0o600); err != nil {
		t.Fatal(err)
	}
	ran = e.counted()
	repaired := 0
	e.w.c.On(core.OnNotify(core.NotifyClaudeRepaired, core.Act, func(any) {
		if repaired++; *ran != 0 {
			t.Error("made up for before the repair")
		}
	}))
	e.m.checkFiles()
	e.Settle()
	if repaired != 1 || *ran != 1 {
		t.Errorf("%d repairs, made up for %d times", repaired, *ran)
	}
}

// A sweep that comes before it is known what runs deletes nothing. It is made up for by
// the first check after that is known, of the keeper and of every service.
func TestASweepIsKeptUntilItIsKnownWhatRuns(t *testing.T) {
	t.Parallel()
	for of, stage := range map[string]func(e *env) (known func()){
		"the keeper": func(e *env) func() {
			k := e.Keeper
			e.Keeper = nil // it has not said hello to the warden that starts
			e.Restart()
			return func() { k.Attach(e.W) }
		},
		"a service that still ends": func(e *env) func() {
			e.Keeper.Lingers = true
			e.publish(newV)
			e.updateNow()
			e.Restart()
			return e.Keeper.EndStopped
		},
	} {
		e := newEnv(t, setup{before: withSpare(t)})
		known := stage(e)
		e.sweep()
		e.Settle()
		e.m.checkFiles()
		e.Settle()
		if e.m.known() || !e.hasFiles(spareV) {
			t.Fatalf("%s: known %v, the version is there %v", of, e.m.known(), e.hasFiles(spareV))
		}
		known()
		e.Settle()
		e.m.checkFiles()
		e.Settle()
		if e.hasFiles(spareV) {
			t.Errorf("%s: not made up for once that is known", of)
		}
	}
}

func TestASweepThatIsMadeUpForDeletesNothingThatIsNeeded(t *testing.T) {
	t.Parallel()
	const previous, byHand, ofASet, waits = "2.1.349", "2.1.347", "2.1.345", "2.1.370"
	e := newEnv(t, setup{before: func(l layout.Layout) {
		for _, v := range []string{previous, byHand, ofASet, waits, spareV} {
			plant(t, l, v, content(v))
		}
		set := l.BackupSet("set-20270302T141007Z-0.4.1")
		if err := os.MkdirAll(set, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := switchlog.WriteList(set, &switchlog.List{ID: filepath.Base(set), Versions: switchlog.Versions{Nestbox: "0.4.1", ClaudeCode: ofASet}}); err != nil {
			t.Fatal(err)
		}
	}, world: func(w *world) {
		w.busy["b"] = true
		w.rows = []string{`('` + waits + `', 'verified', '', '', 0, 0)`}
	}})
	e.w.c.Contribute(core.SessionReader(func(*store.Tx) ([]records.SessionRecord, error) {
		return []records.SessionRecord{{ID: "x", Kind: "manual", Claude: byHand}}, nil
	}))
	e.publish(newV)
	e.updateNow() // on trial, since b is busy
	e.m.previous = previous
	if e.m.ro.Over() {
		t.Fatalf("%s is not on trial", newV)
	}
	e.m.checkFiles()
	e.sweep()
	e.Settle()
	for v, is := range map[string]string{oldV: "in use", newV: "on trial", previous: "the previous one", byHand: "of a session opened by hand", ofASet: "named by a set", waits: "which waits for its turn"} {
		if !e.hasFiles(v) {
			t.Errorf("%s, %s, was deleted", v, is)
		}
	}
	if e.hasFiles(spareV) {
		t.Error("the one that nothing needs is still there")
	}
}
