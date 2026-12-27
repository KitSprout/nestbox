package selfupdate

import (
	"testing"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/layout"
)

// report tells of folder a's service: the process pid with the launch spec
// spec, started at start as the system says it.
func (e *env) report(pid int, spec string, start time.Time) {
	e.Keeper.Report(ipc.ServiceProc{Folder: "a", State: ipc.StateRunning, PID: pid, PGID: pid, SpecID: spec, Start: start})
}

// restartsOnto counts the restarts of an idle folder after an update when
// each new process runs the plugin of version plugin and the system gives its
// start early too soon.
func restartsOnto(t *testing.T, plugin string, early time.Duration) int {
	t.Helper()
	e := newEnv(t, setup{version: "1.1.0", plugin: func(l layout.Layout) string { return l.NestboxPlugin(plugin) }})
	e.m.st.UpdatedAt, e.m.st.PrevWarden = e.Clock.Now(), "1.0.0"
	spec := e.w.c.Facts().SpecID("a")
	if spec == "" {
		t.Fatal("no launch spec is held for the folder")
	}
	pid := 100
	e.report(pid, "earlier", e.Clock.Now().Add(-time.Hour))
	e.health("1.0.0", "1.0.0", nil)
	for range 20 {
		n := len(e.w.restarts)
		e.Advance(30 * time.Millisecond)
		pid++
		e.report(pid, spec, e.Clock.Now().Add(-early))
		e.Settle()
		if len(e.w.restarts) == n {
			break
		}
	}
	return len(e.w.restarts)
}

// Linux gives a process's start up to a second too early, more after the
// clock was set forward: the start alone would have an idle folder restarted
// again and again.
func TestAnUpdateRestartsAServiceOnceHoweverEarlyItsStartIsGiven(t *testing.T) {
	t.Parallel()
	for _, early := range []time.Duration{0, 300 * time.Millisecond, 600 * time.Millisecond, 990 * time.Millisecond, 5 * time.Second} {
		if n := restartsOnto(t, "1.1.0", early); n != 1 {
			t.Errorf("a start given %v too early: %d restarts, want 1", early, n)
		}
	}
}

func TestAServiceThatRunsThePluginOfTheVersionBeforeIsRestartedForTheUpdate(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", plugin: func(l layout.Layout) string { return l.NestboxPlugin("1.0.0") }})
	e.m.st.UpdatedAt, e.m.st.PrevWarden = e.Clock.Now(), "1.0.0"
	e.report(100, e.w.c.Facts().SpecID("a"), e.Clock.Now().Add(-time.Hour))
	e.health("1.0.0", "1.0.0", nil)
	if len(e.w.restarts) != 1 {
		t.Fatalf("restarts %q", e.w.restarts)
	}
}

// Until the new version's launch specs can be built the keeper starts services
// by those it holds: such a service runs the plugin of the version before,
// however late it started. It is restarted, once, however often it comes back
// with that plugin.
func TestAServiceStartedAfterTheUpdateByAnOldSpecIsRestartedOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", plugin: func(l layout.Layout) string { return l.NestboxPlugin("1.0.0") }})
	e.m.st.UpdatedAt, e.m.st.PrevWarden = e.Clock.Now(), "1.0.0"
	spec := e.w.c.Facts().SpecID("a")
	for pid := 100; pid < 104; pid++ {
		e.Advance(time.Second)
		e.report(pid, spec, e.Clock.Now())
		e.Settle()
		e.health("1.0.0", "1.0.0", nil)
		if len(e.w.restarts) != 1 {
			t.Fatalf("process %d: restarts %q", pid, e.w.restarts)
		}
	}
}
