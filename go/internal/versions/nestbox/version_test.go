package nestbox

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/coretest"
	"nestbox/internal/extension"
	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

func (e *env) look() *api.NestboxVersions {
	e.T.Helper()
	done := false
	e.m.Look(func() { done = true })
	e.Settle()
	if !done {
		e.T.Fatal("not told of the end")
	}
	return e.m.Versions()
}

// An update that the keeper carries out without a journal is the last switch too, also where
// the journal of an earlier one is still there; that one's end is not told once more.
func TestAnUpdateWithoutAJournalIsTheLastSwitch(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	e.binAt("1.0.0")
	e.ended("sw-1", func(j *switchlog.Journal) {
		j.From, j.To = "0.9.0", "1.0.0"
		j.End(switchlog.OutcomeReturned, switchlog.CodeStartFailed, "why", coretest.Start)
	})
	e.Restart()
	if l := e.m.Versions().LastSwitch; l == nil || l.From != "0.9.0" || l.Outcome != "returned" || l.Detail != "why" {
		t.Fatalf("by the journal: %+v", l)
	}
	told := len(e.rolledBackEvents())
	by := &switchlog.Asker{Type: switchlog.AskedByTerminal}
	e.m.giveOpts("1.1.0", coredecl.UpdateArgs{}, by)
	e.Advance(time.Hour)
	e.health("1.1.0", "1.1.0", &ipc.KeeperTrial{Version: "1.1.0", Attempts: 1, Stable: true})
	for _, when := range []string{"after it", "after a restart"} {
		if l := e.m.Versions().LastSwitch; l == nil || l.From != "1.0.0" || l.To != "1.1.0" || l.Outcome != "done" || l.At == "" || l.AskedBy == nil || l.AskedBy.Type != "terminal" {
			t.Errorf("%s: %+v", when, l)
		}
		if n := len(e.rolledBackEvents()); n != told {
			t.Errorf("%s: %d events, before it %d", when, n, told)
		}
		e.Restart()
	}
	// The next one with a journal takes its place.
	e.ended("sw-2", end(switchlog.OutcomeDone, "", ""))
	e.Restart()
	if l := e.m.Versions().LastSwitch; l == nil || l.To != "1.1.0" || l.AskedBy != nil {
		t.Errorf("a later one with a journal: %+v", l)
	}
}

func TestAVersionThatIsRolledBackIsTheLastSwitch(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.binAt("1.0.0")
	e.rolledBack("1.1.0")
	if l := e.m.Versions().LastSwitch; l == nil || l.From != "1.0.0" || l.To != "1.1.0" || l.Outcome != "returned" || l.Stage != "warden" || l.Detail != "ended" || l.AskedBy != nil {
		t.Errorf("the warden: %+v", l)
	}
	k := newEnv(t, setup{version: "1.1.0"})
	k.binAt("1.0.0")
	k.rolledBack("1.1.0")
	if l := k.m.Versions().LastSwitch; l == nil || l.From != "1.0.0" || l.To != "1.1.0" || l.Outcome != "failed" || l.Stage != "keeper" {
		t.Errorf("the keeper: %+v", l)
	}
}

// What a check found out by fetching a release is not forgotten by a look, which fetches
// nothing.
func TestALookKeepsWhyAReleaseWaitsForAnExtension(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	if err := e.install("notes", extension.Record{}); err != nil {
		t.Fatal(err)
	}
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0")) // it has a command of that name
	e.Advance(time.Hour)
	if v := e.look(); v.Outcome != api.OutcomeWaiting || v.Reason != api.ReasonExtension || v.Available != "1.1.0" {
		t.Errorf("%+v", v)
	}
	publish(e.site, info("1.2.0", "1.0.0", "1.0.0"))
	if v := e.look(); v.Outcome != api.OutcomeNewVersion || v.Available != "1.2.0" {
		t.Errorf("a later release: %+v", v)
	}
}

func TestTheNewKeeperNamesWhatItWaitsFor(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	e.binAt("1.0.0")
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("a"), true))
	e.health("1.0.0", "1.1.0", nil)
	if s := e.m.Versions().Switch; s == nil || s.Stage != "keeper" || s.WaitingFor != "idle" || !slices.Equal(s.Folders, []string{"a"}) || s.Since == "" {
		t.Errorf("a folder at work: %+v", s)
	}
	e.job("login_renewal", true)
	if s := e.m.Versions().Switch; s == nil || s.WaitingFor != jobs.LoginRenewal || len(s.Folders) != 0 {
		t.Errorf("a login renewal beside it: %+v", s)
	}
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("a"), false))
	e.Settle()
	if s := e.m.Versions().Switch; s == nil || s.WaitingFor != jobs.LoginRenewal || len(s.Folders) != 0 {
		t.Errorf("the login renewal alone: %+v", s)
	}
}

func TestAPreparedUpdateNamesTheJobItWaitsFor(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	e.job("backup", true)
	e.updateRun(coredecl.UpdateArgs{})
	if v := e.m.Versions(); v.Switch == nil || v.Switch.To != "1.1.0" || v.Switch.WaitingFor != "backup" || v.Outcome != "switching" {
		t.Fatalf("%+v, %+v", v, v.Switch)
	}
	checked := e.m.st.LastCheck
	e.Advance(time.Second)
	if e.look(); !e.m.st.LastCheck.Equal(checked) {
		t.Error("a look was made while an update is prepared")
	}
}

func TestAnUpdateAskedForDuringALookIsMadeAfterIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly + "nestbox = \"off\"\n"})
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
	done := false
	e.m.Look(func() { done = true })
	e.updateRun(coredecl.UpdateArgs{})
	if !done || len(e.upgrades(ipc.TypeUpgradeWarden)) != 1 {
		t.Errorf("told %v, tried %v", done, e.tried())
	}
}

func TestALookRecordsARefusedRelease(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
	e.site.SetAsset("1.1.0", "SHA256SUMS.sig", []byte("no signature"))
	v := e.look()
	if x := e.m.vers["1.1.0"]; v.Outcome != api.OutcomeRefused || v.Reason == "" || x == nil || x.State != items.Refused {
		t.Errorf("%+v, row %+v", v, x)
	}
}

// A folder that is held keeps the earlier version until its hold ends.
func TestAFolderOnTheEarlierVersionIsNamedWithItsHold(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{})
	e.busy(true, "a")
	e.health("1.0.0", "1.0.0", nil)
	e.w.c.Services().Hold(ipc.Folder("a"), "login_invalid")
	e.Settle()
	v := e.m.Versions()
	i := slices.IndexFunc(v.FoldersOnOtherVersion, func(o api.OtherVersion) bool { return o.Folder == "a" })
	if b, _ := json.Marshal(v.FoldersOnOtherVersion); i < 0 || v.FoldersOnOtherVersion[i].Version != "1.0.0" || v.FoldersOnOtherVersion[i].Hold != "login_invalid" {
		t.Errorf("%s", b)
	}
}

// Once the warden has proved itself the services take the new plugin when they are idle, and
// after them the keeper is tried.
func TestTheServicesComeBetweenTheWardenAndTheKeeper(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{})
	e.binAt("1.0.0")
	e.busy(true, "a")
	e.health("1.0.0", "1.0.0", nil)
	if s := e.m.Versions().Switch; s == nil || s.Stage != "warden" {
		t.Errorf("the warden on trial: %+v", s)
	}
	e.health("1.0.0", "1.1.0", nil)
	if s := e.m.Versions().Switch; s == nil || s.Stage != "services" || s.WaitingFor != "idle" || !slices.Equal(s.Folders, []string{"a"}) {
		t.Errorf("a service still on the version before: %+v", s)
	}
	e.busy(false, "a")
	if s := e.m.Versions().Switch; s == nil || s.Stage != "keeper" {
		t.Errorf("every service on the new one: %+v", s)
	}
}

// A sweep that a check kept from running runs once that has ended, one time, and none runs
// while a check does.
func TestASweepThatMeetsACheckRunsOnceItHasEnded(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly + "nestbox = \"off\"\n"})
	e.Settle()
	ran := 0
	e.m.Look(func() {})
	if _, now := e.m.Shelf(); now {
		t.Fatal("no check is under way")
	}
	e.m.SweepLater(func() {
		if _, now := e.m.Shelf(); !now {
			t.Error("run during a check")
		}
		ran++
	})
	e.Settle()
	e.m.Look(func() {})
	e.Settle()
	if ran != 1 {
		t.Errorf("run %d times", ran)
	}

	// Before the keeper's hello nothing is known of what runs: it waits for that too.
	e = newEnv(t, setup{silent: true, update: "nestbox = \"off\"\n"})
	ran = 0
	e.m.SweepLater(func() { ran++ })
	e.m.repairCheck()
	e.Settle()
	if ran != 0 {
		t.Error("run before the keeper said what runs")
	}
	coretest.NewFakeKeeper(t).Attach(e.W)
	e.Settle()
	if ran != 1 {
		t.Errorf("run %d times after the keeper's hello", ran)
	}
}
