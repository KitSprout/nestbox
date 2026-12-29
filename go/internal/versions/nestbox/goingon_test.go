package nestbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/placing"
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

func TestACommandThatJoinsACheckIsNeverLeftWaiting(t *testing.T) {
	t.Parallel()
	auto := func(before func(*fakerelease.NestboxSite)) *env {
		return newEnv(t, setup{update: hourly, before: before})
	}
	// Each joins while the release found is being fetched.
	for name, c := range map[string]struct {
		exe  func(*env) (placing.Says, error)
		more func(*fakerelease.NestboxSite)
	}{
		"it is placed":        {func(*env) (placing.Says, error) { return placing.Says{Version: "1.0.1"}, nil }, nil},
		"it cannot be placed": {func(*env) (placing.Says, error) { return placing.Says{}, os.ErrPermission }, nil},
		"it is refused":       {func(*env) (placing.Says, error) { return placing.Says{Version: "9.9.9"}, nil }, nil},
	} {
		e := auto(nil)
		publish(e.site, info("1.0.1", "1.0.0", "1.0.0"))
		joined := false
		e.m.readExe = func(context.Context, clock.Clock, string) (placing.Says, error) {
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
	e.m.readExe = func(ctx context.Context, clk clock.Clock, exe string) (placing.Says, error) {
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
	if p := e.progress(); p.Outcome != outcomeStarted || e.m.vers["1.1.0"] == nil {
		t.Errorf("%+v", p)
	}
}

func TestAnUpdateCanBeCancelledWhileItsClaudeCodeIsFetched(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, needsClaude("1.1.0"))
	e.w.fetching = true
	e.updateRun(coredecl.UpdateArgs{})
	if !e.cancel() || e.w.coming() {
		t.Fatalf("%+v", e.progress())
	}
	e.claudeIs("2.1.401", "") // too late: nothing of it counts any more
	if p := e.progress(); p.Outcome != outcomeCancelled || e.journal().Begun() {
		t.Errorf("%+v", p)
	}
}

func TestARequestThatOnlyWaitedIsDroppedAtARestartAndTold(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{update: hourly}, toOne())
	e.w.jobs.Set("backup", true)
	e.updateRun(coredecl.UpdateArgs{})
	e.Restart()
	if p := e.progress(); p.State != "" || e.journal() != nil {
		t.Fatalf("%+v", p)
	}
	if s := e.switchText(); s != "1.1.0 needs 'nestbox update run'; the update to 1.1.0 was dropped: nestbox restarted before it began" {
		t.Errorf("shown as %q", s)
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

// The keeper of this version waits for idle folders: update run hurries it, but
// not before the check has said that no conversion takes its place.
func TestNothingThatStopsServicesGoesOutWhileTheCheckRuns(t *testing.T) {
	t.Parallel()
	waiting := func(infos ...releases.Info) *env {
		e := newEnv(t, setup{version: "1.1.0", update: "nestbox = \"off\"\n", journal: atServices()})
		publish(e.site, infos...)
		e.busy(true, "a")
		e.health("1.0.0", "1.0.0")
		return e
	}
	e := waiting()
	e.site.Publish("1.1.0", script("1.1.0"))
	e.post(coredecl.OpUpdateNw, coredecl.UpdateArgs{Now: true, NoTrial: true})
	e.post(OpUpdateCancel, struct{}{})
	e.Settle()
	if p := e.progress(); p.Outcome != outcomeCancelled || len(e.proceeds()) != 0 {
		t.Fatalf("%+v, the keepers were to change %d times", p, len(e.proceeds()))
	}
	e.updateRun(coredecl.UpdateArgs{Now: true, NoTrial: true})
	if p := e.progress(); p.Outcome != outcomeStarted || p.To != "1.1.0" || len(e.proceeds()) != 1 {
		t.Errorf("%+v, the keepers were to change %d times", p, len(e.proceeds()))
	}

	// A conversion replaces that keeper too, so it is not brought up first.
	e = waiting(info("1.2.0", "1.2.0", "1.0.0"))
	e.updateRun(coredecl.UpdateArgs{Now: true})
	if p := e.progress(); p.Outcome != outcomeStarted || p.To != "1.2.0" || len(e.proceeds()) != 0 {
		t.Errorf("%+v, the keepers were to change %d times", p, len(e.proceeds()))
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
	if p := e.progress(); p.Code != switchlog.CodeNoSpace {
		t.Errorf("%+v", p)
	}
}

// On a real host the warden before was another process: its journal is there, and says who asked.
func TestAnUpdateOfAWardenThatIsGoneIsToldAsDropped(t *testing.T) {
	t.Parallel()
	for caller, want := range map[string]string{
		switchlog.CallerUpdate:    "; the update to 1.1.0 was dropped: nestbox restarted before it began",
		switchlog.CallerAutomatic: "",
	} {
		e := convertEnv(t, setup{update: hourly}, toOne())
		j := journalAt(switchlog.KindConversion, caller, switchlog.StageFetch)
		j.Driver = &switchlog.Driver{PID: 1 << 30}
		coretest.PlantJournal(t, e.Layout, j)
		for _, want := range []string{want, ""} { // once
			e.Restart()
			if s := e.switchText(); s != "1.1.0 needs 'nestbox update run'"+want {
				t.Errorf("%s: shown as %q, want %q", caller, s, want)
			}
		}
	}
}

func TestAnotherSwitchIsSeenBeforeAnythingStops(t *testing.T) {
	t.Parallel()
	other := &switchlog.Journal{ID: "sw-other", Caller: switchlog.CallerInstall, Kind: switchlog.KindConversion, From: "1.0.0", To: "1.0.5", Stage: switchlog.StageConvert}
	i := needsClaude("1.1.0")
	for name, e := range map[string]*env{"nothing else to do": convertEnv(t, setup{}, toOne()), "an old Claude Code": convertEnv(t, setup{}, i)} {
		// It begins while the update waits.
		e.w.jobs.Set("backup", true)
		e.updateRun(coredecl.UpdateArgs{})
		coretest.PlantJournal(t, e.Layout, other)
		e.w.jobs.Set("backup", false)
		e.Settle()
		if p := e.progress(); p.Code != switchlog.CodeRunning || p.Begun {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

func TestAConversionThatEndsLeavesThisVersionsOwnUpdateAsItWas(t *testing.T) {
	t.Parallel()
	begin := func() *env {
		e := convertEnv(t, setup{}, toOne())
		e.m.st.Forced, e.m.st.Opts = "1.0.0", coredecl.UpdateArgs{NoTrial: true}
		e.w.jobs.Set("backup", true)
		e.updateRun(coredecl.UpdateArgs{})
		if !e.m.going() {
			t.Fatalf("%+v", e.progress())
		}
		return e
	}
	left := func(name string, e *env) {
		t.Helper()
		if s := e.m.st; s.Forced != "1.0.0" || s.Opts != (coredecl.UpdateArgs{NoTrial: true}) {
			t.Errorf("%s: %q with %+v", name, s.Forced, s.Opts)
		}
	}
	e := begin()
	e.cancel()
	left("cancelled", e)

	e = begin()
	e.disk.SetDisk(sysinfo.Disk{Total: 1 << 40, Free: 1})
	e.w.jobs.Set("backup", false)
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
