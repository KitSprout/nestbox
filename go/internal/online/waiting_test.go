package online

import (
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/launchspec"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

// notReady keeps every folder's launch spec from being built, for reason.
type notReady struct{ reason string }

func (*notReady) Name() string       { return "notready" }
func (*notReady) Declare(*decl.Decl) {}
func (n *notReady) Start(c core.Core) error {
	c.Contribute(core.SpecPart(func(_ string, d *core.SpecDraft) {
		if n.reason != "" {
			d.WaitFor(n.reason, "not yet")
		}
	}))
	return nil
}

// A folder that the keeper has never had is shown as starting, with what its launch
// spec waits for; past the time for it that is told as for any folder that is down.
func TestAFolderShowsWhatItsLaunchSpecWaitsFor(t *testing.T) {
	for reason, how := range map[string]string{
		launchspec.WaitsForEnvironment: "waiting for the login shell's environment",
		launchspec.WaitsForSettings:    "waiting for its settings",
	} {
		w, n := &world{}, &notReady{reason}
		m := New(noProcesses(), WithProbe((&netState{}).probe))
		h := coretest.New(t, coretest.Options{Folders: []string{"a"}}, w, n, m)
		w.idle(core.EntryFolder, "a")
		f := &fixture{t: t, h: h, w: w, m: m}
		f.wantState("a", StateStarting, reason)
		h.Advance(minutes(20))
		f.wantState("a", StateStarting, reason)
		if ev := f.open("folder_down", "a"); len(ev) != 1 || ev[0].Fields["how"] != how {
			t.Errorf("%s: the event %+v", reason, ev)
		}
		n.reason = ""
		w.c.Services().InvalidateSpecs()
		h.Settle()
		if h.Keeper.PIDOf(ipc.Folder("a")) == 0 {
			t.Fatalf("%s: it does not start", reason)
		}
		f.wantState("a", StateStarting, "")
		f.online("a")
	}
}

// Nothing could start on this host, and the next warden finds that it can: its
// first service is judged as a new one, soon and not by what was said before.
func TestTheFirstServiceAfterAWaitIsJudgedLikeAnyNewOne(t *testing.T) {
	w := &world{noClaude: true}
	f := newFixture(t, w)
	f.wantState("a", StateNeedsAction, reasonClaudeUnavailable)
	w.noClaude = false
	f.h.Restart()
	f.wantState("a", StateStarting, "")
	f.connect("a")
	f.h.Advance(firstLooks[2])
	f.wantState("a", StateOnline, "")
}
