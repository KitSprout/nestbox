package core_test

import (
	"testing"

	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

// delayedHost has the folder web, whose service ended by itself and waits for its next
// start. got are the restarts that were told of.
func delayedHost(t *testing.T) (h *coretest.Harness, versions *testModule, got *[]whenidle.Restarting) {
	t.Helper()
	exe := "/c/claude"
	got = &[]whenidle.Restarting{}
	versions = versionModule(&exe)
	h = coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), versions, restartWatcher(got))
	versions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	h.Keeper.Delays = true
	h.Keeper.Exit("web", 1)
	h.Settle()
	if p, _ := h.W.Facts().Service(ipc.Folder("web")); p.State != ipc.StateBackoff {
		t.Fatalf("web does not wait for its next start: %+v", p)
	}
	return h, versions, got
}

// What the user changed ends the wait of a service that ended by itself: it is started once,
// with the new spec, and that is told as a restart. What nestbox has a reason of its own for
// waits for that next start.
func TestAnApplyOnPurposeStartsAServiceThatWaitsForItsNextStart(t *testing.T) {
	for name, c := range map[string]struct{ now, purpose bool }{
		"once idle": {false, true}, "at once": {true, true}, "not asked for": {false, false}, "not asked for, at once": {true, false}} {
		h, versions, got := delayedHost(t)
		restarts := len(h.Keeper.Sent(ipc.TypeRestart))
		versions.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Apply, Name: "switch", Reason: "apply", Now: c.now, OnPurpose: c.purpose})
		h.Settle()
		if runs := h.Keeper.PID("web") != 0; runs != c.purpose {
			t.Errorf("%s: web runs: %v", name, runs)
			continue
		}
		specs, _, _ := h.Keeper.State()
		if p, _ := h.W.Facts().Service(ipc.Folder("web")); specs[ipc.Folder("web")].Exe != "/c/claude-2" || c.purpose && p.SpecID != specs[ipc.Folder("web")].SpecID {
			t.Errorf("%s: web is %+v, its spec %+v", name, p, specs[ipc.Folder("web")])
		}
		want := 0
		if c.purpose {
			want = 1
			last := map[string]int{}
			for i, m := range h.Keeper.Sent("") {
				last[m.Type] = i
			}
			if last[ipc.TypeRestart] < last[ipc.TypeSetState] {
				t.Errorf("%s: it was started before the keeper had the new spec", name)
			}
		}
		if n := len(h.Keeper.Sent(ipc.TypeRestart)) - restarts; n != want || len(*got) != want {
			t.Errorf("%s: %d restarts asked for, told %+v, want %d", name, n, *got, want)
		}
	}
}

// One that is held or disabled, and one whose new spec cannot be built, is not started.
func TestAnApplyOnPurposeStartsNoServiceThatMayNotRun(t *testing.T) {
	for _, why := range []string{"held", "disabled", "no spec"} {
		exe := "/c/claude"
		versions := versionModule(&exe)
		h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), versions)
		h.Keeper.Delays = true
		h.Keeper.Exit("web", 1)
		h.Settle()
		switch why {
		case "held":
			versions.c.Services().Hold(ipc.Folder("web"), "login_invalid")
		case "disabled":
			h.SetEnabled("web", false)
		default:
			exe = ""
		}
		h.Settle()
		versions.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Apply, Name: "same", Reason: "apply", Now: true, OnPurpose: true})
		h.Settle()
		if pid := h.Keeper.PID("web"); pid != 0 {
			t.Errorf("%s: web was started", why)
		}
	}
}

// Another holder starts a server that waits for its next start by the changed spec itself:
// it is asked once.
func TestAnotherHolderIsAskedOnceToStartAServerThatWaits(t *testing.T) {
	for _, now := range []bool{false, true} {
		exe := "/c/claude"
		versions := versionModule(&exe)
		holder := coretest.NewFakeHolder(t, "web")
		h := coretest.New(t, coretest.Options{Folders: []string{"web"}, Holder: holder}, exeModule(&exe), versions)
		versions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
		holder.Fails("web", 1)
		h.Settle()
		holder.Asked()
		versions.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Apply, Name: "switch", Reason: "apply", Now: now, OnPurpose: true})
		h.Settle()
		pid, spec := holder.Runs("web")
		if asked := holder.Asked(); pid == 0 || spec.Exe != "/c/claude-2" || len(asked) != 1 {
			t.Errorf("at once %v: pid %d with %s, asked %q", now, pid, spec.Exe, asked)
		}
	}
}
