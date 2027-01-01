package nestbox

import (
	"context"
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
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/placing"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/asked"
	"nestbox/internal/versions/items"
)

// askedAt is the journal of an update that converts nothing and that a session of the
// folder asked for, "" for a terminal, at stage.
func askedAt(stage, folder string) *switchlog.Journal {
	j := journalAt(switchlog.KindRolling, switchlog.CallerUpdate, stage)
	j.AskedBy = &switchlog.Asker{Type: switchlog.AskedByTerminal}
	if folder != "" {
		j.AskedBy = &switchlog.Asker{Type: switchlog.AskedBySession, Folder: folder}
	}
	return j
}

func (e *env) online(folder, state, reason string) {
	e.w.c.Publish(facts.SetOnline(ipc.Folder(folder), facts.Verdict{State: state, Reason: reason}))
	e.Settle()
}

// One service is restarted onto the new version though a turn runs in it, the others run
// on, and once it is online, and not by what is known of the one before, the keeper is told
// to go on, once and not during a job.
func TestAnUpdateAskedForTriesOneServiceWhileTheOthersRunOn(t *testing.T) {
	t.Parallel()
	folders := []string{"docs", "web"}
	e := updated(t, setup{folders: folders, journal: askedAt(switchlog.StageWarden, "docs"), were: folders})
	e.Keeper.Lingers = true
	e.SwitchGoesTo(askedAt(switchlog.StageServices, "docs"))
	e.busy(true, "web", "docs", core.EntryFolder)
	e.Advance(specLook)
	e.wantRestarts("in the stage services", "web")
	if !core.JobRuns(e.w.c, jobs.Switch) {
		t.Error("a job would begin meanwhile")
	}
	if n := len(e.judged()); n != 0 {
		t.Fatalf("judged by the service that ends: %+v", e.judged())
	}
	e.Keeper.EndStopped()
	e.Settle()
	if got := e.judged(); e.runs("web") != "1.1.0" || !slices.Equal(got, []ipc.SwitchCanary{{Folder: "web", OK: true}}) {
		t.Fatalf("web runs %q, told the keeper %+v", e.runs("web"), got)
	}
	e.wantProceeds("before the keeper has written it down", 0)
	e.job(jobs.LoginRenewal, true)
	j := askedAt(switchlog.StageServices, "docs")
	j.Canary = &switchlog.Canary{Folder: "web", OK: true}
	e.SwitchGoesTo(j)
	e.wantProceeds("during a job", 0)
	e.job(jobs.LoginRenewal, false)
	e.wantProceeds("after it", 1)
	e.busy(false, "web", "docs", core.EntryFolder)
	e.wantProceeds("later", 1)
	e.wantRestarts("later", "web")
	// A warden that starts here once more goes on without another service.
	e.Restart()
	e.Advance(time.Minute)
	if len(e.judged()) != 1 {
		t.Errorf("judged once more: %+v", e.judged())
	}
	e.wantProceeds("after a restart", 2)
}

// A new warden that starts again takes up the service that was restarted before, though it
// was not online yet and counts as none that was.
func TestTheServiceThatWasTriedIsTakenUpAgainByTheNextWarden(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{folders: []string{"docs", "web"}, journal: askedAt(switchlog.StageWarden, ""), were: []string{"docs", "web"}})
	e.online("docs", "starting", "")
	e.SwitchGoesTo(askedAt(switchlog.StageServices, ""))
	e.Advance(specLook)
	e.wantRestarts("the first one", "docs")
	e.w.were = []string{"web"} // docs is on its way
	e.Restart()
	e.Advance(specLook)
	e.wantRestarts("after a restart", "docs")
	if n := len(e.judged()); n != 0 {
		t.Fatalf("judged: %+v", e.judged())
	}
	e.online("docs", "online", "")
	if got := e.judged(); !slices.Equal(got, []ipc.SwitchCanary{{Folder: "docs", OK: true}}) {
		t.Errorf("told the keeper %+v", got)
	}
}

func TestAFirstServiceThatDoesNotComeBackInTheStageServices(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{folders: []string{"web"}, journal: askedAt(switchlog.StageWarden, ""), were: []string{"web"}})
	e.online("web", "starting", "")
	e.busy(true, "web")
	e.SwitchGoesTo(askedAt(switchlog.StageServices, ""))
	e.Advance(specLook)
	e.wantRestarts("the only one", "web")
	e.Advance(api.OnlineWait - specLook - time.Second)
	if n := len(e.judged()); n != 0 {
		t.Fatalf("judged too soon: %+v", e.judged())
	}
	e.Advance(2 * time.Second)
	if got := e.judged(); len(got) != 1 || got[0].OK || got[0].Reason != reasonNotOnline {
		t.Fatalf("told the keeper %+v", got)
	}
	e.wantProceeds("after a failure", 0)
}

// A service that is held is not the one to try, as it would not start again; with none to
// try the switch goes on.
func TestWithNoServiceToTryTheUpdateGoesOn(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{folders: []string{"web"}, journal: askedAt(switchlog.StageWarden, ""), were: []string{"web"}, held: []string{"web"}})
	e.SwitchGoesTo(askedAt(switchlog.StageServices, ""))
	e.Advance(specLook)
	if got := e.judged(); !slices.Equal(got, []ipc.SwitchCanary{{OK: true}}) {
		t.Errorf("told the keeper %+v", got)
	}
	e.wantRestarts("none of them")
}

// Once one service was online on the new version every one starts together, and the first
// that is online is enough; that of the folder that asked starts after the end.
func TestEveryServiceStartsTogetherAfterOneWasTried(t *testing.T) {
	t.Parallel()
	j := askedAt(switchlog.StageStart, "docs")
	j.Canary = &switchlog.Canary{Folder: "web", OK: true}
	start := func() *env {
		return newEnv(t, setup{version: "1.1.0", plugin: "1.1.0", folders: []string{"api", "docs", "web"}, journal: j, were: []string{"api", "docs", "web"}})
	}
	e := start()
	if got := e.running(); !slices.Equal(got, []string{"api", "entry", "web"}) || len(e.judged()) != 0 {
		t.Fatalf("running %v, judged %+v", got, e.judged())
	}
	e.online("api", "down", "exit 1")
	e.online("web", "online", "")
	if got := e.judged(); !slices.Equal(got, []ipc.SwitchCanary{{Folder: "web", OK: true}}) {
		t.Fatalf("told the keeper %+v", got)
	}
	if got := e.running(); slices.Contains(got, "docs") {
		t.Errorf("running %v before the end", got)
	}
	done := askedAt(switchlog.StageDone, "docs")
	done.End(switchlog.OutcomeDone, "", "", e.Clock.Now())
	e.SwitchGoesTo(done)
	if got := e.running(); !slices.Equal(got, []string{"api", "docs", "entry", "web"}) {
		t.Errorf("running %v after the end", got)
	}

	// One that waits for a person says nothing for the version while others can.
	h := start()
	h.online("api", "needs_action", "login_invalid")
	if got := h.judged(); len(got) != 0 {
		t.Errorf("by a service that needs a person: %+v", got)
	}
	h.online("web", "needs_action", "login_invalid")
	if got := h.judged(); len(got) != 1 || !got[0].OK || got[0].Reason != "login_invalid" {
		t.Errorf("with no other: %+v", got)
	}

	f := start()
	f.online("api", "down", "exit 1")
	f.online("web", "down", "exit 2")
	f.Advance(api.OnlineWait + time.Second)
	if got := f.judged(); len(got) != 1 || got[0].OK {
		t.Errorf("with none online: %+v", got)
	}
}

// Update run finishes the update to this version that waits for idle folders: it names
// the turns that end, and restarts no service by itself before all of them.
func TestUpdateRunFinishesTheUpdateThatWaitsAtOnce(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{journal: atServices()})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.busy(true, "a")
	e.wantRestarts("while a is at work", core.EntryFolder)
	e.updateNow()
	if p := e.progress(); p.Outcome != outcomeStarted || p.To != "1.1.0" || !slices.Equal(p.Interrupts, []string{"a"}) ||
		p.Switch != "sw-1" || len(p.Lines) != 1 || p.Lines[0] != "Working now and interrupted by the update: a." {
		t.Errorf("%+v", p)
	}
	e.wantProceeds("asked for", 1)
	e.wantRestarts("asked for", core.EntryFolder)
	if m, _ := e.Keeper.Last(ipc.TypeSwitchProceed); m.Asked == nil || m.Asked.Type != switchlog.AskedByTerminal {
		t.Errorf("the keeper was told %+v", m.Asked)
	}
}

// An update to the version that nestbox update would take is under way already, by itself or
// asked for elsewhere: the command follows that one. One by itself, on trial in its warden
// still, waits for no idle folder once that is over.
func TestUpdateRunFollowsAnUpdateToTheSameVersion(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{journal: journalAt(switchlog.KindRolling, switchlog.CallerAutomatic, switchlog.StageWarden)})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.busy(true, "a")
	e.updateNow()
	if p := e.progress(); p.Outcome != outcomeStarted || p.Switch != "sw-1" || p.To != "1.1.0" || !slices.Equal(p.Lines, []string{"Working now and interrupted by the update: a."}) {
		t.Errorf("on trial by itself: %+v", p)
	}
	e.wantProceeds("during the trial", 0)
	e.Restart()
	j := atServices()
	e.SwitchGoesTo(j)
	e.Settle()
	e.wantProceeds("once the services come over", 1)
	if m, _ := e.Keeper.Last(ipc.TypeSwitchProceed); m.Asked == nil || m.Asked.Type != switchlog.AskedByTerminal {
		t.Errorf("the keeper was told %+v", m.Asked)
	}

	e = newEnv(t, setup{version: "1.1.0", plugin: "1.1.0", journal: askedAt(switchlog.StageServices, ""), held: []string{"a", core.EntryFolder}})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateNow()
	if p := e.progress(); p.Outcome != outcomeStarted || p.Switch != "sw-1" || len(p.Lines) != 0 || e.m.st.Forced != "" {
		t.Errorf("asked for elsewhere: %+v, kept %q", p, e.m.st.Forced)
	}
}

// The keeper has an update by itself, and the warden before it still runs: that is followed too.
func TestUpdateRunFollowsAnUpdateThatTheKeeperHasJustTaken(t *testing.T) {
	t.Parallel()
	for caller, follows := range map[string]bool{switchlog.CallerAutomatic: true, switchlog.CallerUpdate: true, switchlog.CallerInstall: false} {
		e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
		e.site.Publish("1.1.0", script("1.1.0"))
		j := journalAt(switchlog.KindRolling, caller, switchlog.StageWarden)
		self := switchlog.Self(proc.System())
		j.Driver = &self
		coretest.PlantJournal(t, e.Layout, j)
		e.updateNow()
		p := e.progress()
		if follows && (p.Outcome != outcomeStarted || p.Switch != "sw-1") ||
			!follows && (p.Code != switchlog.CodeRunning || p.Error != "Another switch, to nestbox 1.1.0, is under way (warden).") {
			t.Errorf("begun by %s: %+v", caller, p)
		}
		if len(e.tried()) != 0 {
			t.Errorf("begun by %s: another one is begun: %v", caller, e.tried())
		}
	}
}

// Beside any other switch under way nestbox update changes nothing and names it.
func TestUpdateRunNamesTheSwitchUnderWay(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", plugin: "1.1.0", journal: journalAt(switchlog.KindRolling, switchlog.CallerInstall, switchlog.StageWarden), held: []string{"a", core.EntryFolder}})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateNow()
	if p := e.progress(); p.Outcome != outcomeFailed || p.Code != switchlog.CodeRunning || !strings.HasPrefix(p.Error, "Another switch, to nestbox 1.1.0, is under way (") {
		t.Errorf("%+v", p)
	}
	if e.m.st.Forced != "" {
		t.Errorf("kept for later: %+v", e.m.st)
	}
}

// Where the check fails, or the newer release is refused, the update that waits goes on
// waiting: nothing is cut short for a command that says it failed.
func TestAFailedUpdateRunLeavesTheUpdateThatWaits(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(e *env){
		"no site": func(e *env) { e.offline() },
		"a refused release": func(e *env) {
			e.site.Publish("1.2.0", script("1.2.0"))
			e.site.SetAsset("1.2.0", "SHA256SUMS.sig", []byte("ed25519 0000000000000000 AAAA\n"))
		},
	} {
		e := updated(t, setup{journal: atServices()})
		e.busy(true, "a")
		spoil(e)
		e.updateNow()
		if p := e.progress(); p.Outcome != outcomeFailed {
			t.Errorf("%s: %+v", name, p)
		}
		e.wantProceeds(name, 0)
	}
}

// With nothing newer a service that still runs the version before moves at once, and a
// turn that this ends is named.
func TestUpdateRunNamesTheTurnOfAServiceLeftBehind(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{})
	e.binAt("1.1.0")
	e.busy(true, "a")
	e.health("1.1.0", "1.1.0")
	e.updateNow()
	if p := e.progress(); p.State != runNone || !slices.Equal(p.Lines, []string{"Working now and interrupted by the update: a."}) || e.runs("a") != "1.1.0" {
		t.Errorf("%+v, a runs %q", p, e.runs("a"))
	}
}

// An update that was written down for the keeper and not sent is sent by the next warden.
func TestAnUpdateAskedForThatWasNotSentIsSentByTheNextWarden(t *testing.T) {
	t.Parallel()
	j := askedAt(switchlog.StageWarden, "")
	j.Driver = nil
	e := newEnv(t, setup{update: "nestbox = \"off\"\n", journal: j})
	if up := e.handed(); len(up) != 1 || up[0].ID != j.ID {
		t.Fatalf("handed over %+v", up)
	}
}

// Ctrl+C on a nestbox update that joined a check by itself ends what the user asked for, and
// not the other's journal.
func TestACancelLeavesTheUpdateByItselfThatWasJoined(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
	read := e.m.readExe
	e.m.readExe = func(ctx context.Context, c clock.Clock, exe string) (placing.Says, error) {
		e.post(asked.OpUpdate, struct{}{})
		e.post(OpUpdateCancel, struct{}{})
		return read(ctx, c, exe)
	}
	e.Advance(time.Hour)
	if p, up := e.progress(), e.handed(); p.Outcome != outcomeCancelled || len(up) != 1 || up[0].Caller != switchlog.CallerAutomatic || e.m.st.LastSwitch != nil {
		t.Fatalf("%+v, handed over %+v, the last switch %+v", p, up, e.m.st.LastSwitch)
	}
}

// An update asked for goes on beside an extension that the new version cannot run, and
// names it.
func TestAnUpdateAskedForNamesTheExtensionsThatWillRest(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	e.installExtension("notes", "1.0.0", 1)
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
	e.updateNow()
	p, up := e.progress(), e.handed()
	if len(up) != 1 || len(up[0].Extensions) != 1 || up[0].Extensions[0].Name != "notes" || len(p.Extensions) != 1 || len(p.Lines) != 1 || !strings.Contains(p.Lines[0], "notes") {
		t.Fatalf("%+v, handed over %+v", p, up)
	}
}

func TestAnUpdateAskedForOnAFullDiskSaysBothFigures(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
	e.fullAt(1)
	e.updateNow()
	if p := e.progress(); p.Code != switchlog.CodeNoSpace || !strings.Contains(p.Error, " needs ") || !strings.Contains(p.Error, " are free") || e.journal() != nil {
		t.Errorf("%+v, journal %+v", p, e.journal())
	}
}

// A release whose program is not what was signed is refused, for the user too: nothing
// says any more that an update to it waits.
func TestAReleaseWithAWrongProgramIsRefused(t *testing.T) {
	t.Parallel()
	for name, i := range map[string]string{"one that converts": "1.1.0", "one that does not": "1.0.0"} {
		e := newEnv(t, setup{update: hourly})
		publish(e.site, info("1.1.0", i, "1.0.0"))
		e.site.SetAsset("1.1.0", fakerelease.Named("1.1.0"), []byte("another program"))
		if i == "1.1.0" {
			e.Advance(time.Hour)
			if e.waits() != "1.1.0" {
				t.Fatalf("%s: %q waits", name, e.waits())
			}
		}
		e.updateNow()
		if p := e.progress(); p.Outcome != outcomeFailed || p.Code != "hash_mismatch" {
			t.Errorf("%s: %+v", name, p)
		}
		if v := e.m.Versions(); v.Outcome != api.OutcomeRefused || v.Reason != "hash_mismatch" || e.waits() != "" {
			t.Errorf("%s: %s %s, %q waits", name, v.Outcome, v.Reason, e.waits())
		}
		tried := e.site.Hits("1.1.0", fakerelease.Named("1.1.0"))
		e.Advance(3 * time.Hour)
		if n := e.site.Hits("1.1.0", fakerelease.Named("1.1.0")) - tried; n != 0 || e.m.Versions().Outcome != api.OutcomeRefused || e.waits() != "" {
			t.Errorf("%s: by itself fetched %d times, %s, %q waits", name, n, e.m.Versions().Outcome, e.waits())
		}
		if x := e.m.vers["1.1.0"]; x == nil || x.State != items.Refused {
			t.Errorf("%s: record %+v", name, x)
		}
	}
}

// An update that the user asked for and whose release cannot be used ends as a failure
// that names the reason.
func TestAnUpdateAskedForSaysThatItsReleaseWasRefused(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(e *env){
		"bad_signature": func(e *env) { e.site.SetAsset("1.1.0", "SHA256SUMS.sig", []byte("ed25519 0000000000000000 AAAA\n")) },
		"release_info":  func(e *env) { e.site.SetAsset("1.1.0", "release.json", []byte("{}")) },
	} {
		for _, again := range []bool{false, true} {
			e := newEnv(t, setup{update: hourly})
			publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
			spoil(e)
			if again { // refused before by a check of its own
				e.Advance(time.Hour)
			}
			e.updateNow()
			p := e.progress()
			if p.Outcome != outcomeFailed || p.Code == "" || !strings.HasPrefix(p.Error, "nestbox 1.1.0 was refused (") {
				t.Errorf("%s, refused before %v: %+v", name, again, p)
			}
		}
	}
}

// What an update waited for is not shown any more once it has ended.
func TestAJobThatHasEndedIsNotWaitedForAnyMore(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, needsClaude("1.1.0"))
	e.job(jobs.Backup, true)
	e.updateNow()
	if s := e.m.Versions().Switch; s == nil || s.WaitingFor != jobs.Backup {
		t.Fatalf("shown %+v", s)
	}
	e.w.fetching = true
	e.job(jobs.Backup, false)
	if s := e.m.Versions().Switch; s == nil || s.Stage != "check" || s.WaitingFor != "" {
		t.Errorf("while Claude Code is fetched: %+v", s)
	}
}

// An update asked for waits for the Claude Code that is asked for with it, and says that
// it comes along.
func TestAnUpdateAskedForWaitsForTheClaudeCodeThatComesAlong(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }, update: "nestbox = \"off\"\n"})
	e.w.fetching = true
	e.updateNow()
	if n := len(e.Keeper.Given); n != 0 || !e.w.coming() {
		t.Fatalf("handed over %d times while it is fetched", n)
	}
	e.w.fetching, e.w.comes = false, "2.1.351"
	e.w.judged()
	e.Settle()
	if g := e.Keeper.Given; len(g) != 1 || g[0].Claude == nil || g[0].Claude.To != "2.1.351" {
		t.Errorf("handed over %+v", g)
	}
}

// Where the Claude Code before is below the lowest one there is no second try: the update
// goes back, and nothing is said against the new one.
func TestThereIsNoSecondTryWithAClaudeCodeThatIsTooOld(t *testing.T) {
	t.Parallel()
	for _, old := range []bool{false, true} {
		e := updated(t, setup{folders: []string{"web"}, journal: askedAt(switchlog.StageWarden, ""), were: []string{"web"}})
		e.w.comes, e.w.old = "2.1.401", old
		e.online("web", "starting", "")
		e.SwitchGoesTo(askedAt(switchlog.StageServices, ""))
		e.Advance(specLook)
		e.Advance(api.OnlineWait + time.Second)
		if got := e.judged(); (len(got) == 1 && !got[0].OK) != old || e.w.verdict != "taken back" {
			t.Errorf("too old %v: told the keeper %+v, the Claude Code %q", old, got, e.w.verdict)
		}
	}
}

// A new Claude Code is held back from the check on, not only once an update is found.
func TestAnUpdateMayComeWhileItIsLookedFor(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	if e.w.coming() {
		t.Error("with nothing under way")
	}
	e.m.checking = true
	if !e.w.coming() {
		t.Error("during a check")
	}
	e.m.checking = false
}
