package nestbox

import (
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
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

// brought is the new version's warden in the stage `services` of an update asked for from
// the folder asked, with the services online that ran before.
func brought(t *testing.T, asked string) *env {
	t.Helper()
	folders := []string{"docs", "web"}
	e := updated(t, setup{folders: folders, journal: askedAt(switchlog.StageWarden, asked), were: folders})
	e.SwitchGoesTo(askedAt(switchlog.StageServices, asked))
	return e
}

// One service is restarted onto the new version though a turn runs in it, the others run
// on, and once it is online the keeper is told to go on, once.
func TestAnUpdateAskedForTriesOneServiceWhileTheOthersRunOn(t *testing.T) {
	t.Parallel()
	e := brought(t, "docs")
	e.busy(true, "web", "docs", core.EntryFolder)
	e.Advance(specLook)
	e.wantRestarts("in the stage services", "web")
	if e.runs("web") != "1.1.0" || len(e.judged()) != 1 && len(e.judged()) != 0 {
		t.Fatalf("web runs %q", e.runs("web"))
	}
	if !core.JobRuns(e.w.c, jobs.Switch) {
		t.Error("a job would begin meanwhile")
	}
	got := e.judged()
	if len(got) == 0 {
		e.online("web", "online", "")
		got = e.judged()
	}
	if !slices.Equal(got, []ipc.SwitchCanary{{Folder: "web", OK: true}}) {
		t.Fatalf("told the keeper %+v", got)
	}
	e.wantProceeds("before the keeper has written it down", 0)
	j := askedAt(switchlog.StageServices, "docs")
	j.Canary = &switchlog.Canary{Folder: "web", OK: true}
	e.SwitchGoesTo(j)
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
		len(p.Lines) != 2 || p.Lines[0] != "Working now and interrupted by the update: a." {
		t.Errorf("%+v", p)
	}
	e.wantProceeds("asked for", 1)
	e.wantRestarts("asked for", core.EntryFolder)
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
	if len(up) != 1 || len(up[0].Extensions) != 1 || up[0].Extensions[0].Name != "notes" || len(p.Extensions) != 1 || len(p.Lines) != 2 || !strings.Contains(p.Lines[0], "notes") {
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
			e.updateRun(coredecl.UpdateArgs{})
			p := e.progress()
			if p.Outcome != outcomeFailed || p.Code == "" || !strings.HasPrefix(p.Error, "nestbox 1.1.0 was refused (") {
				t.Errorf("%s, refused before %v: %+v", name, again, p)
			}
		}
	}
}
