package core_test

import (
	"slices"
	"strings"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

// betweenHost has the folders web and docs; web has something to do while its service is
// stopped. seen are the states of web's service, as they are told, with "taken" where its
// spec goes to the keeper while it does not run.
func betweenHost(t *testing.T) (h *coretest.Harness, m *testModule, seen *[]string) {
	t.Helper()
	exe := "/c/claude"
	seen = &[]string{}
	m = &testModule{name: "m"}
	m.start = func(c core.Core) error {
		c.Contribute(core.BetweenRuns(func(folder string) bool { return folder == "web" }, func(string) { *seen = append(*seen, "start") }))
		c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
			if folder == "web" {
				d.Args = append(d.Args, exe)
				d.Taken = func() {
					if p, _ := c.Servers().State("web"); p.State != ipc.StateRunning {
						*seen = append(*seen, "taken "+d.Args[len(d.Args)-1])
					}
				}
			}
		}))
		c.On(core.OnService(facts.FactService, decl.HoldsSessions, core.Observe, func(ch facts.Change) {
			if p, ok := ch.New.(ipc.ServiceProc); ok && p.Name == "web" {
				*seen = append(*seen, p.State)
			}
		}))
		return nil
	}
	h = coretest.New(t, coretest.Options{Folders: []string{"web", "docs"}}, exeModule(&exe), m)
	h.Settle()
	*seen = nil
	t.Cleanup(func() { exe = "/c/claude" })
	return h, m, seen
}

func restartOf(h *coretest.Harness, m *testModule, folder string) {
	m.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Restart, Reason: "requested", Now: true})
	h.Settle()
}

func TestARestartWithSomethingToDoInBetweenIsAStopAndAStart(t *testing.T) {
	h, m, seen := betweenHost(t)
	web, docs := h.Keeper.PID("web"), h.Keeper.PID("docs")
	restartOf(h, m, "web")
	if got := h.Keeper.PID("web"); got == web || got == 0 {
		t.Fatalf("pid %d, was %d", got, web)
	}
	got := strings.Join(slices.Compact(*seen), ", ")
	if !strings.HasPrefix(got, "held, taken /c/claude") || !strings.HasSuffix(got, "running") || strings.Contains(got, "exited") {
		t.Errorf("web's service went through %s", got)
	}
	if _, _, holds := h.Keeper.State(); len(holds) != 0 || len(h.W.Holds(ipc.Folder("web"))) != 0 {
		t.Errorf("still held: %v", holds)
	}
	restartOf(h, m, "docs")
	if got := h.Keeper.PID("docs"); got == docs || got == 0 || len(h.Keeper.Sent(ipc.TypeRestart)) != 1 || len(h.Keeper.Sent(ipc.TypeStop)) != 1 {
		t.Errorf("docs, with nothing to do: pid %d, was %d; restarts %v", got, docs, h.Keeper.Sent(ipc.TypeRestart))
	}
}

// The folder is disabled, or the warden ends, while the service stops.
func TestAServiceBetweenTwoRunsGoesByWhatIsWantedByThen(t *testing.T) {
	for _, what := range []string{"disabled", "the warden ends"} {
		h, m, _ := betweenHost(t)
		web := h.Keeper.PID("web")
		h.Keeper.Lingers = true
		restartOf(h, m, "web")
		h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: web, Restarts: 1})
		h.Settle() // a word of the service, which still stops
		if _, _, holds := h.Keeper.State(); len(holds) != 1 {
			t.Fatalf("%s: held for %v", what, holds)
		}
		if what == "disabled" {
			h.SetEnabled("web", false)
			h.Settle()
		} else {
			h.Restart()
		}
		h.Keeper.EndStopped()
		h.Settle()
		got := h.Keeper.PID("web")
		if got != 0 { // one that is stopped with nothing holding it is started by the module that watches the folders
			t.Errorf("%s: pid %d, was %d", what, got, web)
		}
		if _, _, holds := h.Keeper.State(); len(holds) != 0 {
			t.Errorf("%s: held for %v", what, holds)
		}
	}
}

// A start that a module asks for by itself.
func TestWhatIsToBeDoneInBetweenIsDoneBeforeAStart(t *testing.T) {
	h, m, seen := betweenHost(t)
	m.c.Servers().Stop("web")
	h.Settle()
	*seen = nil
	m.c.Servers().Start("web")
	h.Settle()
	if got := strings.Join(slices.Compact(*seen), ", "); got != "start, running" {
		t.Errorf("a start: %s", got)
	}
	m.c.Servers().Start("web")
	h.Settle()
	if got := strings.Join(slices.Compact(*seen), ", "); got != "start, running" {
		t.Errorf("of one that runs: %s", got)
	}
}
