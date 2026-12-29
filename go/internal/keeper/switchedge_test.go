package keeper

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"

	"nestbox/internal/clocktest"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
	"nestbox/internal/switchlog"
)

// driving is a keeper that a test calls itself, in the middle of j, which lies
// on the disk too; its execs are noted.
func driving(t *testing.T, l layout.Layout, version string, j *switchlog.Journal) (k *keeper, clk *clocktest.Fake, execs *[]string) {
	t.Helper()
	writeJournal(t, l, j)
	k, clk = quietKeeper(l)
	execs = &[]string{}
	k.cfg.Version = version
	k.cfg.Exec = func(_ string, argv, _ []string) error { *execs = append(*execs, argv[0]); return nil }
	k.sw.now = k.newSwitching(j)
	t.Cleanup(k.stopTrialWatchdog)
	return k, clk, execs
}

// blockJournal makes the journal one that cannot be written, whoever runs the
// tests, and returns what ends that.
func blockJournal(t *testing.T, l layout.Layout) (free func()) {
	t.Helper()
	if err := errors.Join(os.RemoveAll(l.SwitchJournal()), putFile(filepath.Join(l.SwitchJournal(), "in the way"), "")); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.RemoveAll(l.SwitchJournal()); err != nil {
			t.Fatal(err)
		}
	}
}

// A stop asked for while the process is about to become another program wins:
// nothing is started, and the journal says no more than what has happened.
func TestAStopAskedForWinsOverAHandOver(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, tc := range map[string]struct {
		leave    func(*keeper) error
		attempts int
	}{
		"handing on":         {func(k *keeper) error { return k.handOn(ctx) }, 1},
		"going back":         {func(k *keeper) error { return k.goBack(ctx, switchlog.CodeStartFailed, "x") }, 1},
		"to bin/nestbox":     {func(k *keeper) error { return k.backToBin(ctx, k.log) }, 1},
		"starting once more": {func(k *keeper) error { return k.startAgain(ctx) }, 1},
	} {
		l := switchHost(t)
		k, _, execs := driving(t, l, switchTo, aSwitch(func(j *switchlog.Journal) {
			j.Stage, j.Driver, j.Trial = switchlog.StageStart, ownDriver(), &switchlog.Trial{Attempts: 1}
		}))
		if err := tc.leave(k); err != nil || len(*execs) != 0 {
			t.Errorf("%s: %v, started %q", name, err, *execs)
		}
		if j := readJournal(t, l); j.Result != nil || j.Trial.Attempts != tc.attempts || j.Driver == nil {
			t.Errorf("%s: the journal is %+v, %+v", name, j, j.Trial)
		}
	}
}

// Once a set is back in its place there is no way but on: a hand-over that
// cannot be written down is tried again, before a start and after one.
func TestAfterASetIsBackThereIsNoWayButOn(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		stage   string
		on      func(*keeper)
		atStart bool
	}{
		"in a keeper that runs":                 {switchlog.StageConvert, func(k *keeper) { k.goTo(switchlog.StageKeeper) }, false},
		"at a keeper's start":                   {switchlog.StageConvert, func(k *keeper) { k.goOn(switchlog.Gone) }, true},
		"at a keeper's start, at the hand-over": {switchlog.StageKeeper, func(k *keeper) { k.goOn(switchlog.Gone) }, true},
	} {
		l := switchHost(t)
		k, clk, _ := driving(t, l, harnessVersion, aSwitch(func(j *switchlog.Journal) {
			byInstall(j)
			j.Kind, j.Stage, j.Driver = switchlog.KindRestore, tc.stage, ownDriver()
		}))
		free := blockJournal(t, l)
		tc.on(k)
		if k.leave != nil || k.sw.now == nil || k.sw.wait.timer == nil || k.wardenExit != nil || k.wardenTimer != nil {
			t.Fatalf("%s: it did not wait for another try", name)
		}
		if (k.wardenWait != nil) != tc.atStart {
			t.Errorf("%s: the services' wait: %v", name, k.wardenWait != nil)
		}
		free()
		clk.Advance(0)
		k.sw.wait.fire()
		for k.leave == nil && k.sw.now != nil && k.sw.now.stop != nil {
			clocktest.Receive(t, "the end of the job", k.sw.jobs)()
		}
		if k.leave == nil || readJournal(t, l).Stage != switchlog.StageKeeper {
			t.Errorf("%s: it did not go on", name)
		}
	}
}

// The end of a start check that passed cannot be written down: an update goes
// back, since that stage has not begun; an install has nothing to go back to and
// tries again.
func TestAnEndThatCannotBeWrittenDown(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*switchlog.Journal){"an update": func(*switchlog.Journal) {}, "an install": byInstall} {
		l := switchHost(t)
		k, _, execs := driving(t, l, switchTo, aSwitch(func(j *switchlog.Journal) {
			change(j)
			j.Kind, j.Stage, j.Driver, j.Trial = switchlog.KindRolling, switchlog.StageStart, ownDriver(), &switchlog.Trial{Attempts: 1}
		}))
		free := blockJournal(t, l)
		k.finishSwitch()
		if name == "an update" {
			if k.leave == nil {
				t.Fatal("the update did not go back")
			}
			free()
			if err := k.leave(context.Background()); err != nil || !slices.Equal(*execs, []string{ownExe(t)}) {
				t.Errorf("the way back: %v, %q", err, *execs)
			}
			if r := readJournal(t, l).Result; r == nil || r.Code != switchlog.CodeNotRecorded {
				t.Errorf("the result: %+v", r)
			}
			continue
		}
		if k.leave != nil || k.sw.wait.timer == nil {
			t.Fatal("the install did not try again")
		}
		free()
		k.sw.wait.fire()
		if r := readJournal(t, l).Result; r == nil || r.Outcome != switchlog.OutcomeDone {
			t.Errorf("the result: %+v", r)
		}
	}
}

// A result written late does not go over the journal of a switch begun since.
func TestALateResultLeavesAnotherSwitchAlone(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	k, _, _ := driving(t, l, harnessVersion, aSwitch(nil))
	free := blockJournal(t, l)
	k.endSwitch(switchlog.OutcomeReturned, switchlog.CodeCutOff, "x")
	free()
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { j.ID = "another" }))
	k.sw.save.fire()
	if j := readJournal(t, l); j.ID != "another" || j.Result != nil || k.sw.save.timer != nil {
		t.Errorf("the journal is %+v", j)
	}

	// One of a later form is that of a later version's switch: it is left as it
	// is, and looked at again.
	k, _, _ = driving(t, l, harnessVersion, aSwitch(nil))
	const later = `{"schema": 2, "id": "another"}`
	if err := putFile(l.SwitchJournal(), later); err != nil {
		t.Fatal(err)
	}
	k.endSwitch(switchlog.OutcomeReturned, switchlog.CodeCutOff, "x")
	if b, _ := os.ReadFile(l.SwitchJournal()); string(b) != later || k.sw.kept == nil || k.sw.save.timer == nil {
		t.Errorf("a journal of a later form: %s, still to be written: %v", b, k.sw.kept != nil)
	}
	writeJournal(t, l, aSwitch(nil))
	k.sw.save.fire()
	if j := readJournal(t, l); j.Result == nil || k.sw.kept != nil || k.sw.save.timer != nil {
		t.Errorf("its own journal is %+v", j)
	}
}

// A version that failed before is no longer listed bad once the user asks for
// it again, nor once it works, whoever asked.
func TestAVersionAskedForAgainIsNotBad(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		caller string
		do     func(t *testing.T, k *keeper) error
		bad    bool
	}{
		"asked for":           {switchlog.CallerUpdate, take, false},
		"taken by an install": {switchlog.CallerInstall, take, false},
		"taken by itself":     {switchlog.CallerAutomatic, take, true},
		"that works": {switchlog.CallerAutomatic, func(t *testing.T, k *keeper) error {
			k.sw.now = k.newSwitching(aSwitch(func(j *switchlog.Journal) { j.Stage = switchlog.StageStart }))
			k.finishSwitch()
			return nil
		}, false},
	} {
		l := switchHost(t)
		k, _, _ := driving(t, l, harnessVersion, aSwitch(func(j *switchlog.Journal) { j.Caller = tc.caller }))
		k.sw.now = nil
		k.versions().Bad = []string{"0.0.1", switchTo}
		if err := tc.do(t, k); err != nil {
			t.Fatal(name, err)
		}
		if got := slices.Contains(k.bad(), switchTo); got != tc.bad || !slices.Contains(k.bad(), "0.0.1") {
			t.Errorf("%s: listed bad %v", name, k.bad())
		}
	}
}

func take(_ *testing.T, k *keeper) error { return k.takeSwitch(k.cfg.Layout.SwitchJournal()) }

// Trials of the kind that a switch replaces: beside one that is under way a
// switch is refused; the new version's start ends what is left of older ones;
// and a keeper on trial stays where it is when a journal cannot be read.
func TestASwitchBesideTrials(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	k, _, _ := driving(t, l, "0.5.5", aSwitch(nil))
	k.sw.now, k.cfg.WardenExe = nil, ownExe(t)
	repoint(t, l.Bin(), l.NestboxExe(switchTo)) // of another keeper than this one
	k.st.KeeperTrial = &statefile.KeeperTrial{Version: "0.5.5", Attempts: 1}
	if err := take(t, k); err == nil || logx.CodeOf(err) != switchlog.CodeRunning {
		t.Errorf("beside this keeper's own trial: %v", err)
	}
	// The warden moves bin/nestbox to a keeper that was healthy and may ask at
	// once: its trial is over then.
	repoint(t, l.Bin(), ownExe(t))
	if err := take(t, k); err != nil || k.st.KeeperTrial != nil || readState(t, l).KeeperTrial != nil {
		t.Errorf("once bin/nestbox names this keeper: %v, the trial %+v", err, k.st.KeeperTrial)
	}
	k.sw.now = nil
	writeJournal(t, l, aSwitch(nil))
	k.st.KeeperTrial = &statefile.KeeperTrial{Version: "0.5.6", From: "0.5.5", Attempts: 1, Failures: []string{"x"}} // failed, and over
	if err := take(t, k); err != nil {
		t.Errorf("beside another keeper's trial that is over: %v", err)
	}

	writeState(t, l, statefile.State{KeeperTrial: &statefile.KeeperTrial{Version: switchTo, From: "0.5.8", Attempts: 1}, WardenVersions: &statefile.WardenVersions{
		KnownGood: &statefile.KnownGoodWarden{Exe: ownExe(t), Version: "0.5.8", Keeper: "0.5.8"}, Trial: &statefile.WardenTrial{Exe: ownExe(t), Version: "0.5.7", Attempts: 1}}})
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { j.From = "0.5.8"; handedOver(j) }))
	found := findSwitch(t, l, switchTo)
	if st := readState(t, l); st.KeeperTrial != nil || trialOf(st) != nil || knownGood(st).Exe != found.own {
		t.Errorf("trials left: %+v, %+v", st.KeeperTrial, st.WardenVersions)
	}

	writeState(t, l, statefile.State{KeeperTrial: &statefile.KeeperTrial{Version: switchTo, From: "0.5.8", Attempts: 1}})
	if err := putFile(l.SwitchJournal(), "{"); err != nil {
		t.Fatal(err)
	}
	if found := findSwitch(t, l, switchTo); !found.usual || found.exec != nil {
		t.Errorf("a keeper on trial that finds a damaged journal: %+v", found)
	}
}

// The state is read again once the driver that was waited for has handed the
// switch on: which file holds it depends on the stage.
func TestTheStateIsReadAgainAfterAnotherDriver(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	writeState(t, l, statefile.State{Desired: statefile.Desired{Disabled: []ipc.Service{ipc.Folder("stale")}}})
	if err := putFile(l.KeeperState(), olderState); err != nil {
		t.Fatal(err)
	}
	driver := exec.Command("/bin/sleep", "30")
	if err := driver.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = driver.Process.Kill(); _ = driver.Wait() }()
	info, err := sysProcs.Get(driver.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	k, _, _ := driving(t, l, switchTo, aSwitch(func(j *switchlog.Journal) {
		byInstall(j)
		j.Stage, j.Driver = switchlog.StageConvert, &switchlog.Driver{PID: info.PID, Run: info.Run}
	}))
	k.sw.now = nil
	k.open(readJournal(t, l))
	k.settleSwitch()
	if !slices.Equal(k.st.Desired.Disabled, []ipc.Service{ipc.Folder("stale")}) || k.sw.now != nil {
		t.Fatalf("while another process drives: %+v", k.st.Desired)
	}
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { byInstall(j); j.Stage = switchlog.StageKeeper }))
	k.sw.wait.fire()
	if !slices.Equal(k.st.Desired.Disabled, []ipc.Service{ipc.Folder("api")}) {
		t.Errorf("after it: %+v", k.st.Desired)
	}
}

// How another version's command ended, in the words of the journal and the log.
// The shell stands for that version: it reads the file `switch` in its working
// folder.
func TestWhatTheKeeperSaysOfACommand(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ script, says, code, exit string }{
		"done":          {"echo a line", "", "", "exit status 0"},
		"failed":        {"echo a line; echo row 7 >&2; exit 3", "row 7", switchlog.CodeConvertFailed, "exit status 3"},
		"a full disk":   {"echo x: no space left on device >&2; exit 1", "x: no space left on device", switchlog.CodeNoSpace, "exit status 1"},
		"no reason":     {"echo a line; exit 3", "nestbox switch convert ended with exit status 3", switchlog.CodeConvertFailed, "exit status 3"},
		"a signal":      {"echo row 7 >&2; kill -TERM $$", "nestbox switch convert was ended by a signal: signal: terminated", switchlog.CodeCutOff, "signal: terminated"},
		"at the limit":  {"echo limit; echo row 7 >&2; exec sleep 300", "nestbox switch convert had not ended after 15m0s", switchlog.CodeConvertFailed, "signal: killed"},
		"asked to stop": {"echo stop; echo row 7 >&2; exec sleep 300", "context canceled", switchlog.CodeConvertFailed, "signal: killed"},
	} {
		l := newLayout(t)
		if err := putFile(filepath.Join(l.Data, "switch"), tc.script); err != nil {
			t.Fatal(err)
		}
		k, clk := quietKeeper(l)
		ctx, cancel := context.WithCancel(context.Background())
		log := &logtest.Sink{}
		k.log = logx.New(sinkFunc(func(r logx.Record) {
			log.Write(r)
			switch r.Attr("line") {
			case "limit":
				clk.Advance(switchlog.ConvertLimit)
			case "stop":
				cancel()
			}
		}), clk, nil, "keeper")
		err := k.runTarget(ctx, "/bin/sh", "convert")
		cancel()
		says := ""
		if err != nil {
			says = err.Error()
		}
		if says != tc.says || logx.CodeOf(err) != tc.code {
			t.Errorf("%s: %q with the code %q, want %q with %q", name, says, logx.CodeOf(err), tc.says, tc.code)
		}
		got := log.Records()
		if len(got) < 3 || got[0].Op != "switch.run" || got[len(got)-1].Op != "switch.ran" || got[len(got)-1].Attr("exit") != tc.exit {
			t.Errorf("%s: the log has %+v", name, got)
		}
		for _, r := range got {
			if r.PID == 0 || r.Attr("verb") != "convert" || r.Attr("exe") != "/bin/sh" {
				t.Errorf("%s: a record without the command's marks: %+v", name, r)
			}
		}
	}
}

type sinkFunc func(logx.Record)

func (f sinkFunc) Write(r logx.Record) { f(r) }

// A process that a command left outside its group, with its output open, does
// not hold the switch up, and runs on.
//
//gate:slow the wait for the output of a command that has ended is real time
func TestTheOutputOfAnEndedCommandIsNotWaitedForWithoutEnd(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	tellStandIn(t, l, switchTo, "backup open")
	k, _, _ := driving(t, l, harnessVersion, aSwitch(func(j *switchlog.Journal) { j.Driver = ownDriver() }))
	if err := k.runTarget(context.Background(), l.NestboxExe(switchTo), "backup"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(l.Home, "left"))
	pid, err := strconv.Atoi(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if i, err := sysProcs.Get(pid); err != nil || i.Ended {
		t.Errorf("the process left behind: %+v, %v", i, err)
	}
	_ = sysProcs.Signal(pid, syscall.SIGKILL)
}

// What a command of the other version leaves in its group goes with it.
func TestNothingOfACommandStaysBehind(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	tellStandIn(t, l, switchTo, "backup leave")
	k, _, _ := driving(t, l, harnessVersion, aSwitch(func(j *switchlog.Journal) { j.Driver = ownDriver() }))
	if err := k.runTarget(context.Background(), l.NestboxExe(switchTo), "backup"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(l.Home, "left"))
	pid, err := strconv.Atoi(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if i, err := sysProcs.Get(pid); err == nil && !i.Ended {
		t.Error("a process of the command's group still runs")
	}
}
