package nestbox

import (
	"nestbox/internal/api"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/jobs"
	"nestbox/internal/extension"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

// job says that a login renewal or a backup, which a restart would end, runs
// or is over.
func (e *env) job(name string, on bool) {
	e.w.jobs.Set(name, on)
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
	e.job("login_renewal", true)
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
	e.job("login_renewal", true)
	e.updateNow()
	e.updateNow()
	e.Advance(2 * time.Hour)
	e.wantUpgrades("during the renewal", before)
	e.job("login_renewal", false)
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
	e.job("login_renewal", false)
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
	e.job("login_renewal", false)
	e.job("backup", false)
	e.wantUpgrades("in off mode", 0)
}

func TestInOffModeUpdateNowsNewWardenWaitsForARenewalToo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.job("login_renewal", true)
	e.updateNow()
	e.wantUpgrades("during the renewal", 0)
	e.job("login_renewal", false)
	e.wantUpgrades("after it", 1)
}

func TestANewWardenThatWaitsIsForgottenWhenALaterCheckFindsItMayNotRun(t *testing.T) {
	t.Parallel()
	e := heldUpdate(t)
	if err := e.install("notes", extension.Record{}); err != nil { // 1.1.0 has a command of that name
		t.Fatal(err)
	}
	e.Advance(time.Hour)
	if u := e.nestboxUpdate(); u["last_outcome"] != api.OutcomeWaiting {
		t.Fatalf("nestbox_update %+v", u)
	}
	e.job("login_renewal", false)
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

// A login renewal or a backup asked for while a new version is on trial waits for its end;
// one that is asked for while the new keeper waits for idle folders begins.
func TestATrialIsAJobThatTheOthersWaitFor(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	e.binAt("1.0.0")
	runs := func(when string, want bool) {
		t.Helper()
		if got := core.JobRuns(e.w.c, jobs.Switch); got != want {
			t.Errorf("%s: %v, want %v", when, got, want)
		}
	}
	e.busy(true, "a")
	e.health("1.0.0", "1.0.0", nil)
	runs("the warden is on trial", true)
	told := e.w.jobsTold
	e.health("1.0.0", "1.1.0", nil)
	runs("the keeper waits for a folder at work", false)
	if e.w.jobsTold == told {
		t.Error("the others were not told of its end")
	}
	e.busy(false, "a")
	runs("the keeper is asked for its trial", true)
	e.health("1.1.0", "1.1.0", &ipc.KeeperTrial{Version: "1.1.0", Attempts: 1})
	runs("the keeper is on trial", true)
	e.health("1.1.0", "1.1.0", nil)
	runs("after it", false)

	r := newEnv(t, setup{version: "1.1.0"})
	r.binAt("1.0.0")
	r.Keeper.Refuse = &ipc.Message{Code: ipc.CodeBadVersion, Error: "no"}
	r.health("1.0.0", "1.1.0", nil)
	if core.JobRuns(r.w.c, jobs.Switch) {
		t.Error("a trial that the keeper refused is still waited for")
	}
}

// Neither the new warden nor the restarts for the new plugin come during another job, a
// usage read among them; each says in its form for what it waits.
func TestAnUpdateByATrialWaitsForEachJob(t *testing.T) {
	t.Parallel()
	for _, job := range []string{jobs.LoginRenewal, jobs.Backup, jobs.UsageRead} {
		e := newEnv(t, setup{update: "check_interval = \"1h\"\n"})
		e.job(job, true)
		e.site.Publish("1.1.0", script("1.1.0"))
		e.Advance(150 * time.Minute)
		e.wantUpgrades(job, 0)
		e.job(job, false)
		e.wantUpgrades("after "+job, 1)
	}
}

// The services take the new plugin once they are idle and no job of another module runs.
func TestTheRestartsForTheNewPluginWaitForAJob(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{})
	e.job(jobs.UsageRead, true)
	e.busy(false, "a", core.EntryFolder)
	e.health("1.0.0", "1.1.0", nil)
	e.wantRestarts("during a usage read")
	if s := e.m.Versions().Switch; s != nil && s.WaitingFor != jobs.UsageRead {
		t.Errorf("it says that it waits for %q", s.WaitingFor)
	}
	e.job(jobs.UsageRead, false)
	if len(e.w.restarts) != 2 {
		t.Errorf("after it: %q", e.w.restarts)
	}
}

// Before the keeper has said what runs, this warden may be on trial, so a job waits. A trial
// that is stable replaces nothing, also where bin/nestbox cannot be moved, and a switch that
// waits for idle folders lets one run.
func TestWhenASwitchIsAJobForTheOthers(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{silent: true})
	if !core.JobRuns(e.w.c, jobs.Switch) {
		t.Error("a job would begin before the keeper has said what runs")
	}
	told := e.w.jobsTold
	e.W.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHello, Version: "1.0.0", KnownGoodWarden: "1.0.0"})
	e.Settle()
	if core.JobRuns(e.w.c, jobs.Switch) || e.w.jobsTold == told {
		t.Errorf("after the hello: told %d times", e.w.jobsTold-told)
	}
	s := newEnv(t, setup{version: "1.1.0"})
	s.health("1.1.0", "1.1.0", &ipc.KeeperTrial{Version: "1.1.0", Attempts: 1, Stable: true})
	if core.JobRuns(s.w.c, jobs.Switch) {
		t.Error("a stable trial is still waited for")
	}
	w := newEnv(t, setup{})
	j := journalAt(switchlog.KindRolling, switchlog.CallerUpdate, switchlog.StageServices)
	w.SwitchGoesTo(j)
	if !core.JobRuns(w.w.c, jobs.Switch) {
		t.Error("a switch under way is no job")
	}
	told = w.w.jobsTold
	j.WaitingFor = &switchlog.Waiting{What: switchlog.WaitIdle, Folders: []string{"a"}}
	w.SwitchGoesTo(j)
	if core.JobRuns(w.w.c, jobs.Switch) || w.w.jobsTold == told {
		t.Error("one that waits for idle folders holds the others back, or they are not told")
	}
}
