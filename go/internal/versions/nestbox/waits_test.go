package nestbox

import (
	"nestbox/internal/api"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/jobs"
	"nestbox/internal/coretest"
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
	if n := len(e.tried()); n != want {
		e.T.Fatalf("%s: an update handed over %d times, want %d", when, n, want)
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
	e.returned()
	return e
}

func TestABadVersionAskedForDuringARenewalIsStillTriedOnceMoreAfterLaterChecks(t *testing.T) {
	t.Parallel()
	e := badVersion(t)
	before := len(e.tried())
	e.job("login_renewal", true)
	e.updateNow()
	e.updateNow()
	e.Advance(2 * time.Hour)
	e.wantUpgrades("during the renewal", before)
	e.job("login_renewal", false)
	e.wantUpgrades("after it", before+1)
}

// A keeper that does not take an update leaves the version as it was: it is handed over
// again with a later check, and told once for each reason.
func TestAnUpdateTheKeeperRefusesIsHandedOverAgainAndToldOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "check_interval = \"1h\"\n"})
	e.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeSwitch: {Code: switchlog.CodeNotRecorded, Error: "the journal could not be read"}}
	e.site.Publish("1.1.0", script("1.1.0"))
	e.Advance(3 * time.Hour)
	if n, told := len(e.tried()), e.rolledBackEvents(); n < 2 || len(told) != 1 || told[0]["code"] != switchlog.CodeNotRecorded || told[0]["from"] != "1.0.0" {
		t.Fatalf("handed over %d times, told %v", n, told)
	}
	if v := e.m.vers["1.1.0"]; v == nil || v.State != items.Verified {
		t.Fatalf("record %+v", v)
	}
	e.Keeper.Refusals = nil
	n := len(e.tried())
	e.updateNow()
	e.wantUpgrades("asked for", n+1)
}

func TestTheNewWardenWaitsForTheEndOfARenewalAndOfABackup(t *testing.T) {
	t.Parallel()
	e := heldUpdate(t)
	e.wantUpgrades("while both run", 0)
	e.job("login_renewal", false)
	e.wantUpgrades("while the backup runs", 0)
	e.job("backup", false)
	e.wantUpgrades("once both are over", 1)
	if j := e.handed()[0]; j.To != "1.1.0" || j.Stage != switchlog.StageWarden || j.Trial == nil || j.WaitingFor != nil {
		t.Fatalf("handed over %+v", j)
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
	e.health("1.0.0", "1.1.0")
	e.wantRestarts("while a is busy", core.EntryFolder)
	e.busy(false, "a")
	e.wantRestarts("once a is idle", core.EntryFolder, "a")
	if b := e.m.behind(); len(b) != 0 {
		t.Fatalf("behind: %q", b)
	}
}

// A login renewal or a backup asked for while a new version is on trial waits for its end;
// one that is asked for while the new keeper waits for idle folders begins.
func TestATrialIsAJobThatTheOthersWaitFor(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", journal: journalAt(switchlog.KindRolling, switchlog.CallerAutomatic, switchlog.StageWarden)})
	runs := func(when string, want bool) {
		t.Helper()
		if got := core.JobRuns(e.w.c, jobs.Switch); got != want {
			t.Errorf("%s: %v, want %v", when, got, want)
		}
	}
	e.busy(true, "a")
	runs("the warden is on trial", true)
	told := e.w.jobsTold
	e.SwitchGoesTo(atServices())
	runs("the keeper waits for a folder at work", false)
	if e.w.jobsTold == told {
		t.Error("the others were not told of its end")
	}
	for _, stage := range []string{switchlog.StageKeeper, switchlog.StageStart} {
		j := atServices()
		j.WaitingFor = nil
		j.Begin(stage, e.Clock.Now())
		e.SwitchGoesTo(j)
		runs("in the stage "+stage, true)
	}
	j := atServices()
	j.End(switchlog.OutcomeDone, "", "", e.Clock.Now())
	e.SwitchGoesTo(j)
	runs("after it", false)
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
	e.health("1.0.0", "1.1.0")
	e.wantRestarts("during a usage read")
	if s := e.m.Versions().Switch; s != nil && s.WaitingFor != jobs.UsageRead {
		t.Errorf("it says that it waits for %q", s.WaitingFor)
	}
	e.job(jobs.UsageRead, false)
	if len(e.w.restarts) != 2 {
		t.Errorf("after it: %q", e.w.restarts)
	}
}

// Before the keeper has said what runs, this warden may be on trial, so a job waits. A
// switch that waits for idle folders lets one run.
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

// While a service is judged on another Claude Code no switch of nestbox restarts it once
// more: neither an update, by itself or asked for, nor an install is handed over.
func TestASwitchOfNestboxWaitsForTheJudgingOfAClaudeCode(t *testing.T) {
	t.Parallel()
	for _, asked := range []bool{false, true} {
		e := newEnv(t, setup{update: hourly})
		e.w.judging = true
		e.site.Publish("1.1.0", script("1.1.0"))
		if asked {
			e.updateNow()
		} else {
			e.Advance(time.Hour)
		}
		e.wantUpgrades("while it is judged", 0)
		if s := e.m.Versions().Switch; s == nil || s.Stage != switchlog.StageCheck || s.WaitingFor != jobs.Switch {
			t.Errorf("asked for %v: shown %+v", asked, s)
		}
		if r := e.Call(coretest.Terminal(), true, opSwitchBegin, map[string]string{"journal": e.Layout.SwitchJournal()}); r.WaitingFor != jobs.Switch {
			t.Errorf("an install is answered %+v", r)
		}
		e.w.judging = false
		e.w.judged()
		e.Settle()
		e.wantUpgrades("once it is judged", 1)
	}
}

// The Claude Code that is judged may be the one that an update needs: that is asked for at
// once, and only then the judging waited for.
func TestAnUpdateThatNeedsAClaudeCodeAsksForItWhileOneIsJudged(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, needsClaude("1.1.0"))
	e.w.judging = true
	e.updateNow()
	if e.w.wanted == nil {
		t.Fatalf("not asked for: %+v", e.progress())
	}
	e.w.cut = []string{"b"}
	e.w.wanted.Begin()
	if got := e.progress().Interrupts; len(got) != 1 || got[0] != "b" {
		t.Errorf("interrupted %q", got)
	}
}
