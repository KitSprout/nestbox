package selfupdate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysinfo"
)

// post sends a request of a terminal without letting the loop run.
func (e *env) post(op string, args any) {
	e.T.Helper()
	req, err := api.NewRequest(op, "", args)
	if err != nil {
		e.T.Fatal(err)
	}
	req.TTY = true
	e.W.Request(coretest.Terminal(), req, func(api.Response) {})
}

// restarted is the host once a new warden runs, as after the first service was
// switched to a newer Claude Code: that one is in use by now.
func (e *env) restarted() {
	e.w.claude = "2.1.401"
	e.Restart()
}

// The new keeper counts itself on trial until a health request after
// bin/nestbox has moved, and takes no switch until then.
func TestTheSwitchWaitsUntilTheNewKeeperIsNoLongerOnTrial(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	e.binAt("0.9.0")
	e.Keeper.Trial = &ipc.KeeperTrial{Version: "1.0.0", Attempts: 1}
	e.Restart()
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); p.State != runGoing || !slices.Equal(p.Lines, []string{"Waiting for the update on trial to end."}) || len(e.upgrades(ipc.TypeSwitch)) != 0 {
		t.Fatalf("on trial: %+v", p)
	}
	e.Keeper.Trial = &ipc.KeeperTrial{Version: "1.0.0", Attempts: 1, Stable: true}
	e.Advance(time.Minute) // the next health request
	if p := e.progress(); p.Outcome != outcomeStarted || len(e.upgrades(ipc.TypeSwitch)) != 1 {
		t.Errorf("%+v, %d switches", p, len(e.upgrades(ipc.TypeSwitch)))
	}
	if j := e.journal(); j == nil || j.Result != nil {
		t.Errorf("journal %+v", j)
	}
}

func TestAKeeperThatSaysItIsStillOnTrialIsAskedAgain(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	e.Keeper.Trial = &ipc.KeeperTrial{Version: "1.0.0", Attempts: 1, Stable: true} // the warden has not heard of it
	ends := false
	e.Keeper.TrialEnds = func(ipc.KeeperTrial) bool { return ends }
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); p.State != runGoing || e.standing() == nothingStands || len(e.EventsOf("nestbox_rolled_back")) != 0 {
		t.Fatalf("%+v, standing %q", p, e.standing())
	}
	if j := e.journal(); j.UnderWay() {
		t.Errorf("a switch that nobody took is left: %+v", j)
	}
	ends = true
	e.Advance(time.Minute)
	if p := e.progress(); p.Outcome != outcomeStarted || !e.journal().UnderWay() {
		t.Errorf("%+v", p)
	}
}

func TestACommandThatJoinsACheckIsNeverLeftWaiting(t *testing.T) {
	t.Parallel()
	auto := func(before func(*fakerelease.NestboxSite)) *env {
		return newEnv(t, setup{update: hourly, before: before})
	}
	// Each joins while the release found is being fetched.
	for name, c := range map[string]struct {
		exe  func(*env) (exeSays, error)
		more func(*fakerelease.NestboxSite)
	}{
		"it is placed":        {func(*env) (exeSays, error) { return exeSays{Version: "1.0.1"}, nil }, nil},
		"it cannot be placed": {func(*env) (exeSays, error) { return exeSays{}, os.ErrPermission }, nil},
		"it is refused":       {func(*env) (exeSays, error) { return exeSays{Version: "9.9.9"}, nil }, nil},
	} {
		e := auto(nil)
		publish(e.site, info("1.0.1", "1.0.0", "1.0.0"))
		joined := false
		e.m.readExe = func(context.Context, clock.Clock, string) (exeSays, error) {
			if !joined {
				joined = true
				e.post(coredecl.OpUpdateNw, struct{}{})
			}
			return c.exe(e)
		}
		e.Advance(time.Hour)
		if p := e.progress(); !joined || p.State != runNone && p.State != runEnded {
			t.Errorf("%s: %+v", name, p)
		}
	}

	// One that finds a conversion takes that, and no lower release beside it.
	e := auto(nil)
	publish(e.site, info("1.1.0", "1.1.0", "1.0.0"), info("1.0.1", "1.0.0", "1.0.0"))
	joined := false
	e.m.readExe = func(ctx context.Context, clk clock.Clock, exe string) (exeSays, error) {
		if !joined {
			joined = true
			e.post(coredecl.OpUpdateNw, struct{}{})
		}
		return fakeReadExe(ctx, clk, exe)
	}
	e.Advance(time.Hour)
	if p := e.progress(); p.To != "1.1.0" || p.Outcome != outcomeStarted || len(e.tried()) != 0 {
		t.Errorf("%+v, tried %v", p, e.tried())
	}
}

func TestAnUpdateRunAfterACancelledOneIsCheckedForAnew(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
	e.post(coredecl.OpUpdateNw, struct{}{})
	e.post(OpUpdateCancel, struct{}{})
	e.post(coredecl.OpUpdateNw, struct{}{}) // before the first one's check is back
	e.Settle()
	if p := e.progress(); p.State != runNone || e.m.vers["1.1.0"] == nil {
		t.Errorf("%+v", p)
	}
}

func TestClaudeCodeCanBeCancelledUntilItsFirstServiceIsSwitched(t *testing.T) {
	t.Parallel()
	i := needsClaude("1.1.0")
	e := convertEnv(t, setup{}, i)
	e.updateRun(coredecl.UpdateArgs{})
	was := e.w.wanted
	if e.w.wanted == nil || !e.cancel() || e.standing() != nothingStands {
		t.Fatalf("%+v, standing %q", e.progress(), e.standing())
	}
	e.Settle()
	if e.w.wanted != nil {
		t.Error("the version is still wanted")
	}
	was.Begin() // too late: nothing of it counts any more
	was.Done("")
	e.Settle()
	if p := e.progress(); p.Outcome != outcomeCancelled || e.journal() != nil || e.standing() != nothingStands {
		t.Errorf("%+v, standing %q", p, e.standing())
	}
}

func TestARequestThatOnlyWaitedIsDroppedAtARestartAndTold(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{update: hourly}, toOne())
	e.w.c.Publish(facts.SetRestartBlock("backup", true))
	e.updateRun(coredecl.UpdateArgs{})
	if e.standing() == nothingStands {
		t.Fatal("nothing stands")
	}
	e.Restart()
	if p := e.progress(); p.State != "" || e.standing() != nothingStands || e.journal() != nil {
		t.Fatalf("%+v, standing %q", p, e.standing())
	}
	if s := e.switchText(); s != "1.1.0 needs 'nestbox update run'; the update to 1.1.0 was dropped: nestbox restarted before it began" {
		t.Errorf("shown as %q", s)
	}
}

func TestAnUpdateGoesOnToTheVersionItWasGivenFor(t *testing.T) {
	t.Parallel()
	e := begunEnv(t)
	e.site.PublishInfo(info("1.2.0", "1.2.0", "1.0.0"), target("1.2.0"))
	e.restarted()
	if j := e.journal(); j == nil || j.To != "1.1.0" {
		t.Errorf("journal %+v, %+v", j, e.progress())
	}

	gone := begunEnv(t)
	gone.site.Withdraw("1.1.0")
	gone.site.PublishInfo(info("1.2.0", "1.2.0", "1.0.0"), target("1.2.0"))
	gone.restarted()
	if p := gone.progress(); gone.journal() != nil || p.Outcome != outcomeFailed || p.Code != "no_such_version" ||
		p.Error != "nestbox 1.1.0 is no longer published." || gone.standing() != nothingStands {
		t.Errorf("%+v, standing %q", p, gone.standing())
	}
}

func TestAnUpdateTakenUpAgainTriesTheSiteAFewTimes(t *testing.T) {
	t.Parallel()
	for name, back := range map[string]bool{"the network comes back": true, "it does not": false} {
		e := begunEnv(t)
		src := e.m.src
		e.m.site.APIBase, e.m.site.DownloadBase = "http://127.0.0.1:1", "http://127.0.0.1:1"
		e.restarted()
		if p := e.progress(); p.State != runChecking || !p.Begun || p.To != "1.1.0" {
			t.Fatalf("%s: %+v", name, p)
		}
		if back {
			e.m.src = src
		}
		e.Advance(resumeTries * resumeAgain)
		p := e.progress()
		if back && (p.Outcome != outcomeStarted || e.journal() == nil) || !back && (p.Outcome != outcomeFailed || p.Code != codeCheckFailure || e.standing() != nothingStands) {
			t.Errorf("%s: %+v, standing %q", name, p, e.standing())
		}
	}
}

// The automatic check comes due while an update is taken up again: it neither
// ends that nor takes a lower release meanwhile.
func TestAnAutomaticCheckLeavesAnUpdateTakenUpAgainAlone(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{update: hourly}, needsClaude("1.1.0"), info("1.0.1", "1.0.0", "1.0.0"))
	took := len(e.tried())
	e.updateRun(coredecl.UpdateArgs{})
	e.w.wanted.Begin()
	e.Advance(time.Hour - 45*time.Second) // due between the second and the third try
	src := e.m.src
	e.m.site.APIBase, e.m.site.DownloadBase = "http://127.0.0.1:1", "http://127.0.0.1:1"
	e.restarted()
	e.Advance(2*resumeAgain + time.Second)
	if p := e.progress(); p.State != runChecking || p.To != "1.1.0" || e.standing() == nothingStands {
		t.Fatalf("once the check was due: %+v, standing %q", p, e.standing())
	}
	e.m.src = src
	e.Advance(2 * resumeAgain)
	if p := e.progress(); p.Outcome != outcomeStarted || e.journal() == nil || len(e.tried()) != took {
		t.Errorf("%+v, tried %v", p, e.tried())
	}
}

// Update run joins an update that is being taken up again. What it asked for
// does not wait for a later check when that one fails.
func TestAnUpdateRunThatJoinsOneTakenUpAgainEndsWithIt(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{update: hourly}, needsClaude("1.1.0"))
	e.updateRun(coredecl.UpdateArgs{})
	e.w.wanted.Begin()
	src := e.m.src
	e.m.site.APIBase, e.m.site.DownloadBase = "http://127.0.0.1:1", "http://127.0.0.1:1"
	e.restarted()
	e.updateRun(coredecl.UpdateArgs{Now: true})
	e.Advance(resumeTries * resumeAgain)
	if p := e.progress(); p.Outcome != outcomeFailed || p.Code != codeCheckFailure || e.m.asked != nil {
		t.Fatalf("%+v, asked %+v", p, e.m.asked)
	}
	e.m.src = src
	e.site.PublishInfo(info("1.0.1", "1.0.0", "1.0.0"), target("1.0.1"))
	e.Advance(time.Hour)
	if !slices.Equal(e.tried(), []string{"1.0.1"}) || e.m.optsFor("1.0.1").Now {
		t.Errorf("the next check: tried %v with %+v", e.tried(), e.m.optsFor("1.0.1"))
	}
}

// Whatever ends an update while the site is read for it: the next one is not
// left to a read that no longer counts.
func TestAnUpdateRunAfterOneTakenUpAgainHasEndedIsCheckedForAnew(t *testing.T) {
	t.Parallel()
	e := begunEnv(t)
	r := e.m.newRun(switchlog.Asker{Type: switchlog.AskedByTerminal})
	r.resumed, r.own, r.p.Begun, r.p.To = true, true, true, "1.1.0"
	e.m.findAgain(r)
	e.m.abandonCheck()
	e.m.fail(switchlog.CodeStartFailed, "ended meanwhile")
	e.post(coredecl.OpUpdateNw, struct{}{}) // before the read is back
	e.Settle()
	if p := e.progress(); p.State == runChecking {
		t.Errorf("%+v", p)
	}
}

// The keeper refuses a switch while its journal cannot be written any more: it
// would begin by itself later, although it was told as refused.
func TestARefusedSwitchWhoseEndCannotBeWrittenLeavesNoJournal(t *testing.T) {
	t.Parallel()
	refuse := func(e *env) {
		e.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeSwitch: {Error: "no", Code: switchlog.CodeFileRefused}}
		path := e.Layout.SwitchJournal()
		e.Keeper.Taken = func() { // from here on it can be read and not written: the name of a file beside it would be too long
			b, err := os.ReadFile(path)
			long := filepath.Join(t.TempDir(), strings.Repeat("j", 250))
			if err == nil {
				err = os.WriteFile(long, b, 0o600)
			}
			if err == nil {
				err = os.Remove(path)
			}
			if err == nil {
				err = os.Symlink(long, path)
			}
			if err != nil {
				t.Error(err)
			}
		}
	}
	gone := func(what string, e *env) {
		t.Helper()
		if j := e.journal(); j != nil || len(e.EventsOf("nestbox_rolled_back")) != 1 {
			t.Errorf("%s: the journal %+v, %+v", what, j, e.EventsOf("nestbox_rolled_back"))
		}
		sent := len(e.upgrades(ipc.TypeSwitch))
		e.Keeper.Refusals, e.Keeper.Taken = nil, nil
		e.Restart()
		if n := len(e.upgrades(ipc.TypeSwitch)); n != sent {
			t.Errorf("%s: sent again by the next warden", what)
		}
	}
	e := convertEnv(t, setup{}, toOne())
	refuse(e)
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); p.Outcome != outcomeFailed || p.Code != switchlog.CodeFileRefused {
		t.Errorf("%+v", p)
	}
	gone("asked for now", e)

	unsent := newEnv(t, setup{})
	j := journalAt(switchlog.KindConversion, switchlog.CallerUpdate, switchlog.StageBackup)
	j.Driver = nil
	coretest.PlantJournal(t, unsent.Layout, j)
	refuse(unsent)
	unsent.Restart()
	gone("sent by the next warden", unsent)
}

// The keeper has the switch and has not answered yet: nothing else goes to it.
func TestNoOtherUpdateOfTheKeeperIsAskedForOnceTheSwitchIsSent(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", update: "nestbox = \"off\"\n"})
	e.binAt("1.0.0")
	publish(e.site, info("1.2.0", "1.2.0", "1.0.0"))
	e.busy(true, "a")
	e.health("1.0.0", "1.1.0", nil)
	e.m.st.Forced = "1.1.0" // asked for before
	e.Keeper.Silent = true
	e.updateRun(coredecl.UpdateArgs{})
	e.busy(false, "a")
	if s, k := len(e.upgrades(ipc.TypeSwitch)), len(e.upgrades(ipc.TypeUpgradeKeeper)); s != 1 || k != 0 {
		t.Errorf("%d switches and %d new keepers asked for", s, k)
	}
}

// The state is told from the first moment, before the keeper's hello.
func TestAnUpdateThatGoesOnIsKnownBeforeTheKeepersHello(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{silent: true})
	e.m.stand("1.1.0", switchlog.Asker{Type: switchlog.AskedByTerminal}, true)
	if p := e.progress(); p.State != runChecking || !p.Begun || p.To != "1.1.0" || e.cancel() {
		t.Errorf("%+v", p)
	}
}

// The keeper of this version waits for idle folders: update run hurries it, but
// not before the check has said that no conversion takes its place.
func TestNothingThatStopsServicesGoesOutWhileTheCheckRuns(t *testing.T) {
	t.Parallel()
	waiting := func(infos ...releases.Info) *env {
		e := newEnv(t, setup{version: "1.1.0", update: "nestbox = \"off\"\n"})
		e.binAt("1.0.0")
		publish(e.site, infos...)
		e.busy(true, "a")
		e.health("1.0.0", "1.1.0", nil)
		return e
	}
	e := waiting()
	e.site.Publish("1.1.0", script("1.1.0"))
	e.post(coredecl.OpUpdateNw, coredecl.UpdateArgs{Now: true, NoTrial: true})
	e.post(OpUpdateCancel, struct{}{})
	e.Settle()
	if p := e.progress(); p.Outcome != outcomeCancelled || len(e.upgrades(ipc.TypeUpgradeKeeper)) != 0 {
		t.Fatalf("%+v, %d upgrades", p, len(e.upgrades(ipc.TypeUpgradeKeeper)))
	}
	e.updateRun(coredecl.UpdateArgs{Now: true, NoTrial: true})
	if p := e.progress(); p.State != runNone || len(e.upgrades(ipc.TypeUpgradeKeeper)) != 1 {
		t.Errorf("%+v, %d upgrades", p, len(e.upgrades(ipc.TypeUpgradeKeeper)))
	}

	// A conversion replaces that keeper too, so it is not brought up first.
	e = waiting(info("1.2.0", "1.2.0", "1.0.0"))
	e.updateRun(coredecl.UpdateArgs{Now: true})
	if p := e.progress(); p.Outcome != outcomeStarted || p.To != "1.2.0" || len(e.upgrades(ipc.TypeUpgradeKeeper)) != 0 {
		t.Errorf("%+v, %d upgrades", p, len(e.upgrades(ipc.TypeUpgradeKeeper)))
	}
}

func TestTheClaudeCodeToBeFetchedIsCountedToo(t *testing.T) {
	t.Parallel()
	i := needsClaude("1.1.0")
	e := convertEnv(t, setup{}, i)
	exe := e.Layout.ClaudeExe("2.1.300")
	if err := os.MkdirAll(strings.TrimSuffix(exe, "/claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, make([]byte, 30<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	e.disk.SetDisk(sysinfo.Disk{Total: 1 << 40, Free: 45 << 20}) // enough for one of them
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); p.Code != switchlog.CodeNoSpace || e.w.wanted != nil {
		t.Errorf("%+v", p)
	}
}

func TestAnotherSwitchIsSeenBeforeAnythingStops(t *testing.T) {
	t.Parallel()
	other := &switchlog.Journal{ID: "sw-other", Caller: switchlog.CallerInstall, Kind: switchlog.KindConversion, From: "1.0.0", To: "1.0.5", Stage: switchlog.StageConvert}
	i := needsClaude("1.1.0")
	for name, e := range map[string]*env{"nothing else to do": convertEnv(t, setup{}, toOne()), "an old Claude Code": convertEnv(t, setup{}, i)} {
		// It begins while the update waits.
		e.w.c.Publish(facts.SetRestartBlock("backup", true))
		e.updateRun(coredecl.UpdateArgs{})
		coretest.PlantJournal(t, e.Layout, other)
		e.w.c.Publish(facts.SetRestartBlock("backup", false))
		e.Settle()
		if p := e.progress(); p.Code != switchlog.CodeRunning || p.Begun || len(e.upgrades(ipc.TypeUpgradeKeeper)) != 0 || e.w.wanted != nil {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

func TestAConversionThatEndsLeavesThisVersionsOwnUpdateAsItWas(t *testing.T) {
	t.Parallel()
	begin := func() *env {
		e := convertEnv(t, setup{}, toOne())
		e.m.st.Forced, e.m.st.Opts = "1.0.0", coredecl.UpdateArgs{NoTrial: true}
		e.w.c.Publish(facts.SetRestartBlock("backup", true))
		e.updateRun(coredecl.UpdateArgs{})
		if e.m.st.Forced != "1.1.0" {
			t.Fatalf("standing %q", e.standing())
		}
		return e
	}
	left := func(name string, e *env) {
		t.Helper()
		if s := e.m.st; s.Forced != "1.0.0" || s.Opts != (coredecl.UpdateArgs{NoTrial: true}) || s.ForcedBy != "" {
			t.Errorf("%s: %q with %+v, by %q", name, s.Forced, s.Opts, s.ForcedBy)
		}
	}
	e := begin()
	e.cancel()
	left("cancelled", e)

	e = begin()
	e.disk.SetDisk(sysinfo.Disk{Total: 1 << 40, Free: 1})
	e.w.c.Publish(facts.SetRestartBlock("backup", false))
	e.Settle()
	left("failed", e)

	e = begin()
	e.Restart()
	left("dropped at a restart", e)
}

// A warden that ended between writing the journal and sending it left a
// switch that nobody drives.
func TestASwitchThatWasNeverSentIsSentByTheNextWarden(t *testing.T) {
	t.Parallel()
	write := func(e *env, change func(*switchlog.Journal)) {
		j := &switchlog.Journal{ID: "sw-9", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "1.0.0", To: "1.1.0"}
		j.Begin(switchlog.StageBackup, e.Clock.Now())
		if change != nil {
			change(j)
		}
		coretest.PlantJournal(t, e.Layout, j)
		e.Restart()
		e.Advance(time.Minute)
	}
	e := newEnv(t, setup{})
	write(e, nil)
	if sent := e.upgrades(ipc.TypeSwitch); len(sent) != 1 || sent[0].Journal != e.Layout.SwitchJournal() {
		t.Errorf("sent %+v", sent)
	}
	refused := newEnv(t, setup{})
	refused.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeSwitch: {Error: "no", Code: switchlog.CodeFileRefused}}
	write(refused, nil)
	if j := refused.journal(); j.Result == nil || j.Result.Code != switchlog.CodeFileRefused || len(refused.EventsOf("nestbox_rolled_back")) != 1 {
		t.Errorf("refused: %+v, %+v", j.Result, refused.EventsOf("nestbox_rolled_back"))
	}
	other := newEnv(t, setup{})
	for name, change := range map[string]func(*switchlog.Journal){
		"an install's":      func(j *switchlog.Journal) { j.Caller = switchlog.CallerInstall },
		"one with a driver": func(j *switchlog.Journal) { j.Driver = &switchlog.Driver{PID: 1} },
		"a later stage":     func(j *switchlog.Journal) { j.Stage = switchlog.StageConvert },
		"one that ended":    func(j *switchlog.Journal) { j.End(switchlog.OutcomeFailed, "", "", time.Unix(0, 0)) },
	} {
		write(other, change)
		if n := len(other.upgrades(ipc.TypeSwitch)); n != 0 {
			t.Errorf("%s: sent %d times", name, n)
		}
	}
}

// While this warden has yet to send a switch that an earlier one left, an update
// run is refused by it without the word that nothing drives it.
func TestASwitchThatIsYetToBeSentIsNotSaidToBeUndriven(t *testing.T) {
	t.Parallel()
	const refusal = "Another switch, to nestbox 1.5.0, is under way (backup)"
	for name, c := range map[string]struct {
		caller string
		before func(*env) // the start of this warden
		sent   int
		want   string
	}{
		"it waits for the end of a trial": {switchlog.CallerUpdate, func(e *env) { e.Keeper.Trial = &ipc.KeeperTrial{Version: "1.0.0", Attempts: 1} }, 0, refusal + "."},
		"the keeper has not answered yet": {switchlog.CallerUpdate, func(e *env) { e.Keeper.Silent = true }, 1, refusal + "."},
		"an install's, which no warden sends": {switchlog.CallerInstall, func(*env) {}, 0,
			refusal + ", and nothing drives it: run 'nestbox install' to settle it."},
	} {
		e := convertEnv(t, setup{}, toOne())
		j := &switchlog.Journal{ID: "sw-9", Caller: c.caller, Kind: switchlog.KindConversion, From: "1.0.0", To: "1.5.0"}
		j.Begin(switchlog.StageBackup, e.Clock.Now())
		coretest.PlantJournal(t, e.Layout, j)
		c.before(e)
		e.Restart()
		e.updateRun(coredecl.UpdateArgs{})
		if p := e.progress(); p.Code != switchlog.CodeRunning || p.Error != c.want {
			t.Errorf("%s: %+v", name, p)
		}
		if n := len(e.upgrades(ipc.TypeSwitch)); n != c.sent {
			t.Errorf("%s: sent %d times", name, n)
		}
	}
}
