package core_test

import (
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

// newVersion is a module whose launch specs change between two starts of the
// keeper, as at an update, and may not be ready at once.
type newVersion struct {
	testModule
	exe     string
	missing string
	// disabled is a folder disabled at the warden's start.
	disabled string
	started  []string // the spec's executable of each service that started, by the order of their starts
}

func startedKeeper(t *testing.T, folders ...string) (*coretest.Harness, *newVersion) {
	t.Helper()
	m := &newVersion{exe: "/v/1.0.0"}
	m.name = "launch"
	m.start = func(c core.Core) error {
		for _, f := range append([]string{core.EntryFolder}, folders...) {
			c.Publish(facts.SetEnabled(f, f != m.disabled))
		}
		c.Contribute(core.SpecPart(func(_ string, d *core.SpecDraft) { d.Exe, d.Missing = m.exe, m.missing }))
		c.On(core.OnKeeper(func(msg ipc.Message) {
			if s := msg.Proc; s != nil && s.State == ipc.StateRunning {
				sp, _ := c.Facts().Spec(ipc.Folder(s.Name))
				m.started = append(m.started, s.Name+" "+sp.Exe)
			}
		}))
		return nil
	}
	h := coretest.New(t, coretest.Options{}, m)
	m.started = nil
	return h, m
}

func (m *newVersion) wantStarted(t *testing.T, when string, want ...string) {
	t.Helper()
	if len(m.started) != len(want) {
		t.Fatalf("%s: started %q, want %q", when, m.started, want)
	}
	for i := range want {
		if m.started[i] != want[i] {
			t.Fatalf("%s: started %q, want %q", when, m.started, want)
		}
	}
}

// A keeper that has just started holds the specs of before and runs nothing:
// every service starts with the new spec, the first one too, and only once.
func TestAKeeperThatJustStartedGetsTheNewSpecsForItsFirstStarts(t *testing.T) {
	h, m := startedKeeper(t, "web")
	m.exe = "/v/1.1.0"
	h.RestartKeeper()
	m.wantStarted(t, "after the keeper's start", "entry /v/1.1.0", "web /v/1.1.0")
}

func TestAKeeperThatJustStartedStartsNothingUntilTheSpecsCanBeBuilt(t *testing.T) {
	h, m := startedKeeper(t, "web")
	m.exe, m.missing = "/v/1.1.0", "not read yet"
	h.RestartKeeper()
	h.Advance(2 * time.Second)
	m.wantStarted(t, "while the specs cannot be built")
	m.missing = ""
	m.c.Services().InvalidateSpecs()
	h.Settle()
	m.wantStarted(t, "once they can", "entry /v/1.1.0", "web /v/1.1.0")
}

// The services do not stay off for a spec that cannot be built at all.
func TestAKeeperThatJustStartedStartsWithTheStoredSpecsWhenTheNewOnesDoNotCome(t *testing.T) {
	h, m := startedKeeper(t, "web")
	m.exe, m.missing = "/v/1.1.0", "never"
	h.RestartKeeper()
	h.Advance(time.Minute)
	m.wantStarted(t, "in the end", "entry /v/1.0.0", "web /v/1.0.0")
}

// A keeper that has just started does not say that a disabled folder's
// service is stopped: it still gets the new spec, for when it is enabled.
func TestADisabledFolderHasTheNewSpecWhenItIsEnabledAfterAnUpdate(t *testing.T) {
	h, m := startedKeeper(t, "web")
	m.exe, m.disabled = "/v/1.1.0", "web"
	h.RestartKeeper()
	m.wantStarted(t, "while web is disabled", "entry /v/1.1.0")
	m.c.Publish(facts.SetEnabled("web", true))
	h.Settle()
	m.wantStarted(t, "once it is enabled", "entry /v/1.1.0", "web /v/1.1.0")
}

// A restart that waited for idle is not carried out while the new spec cannot
// be built: the service would start with the one it has, and once more after.
func TestAWaitingRestartIsCarriedOutOnceTheNewSpecCanBeBuilt(t *testing.T) {
	h, m := startedKeeper(t, "web")
	m.exe = "/v/1.1.0"
	m.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	m.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "nestbox_update"})
	h.Settle()
	m.missing = "not read yet"
	h.Restart()
	m.started = nil
	m.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	h.Settle()
	m.wantStarted(t, "while the spec cannot be built")
	m.missing = ""
	h.Advance(2 * time.Second)
	m.wantStarted(t, "once it can", "web /v/1.1.0")
}
