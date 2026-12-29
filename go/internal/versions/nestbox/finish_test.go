package nestbox

import (
	"nestbox/internal/core/coredecl"
	"slices"
	"testing"
	"time"

	"nestbox/internal/core/facts"
	"nestbox/internal/decl"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/versions/items"
)

func TestARetriedBadVersionThatFailsAgainIsListedBadAgainAndNotAskedForByItself(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "check_interval = \"1h\"\n", before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	e.Keeper.Records(ipc.Record{At: e.Clock.Now(), Kind: ipc.RecordRolledBack, Version: "1.1.0", Detail: "no hello"})
	e.Restart()
	e.updateNow()
	if up := e.upgrades(ipc.TypeUpgradeWarden); len(up) != 2 || !up[1].Retry {
		t.Fatalf("upgrade_warden %+v", up)
	}
	// The trial fails again: the keeper rolls back and the warden restarts.
	e.Keeper.Records(ipc.Record{At: e.Clock.Now(), Kind: ipc.RecordRolledBack, Version: "1.1.0", Detail: "no hello"})
	e.Restart()
	if n := len(e.EventsOf("nestbox_rolled_back")); n != 2 {
		t.Fatalf("rolled back events %d", n)
	}
	e.Advance(3 * time.Hour)
	if n := len(e.upgrades(ipc.TypeUpgradeWarden)); n != 2 {
		t.Fatalf("the version was asked for %d times", n)
	}
	if e.nestboxUpdate()["last_outcome"] != coredecl.OutcomeBad {
		t.Fatalf("status %+v", e.nestboxUpdate())
	}
}

func TestWhatTheReleaseSignatureReliesOnIsADeclaredLimit(t *testing.T) {
	d := decl.New(items.Module)
	(&Part{}).Declare(d)
	if !slices.ContainsFunc(d.Limits(), func(l decl.Limit) bool { return l.Name == "release_signature_relies_on_repository_host" }) {
		t.Fatalf("limits %+v", d.Limits())
	}
}

func TestAHostThatSleepsChecksForNestboxByTheCalendar(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{laptop: true, update: "check_interval = \"6h\"\n"})
	first := e.nestboxUpdate()["last_check_at"]
	e.Clock.Sleep(6 * time.Hour)
	e.Advance(time.Minute)
	if again := e.nestboxUpdate()["last_check_at"]; again == first {
		t.Fatalf("no check a minute after a sleep of the check interval: last at %v", again)
	}
}

func TestANestboxCheckThatFallsDueInASleepWhileAnotherRunsWaitsForIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{laptop: true, update: "check_interval = \"6h\"\n"})
	first := e.nestboxUpdate()["last_check_at"]
	e.m.checking = true
	e.Clock.Sleep(8 * time.Hour)
	e.Advance(5 * time.Minute) // a loop kept busy fails the harness
	e.m.checking = false
	e.Advance(time.Minute)
	if again := e.nestboxUpdate()["last_check_at"]; again == first {
		t.Fatalf("no check a minute after the other ended: last at %v", again)
	}
}

func TestAKeeperThatWaitsIsToldByTheCalendar(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{laptop: true, version: "1.1.0"})
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("a"), true))
	e.health("1.0.0", "1.1.0", nil)
	for range 7 { // a laptop awake eight hours a day
		if e.open("keeper_update_delayed") != 0 {
			t.Fatal("told before a week was over")
		}
		e.Advance(8 * time.Hour)
		e.Clock.Sleep(16 * time.Hour)
	}
	e.Advance(time.Hour)
	if e.open("keeper_update_delayed") != 1 {
		t.Fatalf("after a week: %d open", e.open("keeper_update_delayed"))
	}
}
