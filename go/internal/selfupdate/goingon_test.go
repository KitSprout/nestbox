package selfupdate

import (
	"context"
	"os"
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
	"nestbox/internal/switching"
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

// newKeeper has the keeper replaced by this version's, whose trial is stable.
func (e *env) newKeeper() {
	v := e.m.c.Version()
	e.Keeper.Version, e.Keeper.KnownGood = v, v
	e.Keeper.Trial = &ipc.KeeperTrial{Version: v, Attempts: 1, Stable: true}
	e.Restart()
}

// The new keeper counts itself on trial until a health request after
// bin/nestbox has moved, and takes no switch until then.
func TestTheSwitchWaitsUntilTheNewKeeperIsNoLongerOnTrial(t *testing.T) {
	t.Parallel()
	e := oldKeeperEnv(t)
	e.updateRun(coredecl.UpdateArgs{})
	// It becomes stable within the life of the warden it started.
	e.Keeper.Version, e.Keeper.KnownGood = "0.4.1", "0.4.1"
	e.Keeper.Trial = &ipc.KeeperTrial{Version: "0.4.1", Attempts: 1}
	e.Restart()
	if p := e.progress(); p.State != runGoing || len(e.upgrades(ipc.TypeSwitch)) != 0 {
		t.Fatalf("on trial: %+v", p)
	}
	e.Keeper.Trial = &ipc.KeeperTrial{Version: "0.4.1", Attempts: 1, Stable: true}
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
	if j := e.journal(); j.Under() {
		t.Errorf("a switch that nobody took is left: %+v", j)
	}
	ends = true
	e.Advance(time.Minute)
	if p := e.progress(); p.Outcome != outcomeStarted || !e.journal().Under() {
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
	i := toOne()
	i.ClaudeMinimum = "2.1.400"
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
	e := convertEnv(t, setup{}, toOne())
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
	e := oldKeeperEnv(t)
	e.updateRun(coredecl.UpdateArgs{})
	e.site.PublishInfo(info("0.6.0", "0.6.0", "0.4.1"), target("0.6.0"))
	e.newKeeper()
	if j := e.journal(); j == nil || j.To != "0.5.0" {
		t.Errorf("journal %+v, %+v", j, e.progress())
	}

	gone := oldKeeperEnv(t)
	gone.updateRun(coredecl.UpdateArgs{})
	gone.site.Withdraw("0.5.0")
	gone.site.PublishInfo(info("0.6.0", "0.6.0", "0.4.1"), target("0.6.0"))
	gone.newKeeper()
	if p := gone.progress(); gone.journal() != nil || p.Outcome != outcomeFailed || p.Code != "no_such_version" ||
		p.Error != "nestbox 0.5.0 is no longer published." || gone.standing() != nothingStands {
		t.Errorf("%+v, standing %q", p, gone.standing())
	}
}

func TestAnUpdateTakenUpAgainTriesTheSiteAFewTimes(t *testing.T) {
	t.Parallel()
	for name, back := range map[string]bool{"the network comes back": true, "it does not": false} {
		e := oldKeeperEnv(t)
		e.updateRun(coredecl.UpdateArgs{})
		src := e.m.src
		e.m.site.APIBase, e.m.site.DownloadBase = "http://127.0.0.1:1", "http://127.0.0.1:1"
		e.newKeeper()
		if p := e.progress(); p.State != runChecking || !p.Begun || p.To != "0.5.0" {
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

// The state is told from the first moment, before the keeper's hello.
func TestAnUpdateThatGoesOnIsKnownBeforeTheKeepersHello(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{silent: true})
	e.m.stand("1.1.0", switching.AskedBy{Type: switching.AskedTerminal}, true)
	if p := e.progress(); p.State != runChecking || !p.Begun || p.To != "1.1.0" || e.cancel() {
		t.Errorf("%+v", p)
	}
}

func TestNothingThatStopsServicesGoesOutWhileTheCheckRuns(t *testing.T) {
	t.Parallel()
	e := oldKeeperEnv(t)
	e.busy("a", true)
	e.post(coredecl.OpUpdateNw, coredecl.UpdateArgs{Now: true, NoTrial: true})
	e.post(OpUpdateCancel, struct{}{})
	e.Settle()
	if p := e.progress(); p.Outcome != outcomeCancelled || len(e.upgrades(ipc.TypeUpgradeKeeper)) != 0 {
		t.Fatalf("%+v, %d upgrades", p, len(e.upgrades(ipc.TypeUpgradeKeeper)))
	}
	e.updateRun(coredecl.UpdateArgs{Now: true, NoTrial: true})
	if p := e.progress(); !p.Begun || p.To != "0.5.0" || e.standing() == nothingStands || len(e.upgrades(ipc.TypeUpgradeKeeper)) != 1 {
		t.Errorf("%+v, standing %q", p, e.standing())
	}
}

func TestTheClaudeCodeToBeFetchedIsCountedToo(t *testing.T) {
	t.Parallel()
	i := toOne()
	i.ClaudeMinimum = "2.1.400"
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
	if p := e.progress(); p.Code != switching.CodeNoSpace || e.w.wanted != nil {
		t.Errorf("%+v", p)
	}
}

func TestAnotherSwitchIsSeenBeforeAnythingStops(t *testing.T) {
	t.Parallel()
	other := &switching.Journal{ID: "sw-other", Caller: switching.CallerInstall, Kind: switching.KindConversion, From: "0.4.1", To: "0.5.5", Stage: switching.StageConvert}
	old := oldKeeperEnv(t)
	i := toOne()
	i.ClaudeMinimum = "2.1.400"
	for name, e := range map[string]*env{"an old keeper": old, "an old Claude Code": convertEnv(t, setup{}, i)} {
		// It begins while the update waits.
		e.w.c.Publish(facts.SetRestartBlock("backup", true))
		e.updateRun(coredecl.UpdateArgs{})
		if err := switching.Write(e.Layout.SwitchJournal(), other); err != nil {
			t.Fatal(err)
		}
		e.w.c.Publish(facts.SetRestartBlock("backup", false))
		e.Settle()
		if p := e.progress(); p.Code != switching.CodeSwitchRunning || p.Begun || len(e.upgrades(ipc.TypeUpgradeKeeper)) != 0 || e.w.wanted != nil {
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
	write := func(e *env, change func(*switching.Journal)) {
		j := &switching.Journal{ID: "sw-9", Caller: switching.CallerUpdate, Kind: switching.KindConversion, From: "1.0.0", To: "1.1.0"}
		j.Begin(switching.StageBackup, e.Clock.Now())
		if change != nil {
			change(j)
		}
		if err := switching.Write(e.Layout.SwitchJournal(), j); err != nil {
			t.Fatal(err)
		}
		e.Restart()
		e.Advance(time.Minute)
	}
	e := newEnv(t, setup{})
	write(e, nil)
	if sent := e.upgrades(ipc.TypeSwitch); len(sent) != 1 || sent[0].Journal != e.Layout.SwitchJournal() {
		t.Errorf("sent %+v", sent)
	}
	refused := newEnv(t, setup{})
	refused.Keeper.Refuse, refused.Keeper.RefuseCode = "no", switching.CodeFileRefused
	write(refused, nil)
	if j := refused.journal(); j.Result == nil || j.Result.Code != switching.CodeFileRefused || len(refused.EventsOf("nestbox_rolled_back")) != 1 {
		t.Errorf("refused: %+v, %+v", j.Result, refused.EventsOf("nestbox_rolled_back"))
	}
	other := newEnv(t, setup{})
	for name, change := range map[string]func(*switching.Journal){
		"an install's":      func(j *switching.Journal) { j.Caller = switching.CallerInstall },
		"one with a driver": func(j *switching.Journal) { j.Driver = &switching.Driver{PID: 1} },
		"a later stage":     func(j *switching.Journal) { j.Stage = switching.StageConvert },
		"one that ended":    func(j *switching.Journal) { j.End(switching.OutcomeFailed, "", "", time.Unix(0, 0)) },
	} {
		write(other, change)
		if n := len(other.upgrades(ipc.TypeSwitch)); n != 0 {
			t.Errorf("%s: sent %d times", name, n)
		}
	}
}

// A keeper of an earlier version that knows the switch needs no update of its
// own first.
func TestAKeeperThatKnowsTheSwitchIsNotBroughtUpFirst(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{version: "0.4.2"}, info("0.5.0", "0.5.0", "0.4.1"))
	e.busy("a", true)
	e.health("0.4.1", "0.4.2", nil)
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); p.Outcome != outcomeStarted || len(e.upgrades(ipc.TypeUpgradeKeeper)) != 0 || slices.ContainsFunc(p.Lines, func(l string) bool { return strings.HasPrefix(l, "Bringing") }) {
		t.Errorf("%+v", p)
	}
}
