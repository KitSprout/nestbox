package selfupdate

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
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
	if e.nestboxUpdate()["last_outcome"] != outcomeBad {
		t.Fatalf("status %+v", e.nestboxUpdate())
	}
}

func TestWhatTheReleaseSignatureReliesOnIsADeclaredLimit(t *testing.T) {
	d := decl.New(Name)
	(&Module{}).Declare(d)
	if !slices.ContainsFunc(d.Limits(), func(l decl.Limit) bool { return l.Name == "release_signature_relies_on_repository_host" }) {
		t.Fatalf("limits %+v", d.Limits())
	}
}
