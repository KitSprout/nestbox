package online

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// read tells of a read of the login that began at a time.
func (f *fixture) read(began time.Time, worked bool, organization string) {
	f.w.c.Notify(core.NotifyLoginRead, core.LoginRead{Began: began, Worked: worked, Organization: organization})
	f.h.Settle()
}

func (f *fixture) wantUnder(when, folder, organization string) {
	f.t.Helper()
	if got := f.h.W.Facts().StartedUnder(ipc.Folder(folder)); got != organization {
		f.t.Errorf("%s: %s was started under %q, want %q", when, folder, got, organization)
	}
}

// recordedUnder is what the table has of the folder.
func (f *fixture) recordedUnder(folder string) (organization string) {
	f.t.Helper()
	err := f.w.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT organization FROM online_runtime WHERE folder = ?`, folder).Scan(&organization)
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return organization
}

func TestTheAccountOfAServiceIsThatOfTheFirstReadThatBeganAfterItsStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	if !slices.Contains(f.w.accountChecks, "a") || !slices.Contains(f.w.accountChecks, core.EntryFolder) {
		t.Fatalf("the starts asked for reads for %v", f.w.accountChecks)
	}
	now := f.h.Clock.Now()
	f.read(now.Add(-time.Millisecond), true, "org1")
	f.wantUnder("a read that began before the start", "a", "")
	f.read(now.Add(time.Second), false, "org1")
	f.wantUnder("a read that failed", "a", "")
	f.read(now.Add(2*time.Second), true, "org2")
	f.wantUnder("the first after the start", "a", "org2")
	f.wantUnder("the first after the start", core.EntryFolder, "org2")
	f.read(now.Add(3*time.Second), true, "org3")
	f.wantUnder("a later one", "a", "org2")
	if got := f.recordedUnder("a"); got != "org2" {
		t.Errorf("recorded: %q", got)
	}

	// A run whose predecessor's end was not told.
	p := f.service("a")
	p.PID += 5000
	f.h.Keeper.Report(p)
	f.h.Settle()
	f.wantUnder("another process at once", "a", "")
	f.read(now.Add(4*time.Second), true, "org2")
	f.wantUnder("another process, read", "a", "org2")

	// The next run is of its own, and the answer of a read from before its start comes after it.
	f.h.Advance(time.Minute)
	n, began := len(f.w.accountChecks), f.h.Clock.Now()
	f.h.Advance(time.Second)
	f.h.Keeper.Exit("a", 1)
	f.h.Advance(time.Minute)
	if f.service("a").State != ipc.StateRunning || !slices.Equal(f.w.accountChecks[n:], []string{"a"}) {
		t.Fatalf("%+v, asked for %v", f.service("a"), f.w.accountChecks[n:])
	}
	f.wantUnder("started again", "a", "")
	if got := f.recordedUnder("a"); got != "" {
		t.Errorf("recorded of the run before: %q", got)
	}
	f.read(began, true, "org2")
	f.wantUnder("the answer of a read from before", "a", "")
	f.read(f.h.Clock.Now(), true, "org3")
	f.wantUnder("started again and read", "a", "org3")
	f.wantUnder("a service that went on", core.EntryFolder, "org2")
}

func TestAReadThatNamesNoAccountLeavesThatOfTheServiceUnknown(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.read(f.h.Clock.Now(), true, "")
	f.read(f.h.Clock.Now().Add(time.Hour), true, "org2")
	f.wantUnder("a later login that names one", "a", "")
	f.h.Restart()
	f.read(f.h.Clock.Now(), true, "org2")
	f.wantUnder("the next warden", "a", "")
}

func TestTheAccountOfAServiceOutlivesTheWardenAndNotTheService(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.read(f.h.Clock.Now(), true, "org1")
	f.online("a")
	f.h.Restart()
	f.wantUnder("the same run under the next warden", "a", "org1")
	f.read(f.h.Clock.Now(), true, "org2")
	f.wantUnder("a read by the next warden", "a", "org1")
	f.online("a")
	if got := f.recordedUnder("a"); got != "org1" {
		t.Errorf("recorded by the next warden: %q", got)
	}

	// A run that began while no warden was there is another one.
	f.h.RestartKeeper()
	f.wantUnder("another run", "a", "")
	f.read(f.h.Clock.Now(), true, "org2")
	f.wantUnder("another run, read", "a", "org2")

	f.h.SetEnabled("a", false)
	f.h.Settle()
	f.wantUnder("turned off", "a", "")
	f.h.SetEnabled("a", true)
	f.h.Settle()
	f.read(f.h.Clock.Now(), true, "org2")
	f.wantUnder("turned on again", "a", "org2")
	f.h.RemoveFolder("a")
	f.h.Settle()
	f.wantUnder("removed", "a", "")
}

// The warden ended between the start and the read.
func TestAWardenThatFindsNoAccountRecordedOfARunAsksForIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.w.accountChecks = nil
	f.h.Restart()
	if !slices.Contains(f.w.accountChecks, "a") {
		t.Fatalf("asked for %v", f.w.accountChecks)
	}
	f.read(f.h.Clock.Now(), true, "org1")
	f.wantUnder("read by the next warden", "a", "org1")
}

// A run that an earlier version recorded, which goes on over the update.
func TestARunOfAnEarlierVersionHasNoAccountUntilItsNextStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	err := f.w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE online_runtime SET organization = '', account_waits = 0`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	f.h.Restart()
	f.read(f.h.Clock.Now(), true, "org2")
	f.wantUnder("the run of before", "a", "")
	f.h.Keeper.Exit("a", 1)
	f.h.Advance(time.Minute)
	f.read(f.h.Clock.Now(), true, "org2")
	f.wantUnder("its next start", "a", "org2")
}

func TestAnotherAccountIsOneThatIsKnownAndDiffers(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		started, now string
		other        bool
	}{{"org1", "org2", true}, {"org1", "org1", false}, {"", "org2", false}, {"org1", "", false}, {"", "", false}} {
		f := facts.NewTable()
		f.Apply(facts.SetStartedUnder(ipc.Folder("a"), c.started))
		f.Apply(facts.SetAccount(c.now))
		if got := f.OtherAccount(ipc.Folder("a")); got != c.other {
			t.Errorf("started under %q, in use %q: %v", c.started, c.now, got)
		}
	}
}
