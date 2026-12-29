package claude

import (
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/ipc"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

// failsInTheEntry has the new version come into a, then into b, and fail in the entry,
// so that a and b are to go back. before is called right before it fails.
func (e *env) failsInTheEntry(before func()) {
	e.T.Helper()
	e.w.badIn["entry"] = "down"
	e.passFirst()
	if !e.runsNew("a") || !e.runsNew("b") || e.m.ro.Moving != "entry" {
		e.T.Fatalf("before the entry fails: %+v", e.m.ro)
	}
	before()
	e.Advance(api.OnlineWait)
	if s := e.versionState(newV); s != items.Bad || e.m.ro.Stage != rollout.Back && !e.m.ro.Over() {
		e.T.Fatalf("once it failed: state %q, %+v", s, e.m.ro)
	}
}

// A service's launch spec cannot be built when it is to go back: it runs on with the
// version that failed, so the way back is not over. It is ordered again, and one
// restart brings the version before once the spec is there.
func TestTheWayBackIsNotOverWhileAServiceRunsTheVersionThatFailed(t *testing.T) {
	t.Parallel()
	for _, now := range []bool{false, true} {
		e := newEnv(t, setup{world: func(w *world) {
			if now {
				w.update = "restart = \"now\"\n"
			}
		}})
		e.failsInTheEntry(func() { e.w.lacks["a"] = true })
		e.Advance(10 * api.OnlineWait)
		if e.m.ro.Over() || !e.runsNew("a") || e.w.starts["a"] != 2 || e.runsNew("b") || e.runsNew("entry") {
			t.Fatalf("at once %v: without a spec: a started %d times, %+v", now, e.w.starts["a"], e.m.ro)
		}
		delete(e.w.lacks, "a")
		e.Advance(2 * api.OnlineWait)
		if !e.m.ro.Over() || e.runsNew("a") || e.w.starts["a"] != 3 || e.w.starts["b"] != 3 || len(e.EventsOf("version_rolled_back")) != 1 {
			t.Fatalf("at once %v: with a spec: a started %d times, b %d, %+v", now, e.w.starts["a"], e.w.starts["b"], e.m.ro)
		}
	}
}

// A service that keeps ending on the version that failed is started on it again and
// again, until its spec is replaced.
func TestTheWayBackWaitsForAServiceThatDoesNotRun(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	one := 1
	e.failsInTheEntry(func() {
		e.w.lacks["a"] = true
		e.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateBackoff, ExitCode: &one})
		e.Settle()
	})
	e.Advance(4 * api.OnlineWait)
	if e.m.ro.Over() || !e.runsNew("a") {
		t.Fatalf("over while a would start on the version that failed: %+v", e.m.ro)
	}
	delete(e.w.lacks, "a")
	e.Advance(2 * api.OnlineWait)
	if !e.m.ro.Over() || e.runsNew("a") {
		t.Fatalf("with a spec: %+v", e.m.ro)
	}
}

// The way back goes on after the warden is replaced, whichever step it is at, and
// each service is started once for it.
func TestTheWayBackGoesOnAfterAWardenRestartAtEachStep(t *testing.T) {
	t.Parallel()
	for name, at := range map[string]struct {
		before, after func(*env) // before the version fails; after the warden was replaced
	}{
		"ordered, the folder is busy": {func(e *env) { e.w.setBusy("a", true); e.Settle() }, func(e *env) { e.w.setBusy("a", false) }},
		"the service still ends":      {func(e *env) { e.Keeper.Lingers = true }, func(e *env) { e.Keeper.EndStopped() }},
		"no spec could be built":      {func(e *env) { e.w.lacks["a"] = true }, func(e *env) { delete(e.w.lacks, "a") }},
	} {
		e := newEnv(t, setup{})
		e.failsInTheEntry(func() { at.before(e) })
		for range 2 {
			e.restartWarden()
			if e.m.ro.Over() {
				t.Errorf("%s: over after a restart of the warden", name)
			}
		}
		at.after(e)
		e.Settle()
		e.Advance(3 * api.OnlineWait)
		if !e.m.ro.Over() || e.runsNew("a") || e.w.starts["a"] != 3 || e.versionState(newV) != items.Bad || len(e.EventsOf("version_rolled_back")) != 1 {
			t.Errorf("%s: a started %d times, state %q, %+v", name, e.w.starts["a"], e.versionState(newV), e.m.ro)
		}
	}
}

// A folder that is turned off, or whose service is held, has none to bring back.
func TestTheWayBackDoesNotWaitForAFolderWithoutAService(t *testing.T) {
	t.Parallel()
	for name, gone := range map[string]func(*env){
		"removed": func(e *env) { e.w.remove("a") },
		"held": func(e *env) {
			e.w.c.Services().Hold(ipc.Folder("a"), "test")
			e.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateStopped})
		},
	} {
		e := newEnv(t, setup{world: func(w *world) { w.list = []string{"a"} }})
		e.failsInTheEntry(func() { e.w.lacks["a"] = true })
		e.Advance(2 * api.OnlineWait)
		if e.m.ro.Over() {
			t.Fatalf("%s: over before: %+v", name, e.m.ro)
		}
		gone(e)
		e.Settle()
		e.Advance(2 * api.OnlineWait)
		if !e.m.ro.Over() {
			t.Errorf("%s: %+v", name, e.m.ro)
		}
	}
}
