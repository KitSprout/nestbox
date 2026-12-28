package core_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/launchspec"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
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

// Nobody may tell that what a spec waited for is there: it is looked for again
// after a while, and at once when somebody does tell.
func TestASpecThatCannotBeBuiltIsTriedAgain(t *testing.T) {
	h, m := startedKeeper(t, "web")
	web := ipc.Folder("web")
	m.missing = "not there yet"
	h.Keeper.StartAgain()
	h.Keeper.Forgets()
	h.Restart()
	m.wantStarted(t, "while it cannot be built")
	if why := h.W.Facts().WaitsFor(web); why != "claude_unavailable" {
		t.Errorf("it waits for %q", why)
	}
	h.Advance(20 * time.Second)
	m.missing = ""
	h.Advance(9 * time.Second)
	m.wantStarted(t, "before the next try")
	h.Advance(time.Second)
	m.wantStarted(t, "at the next try", "entry /v/1.0.0", "web /v/1.0.0")
	if why := h.W.Facts().WaitsFor(web); why != "" {
		t.Errorf("started, it waits for %q", why)
	}
}

// besides is a module with a service of its own beside the folders'.
type besides struct {
	testModule
	exe, reason string
	builds      int
}

func (b *besides) Declare(d *decl.Decl) {
	d.ServiceKind(decl.ServiceKind{Name: "job", Doc: "A test's."})
}

func (b *besides) Start(c core.Core) error {
	b.c = c
	c.Contribute(core.ServicesBeside(func() []ipc.Service { return []ipc.Service{{Kind: "job", Name: "web"}} }))
	c.Contribute(core.SpecPartOf(decl.OfKind("job"), func(_ ipc.Service, d *core.SpecDraft) {
		b.builds++
		if d.Exe = b.exe; b.reason != "" {
			d.WaitFor(b.reason, "not yet")
		}
	}))
	return nil
}

// A kind that a module declares gets its spec, waits and starts as the folders'
// services do. While its own part is not ready it keeps the folders waiting at a
// keeper's start for nothing but the environment, which they need too.
func TestAServiceOfAnotherKindStartsTheSameWayAndHoldsUpNoFolder(t *testing.T) {
	job := ipc.Service{Kind: "job", Name: "web"}
	for reason, waits := range map[string]bool{launchspec.WaitsForPreparation: false, launchspec.WaitsForEnvironment: true} {
		exe := "/c/claude"
		b := &besides{testModule: testModule{name: "jobs"}, exe: "/x/one"}
		h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), b)
		if h.Keeper.PIDOf(job) == 0 {
			t.Fatal("it does not run")
		}
		b.exe, b.reason = "/x/two", reason
		h.RestartKeeper()
		if runs := h.Keeper.PID("web") != 0; runs == waits {
			t.Errorf("%s: the folder runs: %v", reason, runs)
		}
		h.Advance(31 * time.Second)
		if h.Keeper.PID("web") == 0 {
			t.Errorf("%s: the folder does not run after 31 s", reason)
		}
		b.reason = ""
		b.c.Services().InvalidateSpecs()
		h.Settle()
		if s, _ := h.W.Facts().Service(job); s.State != ipc.StateRunning {
			t.Errorf("%s: it is %+v", reason, s)
		}
	}
}

// The settings files give no reading, and none was in force since the start: the
// folder list is not known, so nothing is made of the defaults and the keeper goes
// on with what it holds. Once they read, all is as they say.
func TestWithoutAReadingOfTheSettingsNothingIsChanged(t *testing.T) {
	exe := "/c/claude"
	m := &testModule{name: "folders", start: func(c core.Core) error {
		c.Publish(facts.SetEnabled(core.EntryFolder, true))
		if _, err := c.SettingsFiles().Reload(); err == nil {
			c.Publish(facts.SetEnabled("web", true))
		}
		return nil
	}}
	h := coretest.New(t, coretest.Options{}, exeModule(&exe), m)
	pid := h.Keeper.PID("web")
	file := h.Layout.HostSettings()
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, []byte("schema = ["), 0o600)); err != nil || pid == 0 {
		t.Fatalf("web runs as %d, %v", pid, err)
	}
	h.Restart()
	h.Advance(5 * time.Minute)
	if got := h.Keeper.PID("web"); got != pid {
		t.Fatalf("web ran as %d and runs as %d", pid, got)
	}
	h.RestartKeeper()
	h.Advance(time.Minute)
	if why := h.W.Facts().WaitsFor(ipc.Folder(core.EntryFolder)); why != launchspec.WaitsForSettings || len(h.Keeper.Services()) != 0 {
		t.Errorf("the entry waits for %q; started were %+v", why, h.Keeper.Services())
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err := m.c.SettingsFiles().Reload(); err != nil {
		t.Fatal(err)
	}
	h.Settle()
	if h.Keeper.PID(core.EntryFolder) == 0 {
		t.Error("with settings again the entry does not start")
	}
}
