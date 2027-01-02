package nestbox

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
)

// An update by itself that converts nothing, in which the services come over.

// comingOver is a warden of the new version whose services run the version before, those of
// online being online when the switch began.
func comingOver(t *testing.T, folders, online []string, more ...func(*setup)) *env {
	t.Helper()
	s := setup{folders: folders, journal: atWarden(), were: online}
	for _, f := range more {
		f(&s)
	}
	if s.were == nil {
		s.were = []string{}
	}
	e := updated(t, s)
	e.w.judges = true
	for _, f := range folders {
		e.online(f, map[bool]string{true: "online", false: "down"}[slices.Contains(online, f)], "")
	}
	e.SwitchGoesTo(atFirst())
	e.Advance(specLook)
	return e
}

func atWarden() *switchlog.Journal {
	j := journalAt(switchlog.KindRolling, switchlog.CallerAutomatic, switchlog.StageWarden)
	j.Trial = &switchlog.Trial{Seconds: 120}
	return j
}

// passes has the keeper write down that the first service passed.
func (e *env) passes(folder string) {
	e.T.Helper()
	j := atServices()
	j.Canary.Folder = folder
	e.SwitchGoesTo(j)
	e.Advance(specLook)
}

// network says whether the host reaches the backend.
func (e *env) network(there bool) {
	e.T.Helper()
	e.w.c.Publish(facts.SetNetwork(there))
	e.Settle()
}

func (e *env) wantJudged(when string, want ...ipc.SwitchCanary) {
	e.T.Helper()
	if got := e.judged(); !slices.Equal(got, want) {
		e.T.Fatalf("%s: told the keeper %+v, want %+v", when, got, want)
	}
}

func TestByItselfOneIdleServiceComesOverFirstAndTheOthersAfterIt(t *testing.T) {
	t.Parallel()
	all := []string{"api", "docs", "web"}
	e := comingOver(t, all, all)
	e.wantRestarts("at first", "api")
	e.Advance(api.OnlineWait / 2)
	e.online("api", "online", "")
	e.wantJudged("once it is online", ipc.SwitchCanary{Folder: "api", OK: true})
	e.wantRestarts("until the keeper has it", "api")
	e.passes("api")
	e.wantRestarts("after it", "api", "docs", "entry", "web")
}

// A version on which nothing comes online takes one folder down and no other.
func TestByItselfAVersionOnWhichTheFirstServiceStaysDownTwiceFails(t *testing.T) {
	t.Parallel()
	all := []string{"api", "docs", "web"}
	e := comingOver(t, all, all)
	e.online("api", "down", "exit 1")
	e.Advance(api.OnlineWait)
	e.wantJudged("after the first start")
	e.wantRestarts("once more", "api", "api")
	e.Advance(api.OnlineWait - 2*time.Second)
	e.wantJudged("within the second wait")
	e.Advance(4 * time.Second)
	e.wantJudged("after both", ipc.SwitchCanary{Folder: "api", Reason: reasonNotOnline})
	e.wantRestarts("after both", "api", "api")
	e.wantProceeds("after both", 0)
}

func TestByItselfTheSecondStartPassesToo(t *testing.T) {
	t.Parallel()
	e := comingOver(t, []string{"api", "docs"}, []string{"api", "docs"})
	e.online("api", "down", "not_online_after_start")
	e.Advance(api.OnlineWait)
	e.online("api", "online", "")
	e.wantJudged("after the second", ipc.SwitchCanary{Folder: "api", OK: true})
}

// The other ways in which a first service says nothing against a version do not pass it
// either, since nobody waits for this update.
func TestByItselfTheFirstServiceWaitsForTheNetwork(t *testing.T) {
	t.Parallel()
	e := comingOver(t, []string{"api", "docs"}, []string{"api", "docs"})
	e.online("api", "down", "unreachable")
	e.network(false)
	e.Advance(3 * api.OnlineWait)
	e.wantJudged("without a network")
	e.wantRestarts("without a network", "api")
	e.network(true)
	e.Advance(api.OnlineWait - time.Second)
	e.wantRestarts("its time begins again", "api")
	e.Advance(2 * time.Second)
	e.wantRestarts("after its time", "api", "api")

	e = comingOver(t, []string{"api"}, []string{"api"})
	e.online("api", "starting", facts.ReasonAlreadyServed)
	e.Advance(2 * api.OnlineWait)
	e.wantJudged("while it is served elsewhere")
	e.online("api", "online", "")
	e.wantJudged("once it is not", ipc.SwitchCanary{Folder: "api", OK: true})
}

func TestByItselfNoServiceIsTriedWithoutANetwork(t *testing.T) {
	t.Parallel()
	all := []string{"api", "docs"}
	s := setup{folders: all, journal: atWarden(), were: all}
	e := updated(t, s)
	e.w.judges = true
	e.network(false)
	for _, f := range all {
		e.online(f, "down", "unreachable")
	}
	e.SwitchGoesTo(atFirst())
	e.Advance(time.Hour)
	e.wantRestarts("without a network")
	e.wantJudged("without a network")
	e.network(true)
	for _, f := range all {
		e.online(f, "online", "")
	}
	e.Advance(specLook)
	e.wantRestarts("with one", "api")
}

func TestByItselfAFirstServiceThatNeedsAPersonGivesItsPlaceToAnother(t *testing.T) {
	t.Parallel()
	e := comingOver(t, []string{"api", "docs"}, []string{"api", "docs"})
	e.w.c.Services().Hold(ipc.Folder("api"), "test")
	e.online("api", "needs_action", "trust_refused")
	e.Advance(specLook)
	e.wantJudged("for one that needs a person")
	e.wantRestarts("another", "api", "docs")
	e.online("docs", "online", "")
	e.wantJudged("by the other", ipc.SwitchCanary{Folder: "docs", OK: true})
}

// One whose folder goes meanwhile, as with its disk, gives its place too, whether its
// process still runs or not and also in its second start.
func TestByItselfAFirstServiceWhosePathGoesGivesItsPlaceToAnother(t *testing.T) {
	t.Parallel()
	for _, again := range []bool{false, true} {
		e := comingOver(t, []string{"api", "docs"}, []string{"api", "docs"})
		want := []string{"api", "docs"}
		if again {
			e.Advance(api.OnlineWait)
			want = []string{"api", "api", "docs"}
		}
		e.w.c.Services().Hold(ipc.Folder("api"), "path_missing")
		e.w.c.Publish(facts.SetPathPresent("api", false))
		e.online("api", "down", "path_missing")
		e.Advance(specLook)
		e.wantJudged("for one whose path is gone")
		e.wantRestarts("another", want...)
	}
}

// The warden ends while the first service is judged: the next one goes on with that folder,
// also where one that was down before runs the new version by now, and takes the process
// before, which still ends, for no sign of the new version.
func TestByItselfTheNextWardenGoesOnWithTheFirstService(t *testing.T) {
	t.Parallel()
	e := comingOver(t, []string{"api", "docs", "web"}, []string{"docs", "web"})
	e.wantRestarts("the first one", "docs")
	e.w.c.Services().WhenIdle(ipc.Folder("api"), whenidle.Action{Kind: whenidle.Restart, Reason: "requested", Now: true})
	e.Settle()
	e.w.restarts = nil
	e.Restart()
	for _, f := range []string{"api", "docs"} {
		e.online(f, "starting", "")
	}
	e.Advance(specLook)
	e.wantRestarts("after a restart of the warden")
	e.wantJudged("after a restart of the warden")
	e.online("docs", "online", "")
	e.wantJudged("once it is online", ipc.SwitchCanary{Folder: "docs", OK: true})

	both := []string{"api", "docs"}
	e = updated(t, setup{folders: both, journal: atWarden(), were: both})
	e.Keeper.Lingers = true
	e.SwitchGoesTo(atFirst())
	e.Advance(specLook)
	e.Restart()
	e.online("api", "online", "") // the process before, which still ends
	e.Advance(specLook)
	e.wantJudged("by the process before")
}

// Where nothing waits for idle folders one is tried first all the same, and so where the
// user asks to finish the update; a second start that waits for its folder is made then.
func TestOneFolderGoesFirstWhateverTheUpdateWaitsFor(t *testing.T) {
	t.Parallel()
	both := []string{"api", "docs"}
	e := updated(t, setup{folders: both, journal: atWarden(), were: both, update: "restart = \"now\"\n"})
	e.w.judges = true
	e.busy(true, both...)
	e.SwitchGoesTo(atFirst())
	e.Advance(specLook)
	e.wantRestarts("without waiting", "api")
	e.online("api", "online", "")
	e.wantJudged("without waiting", ipc.SwitchCanary{Folder: "api", OK: true})

	e = comingOver(t, both, both)
	e.busy(true, both...)
	e.Advance(api.OnlineWait + time.Second)
	e.wantRestarts("its second start waits", "api")
	e.updateNow()
	e.Advance(specLook)
	e.wantRestarts("asked for", "api", "api")
}

// The keeper's word that the process before has ended and that the next one runs can come
// at once, and the verdict still be that on the one before: it says nothing of the new version.
func TestTheVerdictOnTheProcessBeforePassesNoService(t *testing.T) {
	t.Parallel()
	for name, at := range map[string]func(stage string) *switchlog.Journal{
		"by itself": func(stage string) *switchlog.Journal {
			return map[string]*switchlog.Journal{switchlog.StageWarden: atWarden(), switchlog.StageServices: atFirst()}[stage]
		},
		"asked for": func(stage string) *switchlog.Journal { return askedAt(stage, "") },
	} {
		both := []string{"api", "docs"}
		e := updated(t, setup{folders: both, journal: at(switchlog.StageWarden), were: both})
		p, _ := e.w.c.Servers().State("api")
		before := facts.RunOf(p)
		e.w.c.Publish(facts.SetOnline(ipc.Folder("api"), facts.Verdict{State: "online", Run: before}))
		e.Settle()
		e.SwitchGoesTo(at(switchlog.StageServices))
		e.Advance(specLook)
		e.wantRestarts(name, "api")
		if now, _ := e.w.c.Servers().State("api"); facts.RunOf(now) == before {
			t.Fatalf("%s: the process before still runs", name)
		}
		e.wantJudged(name + ", by the process before")
		now, _ := e.w.c.Servers().State("api")
		e.w.c.Publish(facts.SetOnline(ipc.Folder("api"), facts.Verdict{State: "online", Run: facts.RunOf(now)}))
		e.Settle()
		e.wantJudged(name+", by its own", ipc.SwitchCanary{Folder: "api", OK: true})
	}
}

// says publishes a verdict on a run of the folder's service.
func (e *env) says(folder string, v facts.Verdict, of facts.Run) {
	e.T.Helper()
	v.Run = of
	e.w.c.Publish(facts.SetOnline(ipc.Folder(folder), v))
	e.Settle()
}

func (e *env) runOf(folder string) facts.Run {
	p, _ := e.w.c.Servers().State(folder)
	return facts.RunOf(p)
}

// A cause that a person has to clear can be read in the last words of the process before,
// and holds the next one: it says nothing against the version.
func TestACauseReadFromTheProcessBeforeFailsNoVersion(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{folders: []string{"api"}, journal: askedAt(switchlog.StageWarden, ""), were: []string{"api"}})
	before := e.runOf("api")
	e.w.judges = true
	e.SwitchGoesTo(askedAt(switchlog.StageServices, ""))
	e.Advance(specLook)
	e.says("api", facts.Verdict{State: "needs_action", Reason: "remote_control_disabled"}, before)
	e.wantJudged("held for a person", ipc.SwitchCanary{Folder: "api", OK: true, Reason: "remote_control_disabled"})
}

// Nor does a service whose process was over before it was chosen pass by what is known of it.
func TestTheVerdictOnAProcessThatIsOverPassesNoService(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{folders: []string{"api"}, journal: atWarden(), were: []string{"api"}})
	before := e.runOf("api")
	e.w.plugin = "1.1.0"
	e.Keeper.Exit("api", 1)
	e.says("api", facts.Verdict{State: "online"}, before)
	e.SwitchGoesTo(atFirst())
	e.Advance(specLook)
	if e.runOf("api") == before {
		t.Fatal("the process before still runs")
	}
	e.wantJudged("by a process that is over")
}

// The others wait for each other, and the keepers' change for all of them, by their new
// processes alone.
func TestTheOthersCountAsBackByTheirNewProcesses(t *testing.T) {
	t.Parallel()
	all := []string{"api", "docs", "web"}
	for _, now := range []bool{true, false} {
		s := setup{folders: all, journal: atWarden(), were: all}
		if now {
			s.update = "restart = \"now\"\n"
		}
		e := updated(t, s)
		were := map[string]facts.Run{}
		for _, f := range all {
			were[f] = e.runOf(f)
			e.says(f, facts.Verdict{State: "online"}, were[f])
		}
		e.SwitchGoesTo(atServices())
		e.Advance(specLook)
		restarted := len(e.w.restarts)
		for _, f := range all {
			e.says(f, facts.Verdict{State: "online"}, were[f])
		}
		e.Advance(specLook)
		if now { // none is waited for before the keepers change
			if restarted != 1 || len(e.w.restarts) != 1 {
				t.Errorf("one after the other: %q", e.w.restarts)
			}
			continue
		}
		e.wantProceeds("by the processes before", 0)
		for range all {
			for _, f := range append([]string{"entry"}, all...) {
				if run := e.runOf(f); run != were[f] {
					e.says(f, facts.Verdict{State: "online"}, run)
				}
			}
			e.Advance(specLook)
		}
		e.wantProceeds("by their own", 1)
	}
}

// What a folder was before the update counts: one that was down then says nothing, one
// that came online since does, and where the new version's warden has all of them go down
// one is tried all the same.
func TestByWhichServicesAnUpdateByItselfIsJudged(t *testing.T) {
	t.Parallel()
	e := comingOver(t, []string{"api", "docs"}, []string{"docs"})
	e.wantRestarts("one was down before", "docs")

	e = comingOver(t, []string{"api"}, nil)
	e.wantJudged("the only one was down before", ipc.SwitchCanary{OK: true})
	e.passes("")
	e.wantRestarts("it comes over without", "api", "entry")

	s := setup{folders: []string{"api"}, journal: atWarden(), were: []string{}}
	e = updated(t, s)
	e.w.judges = true
	e.online("api", "down", "")
	e.online("api", "online", "") // as after a wake
	e.SwitchGoesTo(atFirst())
	e.Advance(specLook)
	e.wantRestarts("it came online since", "api")
	e.wantJudged("it came online since")

	both := []string{"api", "docs"}
	e = updated(t, setup{folders: both, journal: atWarden(), were: both})
	e.w.judges = true
	e.online("docs", "online", "")
	e.online("api", "down", "exit 1")
	e.SwitchGoesTo(atFirst())
	e.Advance(specLook)
	e.wantRestarts("one went down since", "docs")

	e = updated(t, setup{folders: both, journal: atWarden(), were: both})
	e.w.judges = true
	e.online("docs", "down", "exit 1")
	e.online("api", "down", "exit 1")
	e.SwitchGoesTo(atFirst())
	e.Advance(specLook)
	e.wantRestarts("both went down since", "api")
	e.wantJudged("both went down since")
}

func TestByItselfAFolderWithOptionsToBeTriedIsNotTheFirst(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{folders: []string{"api", "docs"}, journal: atWarden(), were: []string{"api", "docs"}})
	e.busy(true, "api")
	e.w.c.Services().WhenIdle(ipc.Folder("api"), whenidle.Action{Kind: whenidle.Apply, Name: "x", Reason: "apply"})
	e.Settle()
	if !e.m.untried("api") || e.m.untried("docs") {
		t.Error("options that wait for the next restart are not seen")
	}
	good, waits, down := candidate{name: "a"}, candidate{name: "b", untried: true}, candidate{name: "c", down: true}
	for _, c := range []struct{ from, want []candidate }{
		{[]candidate{down, waits, good}, []candidate{good}},
		{[]candidate{down, waits}, []candidate{waits}},
		{[]candidate{down}, []candidate{down}},
		{nil, nil},
	} {
		if got := preferred(c.from); !slices.Equal(got, c.want) {
			t.Errorf("of %+v: %+v", c.from, got)
		}
	}
}

// Every service was online on the version before and is down by now: the next warden, in
// the stage in which everything starts anew, still knows by which it is judged.
func TestWhichServicesWereOnlineOutlastsTheWardens(t *testing.T) {
	t.Parallel()
	both := []string{"api", "docs"}
	e := comingOver(t, both, both)
	e.online("api", "online", "")
	e.passes("api")
	for _, f := range both {
		e.online(f, "down", "exit 1")
	}
	e.w.were = nil // as the last warden has them
	j := journalAt(switchlog.KindRolling, switchlog.CallerAutomatic, switchlog.StageStart)
	j.Canary = &switchlog.Canary{Folder: "api", OK: true}
	e.SwitchGoesTo(j)
	e.Restart()
	before := len(e.judged())
	e.Advance(specLook)
	if got := e.judged()[before:]; len(got) != 0 {
		t.Fatalf("passed by none: %+v", got)
	}
	e.Advance(api.OnlineWait + time.Second)
	if got := e.judged()[before:]; len(got) != 1 || got[0].OK {
		t.Errorf("told the keeper %+v", got)
	}
}
