package plugin_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
)

// What a session's debug log shows of the lines of hooks: there with one line of
// nestbox's hook, however it ended; missing only where a hook of that session ran and
// its log goes on without one.
func TestTheLogsShowWhetherAVersionWritesTheLinesOfHooks(t *testing.T) {
	const hook, other = "[DEBUG] Hooks: Stop [command hook] (plugin nestbox@inline) finished with status 0 (6ms)", "[DEBUG] CCRClient: Heartbeat sent"
	yes := []core.CapabilitySeen{{Version: "2.1.360", Capability: "hook_lines", Folder: "web", There: true}}
	no := []core.CapabilitySeen{{Version: "2.1.360", Capability: "hook_lines", Folder: "web"}}
	for _, c := range []struct {
		what    string
		session string // whose hook ran; "" for none
		log     []string
		want    []core.CapabilitySeen
	}{
		{"a line of a hook", "cse_1", []string{other, hook}, yes},
		{"none", "cse_1", []string{other}, no},
		{"no hook ran", "", []string{other}, nil},
		{"a hook of another session", "cse_2", []string{other}, nil},
		{"nothing written since", "cse_1", nil, nil},
	} {
		w := newWorld(t, nil, "web")
		var seen []core.CapabilitySeen
		w.s.c.Publish(facts.SetClaudeVersion(ipc.Folder("web"), "2.1.360"))
		w.s.c.On(core.OnNotify(core.NotifyCapabilitySeen, core.Report, func(data any) {
			if s := data.(core.CapabilitySeen); !slices.Contains(seen, s) {
				seen = append(seen, s)
			}
		}))
		stamp := func(at time.Time, s string) string { return at.UTC().Format("2006-01-02T15:04:05.000Z") + " " + s }
		// Of a run before, as when the session was taken up again.
		w.debugLog("web", "debug-cse_1.log", stamp(w.h.Clock.Now().Add(-48*time.Hour), hook), stamp(w.h.Clock.Now().Add(-time.Second), other))
		if c.session != "" {
			w.h.Signal("web", c.session, "Stop", nil)
		}
		for _, l := range c.log {
			w.debugLog("web", "debug-cse_1.log", stamp(w.h.Clock.Now().Add(time.Second), l))
		}
		w.round()
		w.round()
		if !slices.Equal(seen, c.want) {
			t.Errorf("%s: told %+v, want %+v", c.what, seen, c.want)
		}
		if hookBroken(w, "web") {
			t.Errorf("%s: the hook program is marked", c.what)
		}
	}
}

// A log too long to be read whole says nothing of what is missing.
func TestALongLogShowsNothingMissing(t *testing.T) {
	w := newWorld(t, nil, "web")
	told := 0
	w.s.c.Publish(facts.SetClaudeVersion(ipc.Folder("web"), "2.1.360"))
	w.s.c.On(core.OnNotify(core.NotifyCapabilitySeen, core.Report, func(any) { told++ }))
	w.h.Signal("web", "cse_1", "Stop", nil)
	w.debugLog("web", "debug-cse_1.log", w.h.Clock.Now().Add(time.Second).UTC().Format("2006-01-02T15:04:05.000Z")+" [DEBUG] x")
	if err := os.Truncate(filepath.Join(w.h.Layout.ServiceLogs(ipc.Folder("web").Parts()), "debug-cse_1.log"), 1<<20+1); err != nil {
		t.Fatal(err)
	}
	w.round()
	if told != 0 {
		t.Errorf("told %d times", told)
	}
}

// The line of a hook that ran a moment ago may still come.
func TestAHookThatJustRanShowsNothingMissing(t *testing.T) {
	w := newWorld(t, nil, "web")
	told := 0
	w.s.c.Publish(facts.SetClaudeVersion(ipc.Folder("web"), "2.1.360"))
	w.s.c.On(core.OnNotify(core.NotifyCapabilitySeen, core.Report, func(any) { told++ }))
	w.h.Advance(58 * time.Second)
	w.h.Signal("web", "cse_1", "Stop", nil)
	w.debugLog("web", "debug-cse_1.log", w.h.Clock.Now().Add(time.Millisecond).UTC().Format("2006-01-02T15:04:05.000Z")+" [DEBUG] x")
	w.h.Advance(3 * time.Second)
	if told != 0 {
		t.Errorf("told %d times", told)
	}
	w.round()
	if told != 1 {
		t.Errorf("told %d times a minute later", told)
	}
}
