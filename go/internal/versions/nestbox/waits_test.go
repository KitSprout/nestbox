package nestbox

import (
	"nestbox/internal/core/coredecl"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/extension"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/versions/items"
)

// job says that a login renewal or a backup, which a restart would end, runs
// or is over.
func (e *env) job(name string, on bool) {
	e.w.c.Publish(facts.SetRestartBlock(name, on))
	e.Settle()
}

func (e *env) wantUpgrades(when string, want int) {
	e.T.Helper()
	if n := len(e.upgrades(ipc.TypeUpgradeWarden)); n != want {
		e.T.Fatalf("%s: upgrade_warden sent %d times, want %d", when, n, want)
	}
}

// heldUpdate is a host on 1.0.0 whose check found 1.1.0 during a login
// renewal and a backup.
func heldUpdate(t *testing.T) *env {
	t.Helper()
	e := newEnv(t, setup{update: "check_interval = \"1h\"\n"})
	e.holdUpdate()
	return e
}

func (e *env) holdUpdate() {
	e.T.Helper()
	e.job("login", true)
	e.job("backup", true)
	e.site.Publish("1.1.0", script("1.1.0"))
	e.Advance(150 * time.Minute)
	if v := e.m.vers["1.1.0"]; v == nil || v.State != items.Verified {
		e.T.Fatalf("1.1.0 was not placed: %+v", v)
	}
}

// badVersion is a host on 1.0.0 whose keeper rolled 1.1.0 back.
func badVersion(t *testing.T) *env {
	t.Helper()
	e := newEnv(t, setup{update: "check_interval = \"1h\"\n", before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	e.Keeper.Records(ipc.Record{At: e.Clock.Now(), Kind: ipc.RecordRolledBack, Version: "1.1.0", Detail: "no hello"})
	e.Restart()
	return e
}

func TestABadVersionAskedForDuringARenewalIsStillTriedOnceMoreAfterLaterChecks(t *testing.T) {
	t.Parallel()
	e := badVersion(t)
	before := len(e.upgrades(ipc.TypeUpgradeWarden))
	e.job("login", true)
	e.updateNow()
	e.updateNow()
	e.Advance(2 * time.Hour)
	e.wantUpgrades("during the renewal", before)
	e.job("login", false)
	if up := e.upgrades(ipc.TypeUpgradeWarden); len(up) != before+1 || !up[before].Retry {
		t.Fatalf("upgrade_warden %+v", up[before:])
	}
}

// The keeper refuses a version on its bad list when the request does not say
// that it is to be tried again: it counts as bad then, and update now asks
// for it anew.
func TestAWardenTheKeeperHasOnItsBadListIsRecordedBad(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "check_interval = \"1h\"\n"})
	e.Keeper.Refuse = &ipc.Message{Code: ipc.CodeBadVersion, Error: "version 1.1.0 failed before"}
	e.site.Publish("1.1.0", script("1.1.0"))
	e.Advance(2 * time.Hour)
	if v := e.m.vers["1.1.0"]; v == nil || v.State != items.Bad {
		t.Fatalf("record %+v", v)
	}
	e.updateNow()
	if up := e.upgrades(ipc.TypeUpgradeWarden); len(up) == 0 || !up[len(up)-1].Retry {
		t.Fatalf("upgrade_warden %+v", up)
	}
}

func TestTheNewWardenWaitsForTheEndOfARenewalAndOfABackup(t *testing.T) {
	t.Parallel()
	e := heldUpdate(t)
	e.wantUpgrades("while both run", 0)
	e.job("login", false)
	e.wantUpgrades("while the backup runs", 0)
	e.job("backup", false)
	e.wantUpgrades("once both are over", 1)
	if up := e.upgrades(ipc.TypeUpgradeWarden)[0]; up.Version != "1.1.0" || up.Exe != e.Layout.NestboxExe("1.1.0") || up.TrialTime == nil {
		t.Fatalf("upgrade_warden %+v", up)
	}
	e.job("backup", true)
	e.job("backup", false)
	e.wantUpgrades("after a later backup", 1)
}

func TestANewWardenThatWaitsIsNotTriedOnceTheModeIsOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "check_interval = \"1h\"\n"})
	e.site.Publish("1.0.0", script("1.0.0"))
	e.updateNow() // once asked for by hand, before there was a newer version
	e.holdUpdate()
	e.w.set("nestbox = \"off\"")
	e.Settle()
	e.job("login", false)
	e.job("backup", false)
	e.wantUpgrades("in off mode", 0)
}

func TestInOffModeUpdateNowsNewWardenWaitsForARenewalToo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.job("login", true)
	e.updateNow()
	e.wantUpgrades("during the renewal", 0)
	e.job("login", false)
	e.wantUpgrades("after it", 1)
}

func TestANewWardenThatWaitsIsForgottenWhenALaterCheckFindsItMayNotRun(t *testing.T) {
	t.Parallel()
	e := heldUpdate(t)
	if err := extension.Save(e.Layout, "notes", extension.Record{}); err != nil { // 1.1.0 has a command of that name
		t.Fatal(err)
	}
	e.Advance(time.Hour)
	if u := e.nestboxUpdate(); u["last_outcome"] != coredecl.OutcomeWaiting {
		t.Fatalf("nestbox_update %+v", u)
	}
	e.job("login", false)
	e.job("backup", false)
	e.wantUpgrades("with the clash", 0)
}

func TestInOffModeTheServicesStillComeOntoTheInstalledVersion(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{update: "nestbox = \"off\"\n"})
	e.busy(true, "a")
	e.health("1.0.0", "1.1.0", nil)
	e.wantRestarts("while a is busy", core.EntryFolder)
	e.busy(false, "a")
	e.wantRestarts("once a is idle", core.EntryFolder, "a")
	if b := e.m.behind(); len(b) != 0 {
		t.Fatalf("behind: %q", b)
	}
	if n := len(e.upgrades(ipc.TypeUpgradeKeeper)); n != 0 {
		t.Fatalf("off mode replaced the keeper %d times", n)
	}
}
