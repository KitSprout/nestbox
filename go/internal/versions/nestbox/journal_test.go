package nestbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/placing"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysinfo"
	"nestbox/internal/versions/items"
)

// atServices is the journal of an update by itself in the stage in which the services
// come over, once its keeper waits for idle folders and the first service has passed.
func atServices() *switchlog.Journal {
	j := atFirst()
	j.Canary = &switchlog.Canary{OK: true}
	return j
}

// atFirst is the same before the first service is judged.
func atFirst() *switchlog.Journal {
	j := journalAt(switchlog.KindRolling, switchlog.CallerAutomatic, switchlog.StageServices)
	j.Trial = &switchlog.Trial{Seconds: 120}
	j.WaitingFor = &switchlog.Waiting{What: switchlog.WaitIdle}
	return j
}

// proceeds are the switches that the keeper was told to go on with.
func (e *env) proceeds() (out []string) {
	for _, m := range e.upgrades(ipc.TypeSwitchProceed) {
		out = append(out, m.SwitchID)
	}
	return out
}

func (e *env) wantProceeds(when string, want int) {
	e.T.Helper()
	if n := len(e.proceeds()); n != want {
		e.T.Fatalf("%s: switch_proceed sent %d times, want %d", when, n, want)
	}
}

func TestAnUpdateHasAJournalFromItsDownloadOn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	last := journalAt(switchlog.KindRolling, switchlog.CallerInstall, switchlog.StageDone)
	last.ID, last.From, last.To = "sw-0", "0.9.0", "1.0.0"
	last.End(switchlog.OutcomeDone, "", "", coretest.Start)
	e.SwitchGoesTo(last)
	var fetching *switchlog.Journal
	read := e.m.readExe
	e.m.readExe = func(ctx context.Context, c clock.Clock, exe string) (placing.Says, error) {
		fetching = e.journal()
		return read(ctx, c, exe)
	}
	e.job(jobs.Backup, true)
	e.site.Publish("1.1.0", script("1.1.0"))
	e.Advance(time.Hour)
	if j := fetching; j == nil || j.Stage != switchlog.StageFetch || j.From != "1.0.0" || j.To != "1.1.0" || j.Kind != switchlog.KindRolling ||
		j.Caller != switchlog.CallerAutomatic || j.OnFailure != switchlog.OnFailureReturn || j.Driver == nil || j.Driver.PID != os.Getpid() {
		t.Fatalf("while it is fetched: %+v", j)
	}
	if j := e.journal(); j.ID != fetching.ID || j.Stage != switchlog.StageCheck || j.WaitingFor == nil || j.WaitingFor.What != jobs.Backup {
		t.Fatalf("while a backup runs: %+v", j)
	}
	if got := e.switchText(); got != "switching to 1.1.0: checking this host, waiting for the backup to end" {
		t.Errorf("shown as %q", got)
	}
	e.job(jobs.Backup, false)
	j := e.handed()
	if len(j) != 1 || j[0].ID != fetching.ID || j[0].Stage != switchlog.StageWarden || j[0].Driver != nil || j[0].WaitingFor != nil ||
		j[0].Trial == nil || j[0].Trial.Seconds != int(keyTrial.Get(e.w.c.Settings())/time.Second) {
		t.Fatalf("handed over %+v", j)
	}
	if got := e.switchText(); got != "switching to 1.1.0: starting its background process" {
		t.Errorf("shown as %q", got)
	}
	log, _ := os.ReadFile(e.Layout.SwitchLog())
	if fetched, checked := strings.Index(string(log), `"stage":"fetch"`), strings.Index(string(log), `"stage":"check"`); fetched < 0 || checked < fetched || !strings.Contains(string(log), j[0].ID) {
		t.Errorf("the log of the switches has\n%s", log)
	}
}

// A check that switches to nothing leaves the record of the last switch as it was.
func TestAnUpdateThatEndsBeforeItsHandOverLeavesTheLastSwitch(t *testing.T) {
	t.Parallel()
	last := func(e *env) {
		j := journalAt(switchlog.KindRolling, switchlog.CallerInstall, switchlog.StageDone)
		j.ID, j.From, j.To = "sw-0", "0.9.0", "1.0.0"
		j.End(switchlog.OutcomeDone, "", "", coretest.Start)
		e.SwitchGoesTo(j)
	}
	for name, c := range map[string]struct {
		before func(*env)
		want   string // the outcome of the check
	}{
		"a full disk": {func(e *env) { e.disk.SetDisk(sysinfo.Disk{Total: 1 << 40, Free: 1}) }, api.OutcomeCheckFailed},
		"a refused release": {func(e *env) {
			e.site.SetAsset("1.1.0", "SHA256SUMS.sig", []byte("ed25519 0000000000000000 AAAA\n"))
		}, api.OutcomeRefused},
		"the mode was turned off during a job": {func(e *env) { e.job(jobs.Backup, true) }, ""},
	} {
		e := newEnv(t, setup{update: hourly})
		last(e)
		e.site.Publish("1.1.0", script("1.1.0"))
		c.before(e)
		e.Advance(time.Hour)
		if c.want == "" {
			e.w.set("nestbox = \"off\"")
			e.Settle()
			e.job(jobs.Backup, false)
		} else if got := e.nestboxUpdate()["last_outcome"]; got != c.want {
			t.Errorf("%s: outcome %v", name, got)
		}
		if j := e.journal(); j == nil || j.ID != "sw-0" || j.Result == nil {
			t.Errorf("%s: the journal is %+v", name, j)
		}
		if n := len(e.tried()); n != 0 || e.m.Versions().Switch != nil {
			t.Errorf("%s: handed over %d times, shown %+v", name, n, e.m.Versions().Switch)
		}
	}
}

func TestAFullDiskFetchesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	e.disk.SetDisk(sysinfo.Disk{Total: 1 << 40, Free: 1})
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
	e.Advance(time.Hour)
	if n := e.site.Hits("1.1.0", "nestbox-1.1.0-linux-amd64"); n != 0 || e.journal() != nil {
		t.Errorf("fetched %d times, journal %+v", n, e.journal())
	}
	if got := e.switchText(); got != "last check failed: the disk is full" {
		t.Errorf("shown as %q", got)
	}
	e.disk.SetDisk(sysinfo.Disk{Total: 1 << 40, Free: 1 << 39})
	e.Advance(time.Hour)
	e.wantUpgrades("with room again", 1)
}

// What an ended warden left in its download changed nothing: the next one begins anew.
func TestAnUpdateCutOffInItsDownloadBeginsAnew(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{switchlog.StageFetch, switchlog.StageCheck} {
		j := journalAt(switchlog.KindRolling, switchlog.CallerAutomatic, stage)
		j.Driver = &switchlog.Driver{PID: 1 << 30}
		e := newEnv(t, setup{update: hourly, journal: j})
		if s := e.m.Versions().Switch; s != nil {
			t.Errorf("%s: shown as %+v", stage, s)
		}
		e.site.Publish("1.1.0", script("1.1.0"))
		e.Advance(time.Hour)
		if up := e.handed(); len(up) != 1 || up[0].ID == j.ID {
			t.Errorf("%s: handed over %+v", stage, up)
		}
	}
}

// One that was written down and did not reach the keeper is handed over by the next hello,
// also to a warden that starts later, and never once the updates were turned off.
func TestAnUpdateThatDidNotReachTheKeeperIsHandedOverAgain(t *testing.T) {
	t.Parallel()
	for _, off := range []bool{false, true} {
		for _, restart := range []bool{false, true} {
			e := newEnv(t, setup{update: hourly})
			e.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeSwitch: {Code: ipc.CodeNotSent, Error: "the connection broke"}}
			e.site.Publish("1.1.0", script("1.1.0"))
			e.Advance(time.Hour)
			e.wantUpgrades("the first time", 1)
			e.Keeper.Refusals = nil
			if off {
				e.w.update = "nestbox = \"off\"\n"
				e.w.set(e.w.update)
				e.Settle()
			}
			if restart {
				e.Restart()
			} else {
				e.Keeper.Hello()
			}
			e.Settle()
			if !off {
				if up := e.handed(); len(up) != 2 || up[1].ID != up[0].ID {
					t.Errorf("restarted %v: handed over %+v", restart, up)
				}
				continue
			}
			if j := e.journal(); len(e.handed()) != 1 || j.Result == nil || j.Result.Code != switchlog.CodeCancelled || len(e.rolledBackEvents()) != 0 {
				t.Errorf("turned off, restarted %v: handed over %d times, %+v", restart, len(e.handed()), j)
			}
		}
	}
}

// Another switch that the keeper took first says nothing against the version.
func TestAnUpdateBesideAnotherSwitchPutsItsJournalBack(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	e.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeSwitch: {Code: switchlog.CodeRunning, Error: "another switch"}}
	e.site.Publish("1.1.0", script("1.1.0"))
	e.Advance(time.Hour)
	if j := e.journal(); len(e.handed()) == 0 || j != nil || len(e.rolledBackEvents()) != 0 {
		t.Fatalf("handed over %d times, journal %+v, told %v", len(e.handed()), j, e.rolledBackEvents())
	}
	// Where the journal names another switch by now, that one stays.
	other := journalAt(switchlog.KindConversion, switchlog.CallerInstall, switchlog.StageBackup)
	other.ID = "sw-other"
	given := len(e.handed())
	coretest.PlantJournal(t, e.Layout, other)
	e.Advance(2 * time.Hour)
	if j := e.journal(); j == nil || j.ID != other.ID || j.Result != nil || len(e.handed()) != given {
		t.Errorf("the journal of the other switch is %+v, handed over %d times", j, len(e.handed())-given)
	}
}

func TestAnUpdateWhoseFileTheKeeperRefusesHasItsNotice(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	e.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeSwitch: {Code: switchlog.CodeFileRefused,
		Error: "the file of version 1.1.0 is refused: writable: it is writable by group or others"}}
	e.site.Publish("1.1.0", script("1.1.0"))
	e.Advance(3 * time.Hour)
	ev := e.EventsOf("warden_file_refused")
	if len(ev) != 1 || ev[0].Fields["check"] != "writable" || ev[0].Fields["version"] != "1.1.0" || len(e.rolledBackEvents()) != 0 {
		t.Fatalf("events %+v, %v", ev, e.rolledBackEvents())
	}
	if v := e.m.vers["1.1.0"]; v == nil || v.State != items.Verified {
		t.Errorf("record %+v", v)
	}
}

// The new version's warden brings the services over once they are idle and then has the
// keeper go on, once.
func TestTheServicesComeOverBeforeTheKeepersChange(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{journal: atServices()})
	e.busy(true, "a")
	e.wantRestarts("while a is at work", core.EntryFolder)
	e.wantProceeds("while a is at work", 0)
	s := e.m.Versions().Switch
	if s == nil || s.Stage != "services" || s.WaitingFor != "idle" || !slices.Equal(s.Folders, []string{"a"}) || s.Since == "" {
		t.Errorf("shown %+v", s)
	}
	if got := e.switchText(); got != "switching to 1.1.0: restarting the services, waiting for idle folders: a" {
		t.Errorf("shown as %q", got)
	}
	e.busy(false, "a")
	e.wantRestarts("once a is idle", core.EntryFolder, "a")
	if got := e.proceeds(); !slices.Equal(got, []string{"sw-1"}) {
		t.Fatalf("the keeper goes on with %q", got)
	}
	if !core.JobRuns(e.w.c, jobs.Switch) {
		t.Error("a job would begin while the keepers are about to change")
	}
	e.busy(true, "a")
	e.busy(false, "a")
	e.wantProceeds("later", 1)
}

// A service that is on its way to the new version is waited for, and none that is held or
// turned off.
func TestTheKeepersChangeWaitsForAServiceThatIsReplaced(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{journal: atServices(), folders: []string{"a", "b", "c"}, held: []string{"b"}, off: []string{"c"}})
	e.Keeper.Lingers = true
	e.busy(true, "a")
	e.busy(false, "a")
	e.wantProceeds("while the services end", 0)
	e.Keeper.EndStopped()
	e.Settle()
	if e.runs("a") != "1.1.0" {
		t.Fatalf("a runs %q", e.runs("a"))
	}
	e.wantProceeds("once they run again", 1)
}

// A service restarted for the update is waited for until it is online, but not for ever.
func TestTheKeepersChangeWaitsUntilARestartedServiceIsOnline(t *testing.T) {
	t.Parallel()
	for _, comes := range []bool{true, false} {
		e := updated(t, setup{journal: atServices()})
		e.busy(true, "a")
		e.w.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "starting"}))
		e.busy(false, "a")
		if e.runs("a") != "1.1.0" {
			t.Fatalf("a runs %q", e.runs("a"))
		}
		e.Advance(api.OnlineWait - time.Second)
		e.wantProceeds("before it is online", 0)
		if comes {
			e.w.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "online"}))
			e.Settle()
		} else {
			e.Advance(2 * time.Second)
		}
		e.wantProceeds("after it", 1)
	}
}

func TestWithRestartNowTheKeepersChangeWaitsForNoFolder(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{journal: atServices()})
	e.busy(true, "a", core.EntryFolder)
	e.wantProceeds("while they are at work", 0)
	e.w.set("restart = \"now\"")
	e.Settle()
	e.wantProceeds("with restart now", 1)
}

func TestTheKeepersChangeWaitsForAJob(t *testing.T) {
	t.Parallel()
	for _, restart := range []string{"idle", "now"} {
		e := updated(t, setup{journal: atServices()})
		e.job(jobs.LoginRenewal, true)
		e.w.set("restart = \"" + restart + "\"")
		e.Settle()
		e.wantRestarts("during the renewal")
		e.wantProceeds("during the renewal", 0)
		if s := e.m.Versions().Switch; s == nil || s.WaitingFor != jobs.LoginRenewal || len(s.Folders) != 0 {
			t.Errorf("shown %+v", s)
		}
		if core.JobRuns(e.w.c, jobs.Switch) {
			t.Error("an update that waits holds the other jobs back")
		}
		e.job(jobs.LoginRenewal, false)
		e.Advance(time.Minute)
		e.wantProceeds("after it", 1)
	}
}

// In off mode the services still come over, and the keepers change once the mode is auto
// again or nestbox update asks for it.
func TestInOffModeTheKeepersDoNotChangeByThemselves(t *testing.T) {
	t.Parallel()
	for name, on := range map[string]func(*env){
		"auto again":   func(e *env) { e.w.set("nestbox = \"auto\""); e.Settle() },
		"asked for it": func(e *env) { e.site.Publish("1.1.0", script("1.1.0")); e.updateNow() },
	} {
		e := updated(t, setup{journal: atServices(), update: "nestbox = \"off\"\n"})
		e.busy(false, "a", core.EntryFolder)
		e.Advance(time.Hour)
		if e.runs("a") != "1.1.0" {
			t.Fatalf("%s: a runs %q", name, e.runs("a"))
		}
		e.wantProceeds(name+": in off mode", 0)
		on(e)
		e.wantProceeds(name, 1)
	}
}

// The wait for idle folders outlasts the warden, and it is told by the time it has lasted.
func TestTheWaitForIdleFoldersOutlastsTheWarden(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{journal: atServices()})
	e.w.busy = true
	e.busy(true, "a", core.EntryFolder)
	for range 6 {
		e.Advance(24 * time.Hour)
		e.Restart()
		e.wantProceeds("while they are at work", 0)
	}
	if n := e.open("keeper_update_delayed"); n != 0 {
		t.Fatalf("told %d times before a week was over", n)
	}
	e.Advance(24 * time.Hour)
	if n := e.open("keeper_update_delayed"); n != 1 {
		t.Fatalf("after a week: %d open", n)
	}
	e.busy(false, "a", core.EntryFolder)
	for _, f := range []string{"a", core.EntryFolder} {
		e.w.c.Publish(facts.SetOnline(ipc.Folder(f), facts.Verdict{State: "online"}))
	}
	e.Settle()
	e.wantProceeds("once they are idle", 1)
	j := atServices()
	j.WaitingFor = nil
	j.Begin(switchlog.StageKeeper, e.Clock.Now())
	e.SwitchGoesTo(j)
	if n := e.open("keeper_update_delayed"); n != 0 {
		t.Errorf("still open once the keepers change: %d", n)
	}
}

func TestAKeeperThatDoesNotGoOnIsToldAgain(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{journal: atServices()})
	e.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeSwitchProceed: {Code: ipc.CodeNotSent, Error: "the connection broke"}}
	e.busy(true, "a")
	e.busy(false, "a")
	n := len(e.proceeds())
	if n == 0 {
		t.Fatal("not told")
	}
	e.Keeper.Refusals = nil
	e.Keeper.Hello()
	e.Settle()
	e.busy(true, "a")
	e.busy(false, "a")
	e.wantProceeds("after the refusal", n+1)
}

// A release found while the services come over is fetched and has its turn after the
// switch.
func TestANewReleaseDuringASwitchWaitsForItsEnd(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{journal: atServices(), update: hourly})
	e.busy(true, "a")
	e.site.Publish("1.2.0", script("1.2.0"))
	e.Advance(2 * time.Hour)
	if v := e.m.vers["1.2.0"]; v == nil || v.State != items.Verified || len(e.tried()) != 0 {
		t.Fatalf("%+v, handed over %v", v, e.tried())
	}
	if j := e.journal(); j.ID != "sw-1" || j.Stage != switchlog.StageServices {
		t.Fatalf("the journal is %+v", j)
	}
	j := atServices()
	j.WaitingFor = nil
	j.Begin(switchlog.StageDone, e.Clock.Now())
	j.End(switchlog.OutcomeDone, "", "", e.Clock.Now())
	e.SwitchGoesTo(j)
	e.health("1.1.0", "1.1.0")
	if got := e.tried(); !slices.Equal(got, []string{"1.2.0"}) {
		t.Errorf("after it: %v", got)
	}
}

func TestTheVersionOfASwitchIsOnTrialUntilItsEnd(t *testing.T) {
	t.Parallel()
	state := func(e *env) string { return e.m.vers["1.0.0"].State + " " + e.m.vers["1.1.0"].State }
	run := func() *env {
		e := newEnv(t, setup{version: "1.1.0", journal: atServices(), update: "nestbox = \"off\"\n"})
		e.m.setVersion("1.0.0", items.InUse, "", "aa")
		e.m.setVersion("1.1.0", items.Verified, "", "bb")
		e.Restart()
		if got := state(e); got != "in_use trial" {
			t.Errorf("during the switch: %s", got)
		}
		return e
	}
	e := run()
	j := atServices()
	j.End(switchlog.OutcomeDone, "", "", coretest.Start)
	e.SwitchGoesTo(j)
	if got := state(e); got != "verified in_use" {
		t.Errorf("once it succeeded: %s", got)
	}

	r := newEnv(t, setup{version: "1.0.0", journal: atServices(), update: "nestbox = \"off\"\n"})
	r.m.setVersion("1.0.0", items.InUse, "", "aa")
	r.m.setVersion("1.1.0", items.Trial, "", "bb")
	j = atServices()
	j.End(switchlog.OutcomeReturned, switchlog.CodeStartFailed, "no hello", coretest.Start)
	r.SwitchGoesTo(j)
	if got := state(r); got != "in_use bad" {
		t.Errorf("once it returned: %s", got)
	}
}

// An install of an older version leaves the newer one held: no update takes it by itself,
// nestbox update does, and a later release is taken again.
func TestAVersionThatAnInstallOfAnOlderOneLeftIsHeld(t *testing.T) {
	t.Parallel()
	j := journalAt(switchlog.KindRolling, switchlog.CallerInstall, switchlog.StageDone)
	j.From, j.To = "1.1.0", "1.0.0"
	j.End(switchlog.OutcomeDone, "", "", coretest.Start)
	e := newEnv(t, setup{update: hourly, journal: j})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.Advance(2 * time.Hour)
	e.Restart()
	e.Advance(2 * time.Hour)
	if v := e.m.vers["1.1.0"]; v == nil || v.State != items.Held || v.Reason != "left_by_install" || len(e.tried()) != 0 {
		t.Fatalf("%+v, handed over %v", v, e.tried())
	}
	if got := e.switchText(); got != "1.1.0 held: an older version was installed instead" || !strings.HasPrefix(e.lastSwitch(), "last switch: 1.1.0 to 1.0.0, ") {
		t.Errorf("shown as %q", got)
	}
	n := newEnv(t, setup{update: hourly, journal: j})
	n.site.Publish("1.1.0", script("1.1.0"))
	n.Advance(time.Hour)
	n.updateNow()
	n.wantUpgrades("asked for", 1)
	e.site.Publish("1.2.0", script("1.2.0"))
	e.Advance(2 * time.Hour)
	if got := e.tried(); !slices.Equal(got, []string{"1.2.0"}) {
		t.Errorf("a later release: %v", got)
	}
}

// The end of a trial is the journal's.
func TestASwitchIsShownWithItsStageAndEnd(t *testing.T) {
	t.Parallel()
	j := journalAt(switchlog.KindRolling, switchlog.CallerAutomatic, switchlog.StageWarden)
	ends := switchlog.At(coretest.Start.Add(4 * time.Minute))
	j.Trial = &switchlog.Trial{Seconds: 240, EndsAt: &ends}
	e := newEnv(t, setup{version: "1.1.0", journal: j})
	want := "switching to 1.1.0: starting its background process, done about " + ends.Local().Format("15:04")
	if got := e.switchText(); got != want {
		t.Errorf("the warden's trial: %q, want %q", got, want)
	}
	if u := e.nestboxUpdate(); u["switching_to"] != "1.1.0" || u["switching_done_at"] != stamp(ends.Time) {
		t.Errorf("fields %v", u)
	}
	j.Begin(switchlog.StageKeeper, coretest.Start)
	e.SwitchGoesTo(j)
	if got, want := e.switchText(), "switching to 1.1.0: restarting nestbox on it, done about "+ends.Local().Format("15:04"); got != want {
		t.Errorf("the keeper's trial: %q, want %q", got, want)
	}
	j.End(switchlog.OutcomeDone, "", "", coretest.Start)
	e.SwitchGoesTo(j)
	if s := e.m.Versions().Switch; s != nil || e.nestboxUpdate()["switching_to"] != "" {
		t.Errorf("after it: %+v", s)
	}
}

// An update that converts, which the user asks for, takes the place of one that waits for
// idle folders; until its own switch begins that one goes on.
func TestAnUpdateThatConvertsTakesThePlaceOfOneThatWaits(t *testing.T) {
	t.Parallel()
	waits := atServices()
	waits.From, waits.To = "0.9.0", "1.0.0"
	e := convertEnv(t, setup{journal: waits}, toOne())
	e.busy(true, "a")
	e.wantProceeds("while a is at work", 0)
	e.updateNow()
	e.Settle()
	if n := len(e.Keeper.Given); n != 1 || e.Keeper.Given[0].Kind != switchlog.KindConversion || e.Keeper.Given[0].To != "1.1.0" {
		t.Fatalf("handed over %+v, %+v", e.Keeper.Given, e.progress())
	}
}

// A later release that the user asks for takes the place of the update that waits.
func TestALaterReleaseAskedForTakesThePlaceOfTheUpdateThatWaits(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{journal: atServices()})
	e.busy(true, "a")
	e.site.Publish("1.2.0", script("1.2.0"))
	kept := true
	read := e.m.readExe
	e.m.readExe = func(ctx context.Context, c clock.Clock, exe string) (placing.Says, error) {
		kept = kept && e.journal().ID == "sw-1"
		return read(ctx, c, exe)
	}
	e.updateNow()
	up := e.handed()
	if len(up) != 1 || up[0].To != "1.2.0" || up[0].Caller != switchlog.CallerUpdate || up[0].Stage != switchlog.StageWarden || up[0].Driver != nil {
		t.Fatalf("handed over %+v, %+v", up, e.progress())
	}
	if !kept || len(e.proceeds()) != 0 {
		t.Errorf("the one before kept its journal until then: %v; told to go on %d times", kept, len(e.proceeds()))
	}
}

// While the keeper has not answered yet, a check leaves the journal that it was given.
func TestACheckLeavesAnUpdateThatWasHandedOver(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	e.Keeper.Silent = true
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateNow()
	given := e.handed()
	if len(given) != 1 {
		t.Fatalf("handed over %d times", len(given))
	}
	e.site.Publish("1.2.0", script("1.2.0"))
	e.updateNow()
	if j := e.journal(); j == nil || j.ID != given[0].ID || j.Stage != switchlog.StageWarden {
		t.Errorf("the journal is %+v", j)
	}
}

// A journal that could not be put back would keep every other switch out: it is tried
// again until it is, by this warden.
func TestAJournalThatCouldNotBePutBackIsPutBackLater(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root writes into a folder that nobody may write")
	}
	e := newEnv(t, setup{update: hourly})
	state := filepath.Dir(e.Layout.SwitchJournal())
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(state, 0o700) })
	read := e.m.readExe
	e.m.readExe = func(context.Context, clock.Clock, string) (placing.Says, error) {
		if err := os.Chmod(state, 0o500); err != nil {
			t.Error(err)
		}
		return placing.Says{}, errors.New("the disk is full")
	}
	e.site.Publish("1.1.0", script("1.1.0"))
	e.Advance(time.Hour)
	if j := e.journal(); j == nil || j.Stage != switchlog.StageFetch {
		t.Fatalf("the journal is %+v", j)
	}
	e.m.readExe = read
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	e.Advance(putBackAgain)
	if j := e.journal(); j != nil {
		t.Fatalf("a minute later the journal is %+v", j)
	}
	e.updateNow()
	e.wantUpgrades("asked for", 1)
}

// An update that converts, which the user asked for, is not ended by one that waited for
// idle folders, nor does it make that one cut a turn.
func TestAnUpdateThatWaitsStaysBackWhileOneThatConvertsIsPrepared(t *testing.T) {
	t.Parallel()
	waits := atServices()
	waits.From, waits.To = "0.9.0", "1.0.0"
	e := convertEnv(t, setup{journal: waits}, toOne()) // its updates are off
	e.busy(true, "a", core.EntryFolder)
	e.job(jobs.Backup, true)
	e.w.set("nestbox = \"auto\"")
	e.Settle()
	e.updateNow()
	if !e.m.going() {
		t.Fatalf("not prepared: %+v", e.progress())
	}
	e.m.askAtOnce("1.0.0", nil) // asked for before
	e.w.jobs.Set(jobs.Backup, false)
	if e.m.immediate() {
		t.Error("the update that waits would cut a turn")
	}
	e.m.advance()
	e.busy(false, "a", core.EntryFolder)
	e.wantProceeds("while the other is on its way", 0)
}

// With the updates off, one that is asked for is no reason to say how to ask for it.
func TestAnUpdateAskedForIsNotToldToBeAskedFor(t *testing.T) {
	t.Parallel()
	waits := atServices()
	waits.From, waits.To = "0.9.0", "1.0.0"
	e := convertEnv(t, setup{journal: waits}, toOne())
	e.busy(true, "a", core.EntryFolder)
	e.job(jobs.Backup, true)
	e.updateNow()
	if s := e.switchText(); !e.m.going() || s != "switching to 1.0.0: restarting the services, waiting for the backup to end" {
		t.Errorf("shown as %q, %+v", s, e.progress())
	}
}

// With the updates off no folder is what the rest of an update waits for, but the user.
func TestAnUpdateThatOffModePausesSaysHowItIsFinished(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{journal: atServices()})
	e.busy(true, "a")
	e.Advance(8 * 24 * time.Hour)
	if n := e.open("keeper_update_delayed"); n != 1 {
		t.Fatalf("after a week: %d open", n)
	}
	e.w.set("nestbox = \"off\"")
	e.Settle()
	if n := e.open("keeper_update_delayed"); n != 0 {
		t.Errorf("turned off: %d open", n)
	}
	for _, busy := range []bool{true, false} {
		e.busy(busy, "a")
		if got := e.switchText(); got != "switching to 1.1.0: restarting the services, paused while update.nestbox is off: run 'nestbox update' to finish it" {
			t.Errorf("shown as %q", got)
		}
		if s := e.m.Versions().Switch; s.WaitingFor != "" || len(s.Folders) != 0 || s.Unsettled != pausedOff {
			t.Errorf("in nestbox version: %+v", s)
		}
	}
	e.w.set("nestbox = \"auto\"")
	e.Settle()
	e.Advance(time.Minute)
	e.wantProceeds("turned on again", 1)
}

func TestOnlyFoldersThatTheKeeperServesAreNamed(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{journal: atServices(), folders: []string{"a", "b", "c"}, off: []string{"b"}, other: []string{"c"}})
	e.busy(true, "a", "b", "c")
	if s := e.m.Versions().Switch; s == nil || !slices.Equal(s.Folders, []string{"a"}) {
		t.Errorf("shown %+v", s)
	}
}

// An install that succeeded has the version that runs in use, whatever was kept of it, and
// no other.
func TestAfterAnInstallTheRunningVersionAloneIsInUse(t *testing.T) {
	t.Parallel()
	for _, was := range []string{"", items.Held, items.Bad, items.InUse, items.Verified} {
		e := newEnv(t, setup{version: "1.1.0", update: "nestbox = \"off\"\n"})
		e.m.setVersion("1.0.0", items.InUse, "", "aa")
		delete(e.m.vers, "1.1.0")
		if was != "" {
			e.m.setVersion("1.1.0", was, "why", "bb")
		}
		j := journalAt(switchlog.KindRolling, switchlog.CallerInstall, switchlog.StageDone)
		j.End(switchlog.OutcomeDone, "", "", coretest.Start)
		e.SwitchGoesTo(j)
		if err := e.m.load(); err != nil {
			t.Fatal(err)
		}
		if a, b := e.m.vers["1.0.0"], e.m.vers["1.1.0"]; a.State != items.Verified || b == nil || b.State != items.InUse || b.Reason != "" {
			t.Errorf("from %q: %+v, %+v", was, a, b)
		}
	}
}

// The new version's first start during a switch leaves the one before in use.
func TestAVersionThatStartsOnTrialIsNotInUseYet(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", journal: atServices(), update: "nestbox = \"off\"\n"})
	e.m.setVersion("1.0.0", items.InUse, "", "aa")
	e.m.setVersion("1.1.0", items.Verified, "", "bb")
	e.m.st.WardenVersion = "1.0.0"
	e.m.saveState()
	e.Restart()
	if a, b := e.m.vers["1.0.0"].State, e.m.vers["1.1.0"].State; a != items.InUse || b != items.Trial {
		t.Errorf("1.0.0 %s, 1.1.0 %s", a, b)
	}
}

// From the hand-over to the keeper's answer no other job begins, and once another switch
// has the journal nothing is written over it.
func TestAnUpdateHandedOverIsAJobAndTakesNoOthersJournal(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	e.job(jobs.Backup, true)
	e.site.Publish("1.1.0", script("1.1.0"))
	e.Advance(time.Hour)
	other := journalAt(switchlog.KindConversion, switchlog.CallerInstall, switchlog.StageBackup)
	other.ID = "sw-other"
	coretest.PlantJournal(t, e.Layout, other)
	e.job(jobs.Backup, false)
	if j := e.journal(); j.ID != other.ID || len(e.tried()) != 0 {
		t.Fatalf("the journal is %+v, handed over %v", j, e.tried())
	}

	s := newEnv(t, setup{update: hourly})
	s.Keeper.Silent = true
	s.site.Publish("1.1.0", script("1.1.0"))
	s.updateNow()
	s.wantUpgrades("asked for", 1)
	if by := s.handed()[0].AskedBy; by == nil || by.Type != switchlog.AskedByTerminal {
		t.Errorf("asked by %+v", by)
	}
	if !core.JobRuns(s.w.c, jobs.Switch) {
		t.Error("a job would begin before the keeper has answered")
	}
}
