package keeper

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/switching"
)

// A stop during a stage ends the command with its group and leaves the
// journal, which the next keeper settles as cut off.
func TestAStopDuringAStageEndsTheCommandAndLeavesTheJournal(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	want := dataNow(t, l)
	tell(t, l, newVersion, "convert", "hang")
	h, _ := switchKeeper(t, l, nil)
	h.hello()
	a := h.startAll("1", shSpec("a", sleepy))[0]
	writeJournal(t, l, switching.StageBackup, nil)
	h.mustSwitch()
	other, _ := strconv.Atoi(waitHeld(t, l, newVersion, "convert"))
	asked := h.clk.Now()
	h.stop()
	if err := h.runReturned(); err != nil {
		t.Errorf("Run at a stop: %v", err)
	}
	if d := h.clk.Now().Sub(asked); d >= switchConvertLimit {
		t.Errorf("the command was ended by its limit (%s), not by the stop", d)
	}
	c := switchCalls(t, l)
	for _, pid := range []int{c[len(c)-1].PID, other} {
		if _, err := sysProcs.Get(pid); err == nil {
			t.Errorf("process %d of the command still runs", pid)
		}
	}
	if j := readJournal(t, l); j.Ended() || j.Stage != switching.StageConvert || alive(a) {
		t.Errorf("after the stop: journal %+v, service a alive: %v", j, alive(a))
	}
	h, _ = switchKeeper(t, l, nil)
	h.hello()
	checkResult(t, l, switching.OutcomeReturned, switching.StageConvert, switching.CodeCutOff, "")
	checkData(t, l, want)
}

// The process cannot be handed on. Converted data stays for the next keeper,
// which puts it back; without a conversion the update ends here, since the
// next keeper would only try the same again.
func TestAHandOverThatFails(t *testing.T) {
	t.Parallel()
	t.Run("conversion", func(t *testing.T) {
		t.Parallel()
		l := switchLayout(t)
		want := dataNow(t, l)
		h, calls := switchKeeper(t, l, errors.New("exec format error"))
		h.hello()
		writeJournal(t, l, switching.StageBackup, nil)
		h.mustSwitch()
		if err := h.runReturned(); err == nil || logx.CodeOf(err) != "keeper_exec_failed" || len(calls) != 1 {
			t.Fatalf("Run: %v, %d execs", err, len(calls))
		}
		if j := readJournal(t, l); j.Ended() || j.Stage != switching.StageKeeper {
			t.Errorf("the journal: %+v", j)
		}
		h.stop()
		h, _ = switchKeeper(t, l, nil)
		h.hello()
		checkResult(t, l, switching.OutcomeReturned, switching.StageKeeper, switching.CodeCutOff, "")
		checkData(t, l, want)
	})
	t.Run("nothing converted", func(t *testing.T) {
		t.Parallel()
		l := switchLayout(t)
		h, _ := switchKeeper(t, l, errors.New("exec format error"))
		h.hello()
		writeJournal(t, l, switching.StageKeeper, func(j *switching.Journal) { j.Kind, j.Set = switching.KindRolling, "" })
		h.mustSwitch()
		if err := h.runReturned(); err == nil {
			t.Error("Run gave no error")
		}
		checkResult(t, l, switching.OutcomeReturned, switching.StageKeeper, switching.CodeStartFailed, "exec format error")
	})
	t.Run("the link does not move", func(t *testing.T) {
		t.Parallel()
		l := switchLayout(t)
		want := dataNow(t, l)
		mustPut(t, filepath.Join(l.Bin()+".new", "in-the-way"), "")
		h, calls := switchKeeper(t, l, nil)
		h.hello()
		writeJournal(t, l, switching.StageBackup, func(j *switching.Journal) { j.Caller = switching.CallerInstall })
		h.mustSwitch()
		if err := h.runReturned(); err == nil || len(calls) != 0 {
			t.Errorf("Run: %v, %d execs", err, len(calls))
		}
		checkResult(t, l, switching.OutcomeReturned, switching.StageKeeper, switching.CodeStartFailed, "bin/nestbox")
		checkData(t, l, want)
	})
}

// startOther starts a process that stands for another driver of a switch. Its
// end reaps it.
func startOther(t *testing.T) (*switching.Driver, func()) {
	t.Helper()
	cmd := exec.Command("/bin/sleep", "600")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	end := func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
	t.Cleanup(end)
	info, err := sysProcs.Get(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	return &switching.Driver{PID: info.PID, Run: info.Run}, end
}

// gone is a driver that no longer runs: a pid that another process has now.
func gone(t *testing.T) *switching.Driver {
	t.Helper()
	d, _ := startOther(t)
	d.Run = "another start of this pid"
	return d
}

// cutAt makes the data what a switch that was cut off at stage leaves.
func cutAt(t *testing.T, l layout.Layout, stage string) {
	t.Helper()
	var list []byte
	if stage != switching.StageBackup {
		list = sampleFile(t, switching.ListName)
	}
	if err := standInBackup(l, list); err != nil {
		t.Fatal(err)
	}
	if list == nil {
		return
	}
	if err := standInConvert(l, newVersion); err != nil {
		t.Fatal(err)
	}
}

// A keeper that finds a journal at its start with nothing in it to do starts
// as usual and leaves it as it is.
func TestAKeeperStartsAsUsualPastASwitchThatNeedsNothing(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	d := gone(t)
	for what, c := range map[string]struct {
		stage string
		edit  func(*switching.Journal)
	}{
		"ended":                    {switching.StageConvert, func(j *switching.Journal) { j.End(switching.OutcomeReturned, "x", "", time.Unix(0, 0)) }},
		"of Claude Code alone":     {"canary", func(j *switching.Journal) { j.Kind = switching.KindClaude }},
		"cut off while it fetched": {switching.StageFetch, func(j *switching.Journal) { j.Driver = d }},
		"cut off while it checked": {switching.StageCheck, func(j *switching.Journal) { j.Driver = d }},
	} {
		writeJournal(t, l, c.stage, c.edit)
		before, _ := os.ReadFile(l.SwitchJournal())
		h, _ := switchKeeper(t, l, nil)
		h.hello()
		h.stop()
		if after, _ := os.ReadFile(l.SwitchJournal()); string(after) != string(before) {
			t.Errorf("%s: the journal was changed to %s", what, after)
		}
	}
	mustPut(t, l.SwitchJournal(), "{")
	h, _ := switchKeeper(t, l, nil)
	h.hello()
	h.waitRecord("keeper.switch.found", func(r logx.Record) bool { return r.Code == switching.CodeNotRecorded })
}

// A switch that was cut off with its data being converted, or of which this
// keeper does not know the stage or the kind: the data is put back before a
// warden starts, whichever part of it had been moved back already.
func TestAKeeperPutsTheDataOfASwitchCutOffBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, stage string
		edit        func(*switching.Journal)
		moved       int  // files moved back before a cut of the way back
		self        bool // the driver is this very process
	}{
		{name: "backup", stage: switching.StageBackup},
		{name: "convert", stage: switching.StageConvert},
		{name: "keeper", stage: switching.StageKeeper},
		{name: "start", stage: switching.StageStart},
		{name: "this process", stage: switching.StageStart, self: true},
		{name: "cut while putting back 1", stage: switching.StageConvert, moved: 1},
		{name: "cut while putting back 2", stage: switching.StageConvert, moved: 2},
		{name: "cut while putting back 3", stage: switching.StageConvert, moved: 3},
		{name: "unknown stage", stage: "polish"},
		{name: "unknown stage, handed on", stage: "polish", edit: func(j *switching.Journal) { j.Driver = nil }},
		{name: "unknown kind", stage: switching.StageKeeper, edit: func(j *switching.Journal) { j.Kind = "sideways" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := switchLayout(t)
			want := dataNow(t, l)
			cutAt(t, l, c.stage)
			for i, p := range []string{"state/nestbox.db", "config/host.toml", "extensions/notes/record.json"} {
				if i < c.moved {
					_ = os.Remove(l.DB() + "-wal")
					_ = os.Remove(l.DB() + "-shm")
					if err := os.Rename(filepath.Join(l.BackupSet(setID), "files", p), filepath.Join(l.Data, p)); err != nil {
						t.Fatal(err)
					}
				}
			}
			d := gone(t)
			if c.self {
				self, err := switching.Self(sysProcs)
				if err != nil {
					t.Fatal(err)
				}
				d = &self
			}
			writeJournal(t, l, c.stage, func(j *switching.Journal) {
				j.Driver = d
				if c.edit != nil {
					c.edit(j)
				}
			})
			h, _ := switchKeeper(t, l, nil)
			h.hello()
			checkResult(t, l, switching.OutcomeReturned, c.stage, switching.CodeCutOff, "")
			checkData(t, l, want)
			if c := switchCalls(t, l); len(c) != 0 {
				t.Errorf("commands ran: %+v", c)
			}
		})
	}
}

// A switch that was handed on without a driver, or cut off with nothing
// converted, is gone on with from its stage, before any warden runs.
func TestAKeeperGoesOnWithASwitchFromItsStage(t *testing.T) {
	t.Parallel()
	rolling := func(j *switching.Journal) { j.Kind, j.Set = switching.KindRolling, "" }
	for _, c := range []struct {
		name, stage string
		cut         bool
		edit        func(*switching.Journal)
		commands    []string
		at          string // the stage at the hand-over
		moves       bool
	}{
		{name: "handed on at backup", stage: switching.StageBackup, commands: []string{"backup", "convert"}, at: switching.StageKeeper},
		{name: "handed on at convert", stage: switching.StageConvert, commands: []string{"convert"}, at: switching.StageKeeper},
		{name: "handed on at keeper", stage: switching.StageKeeper, at: switching.StageKeeper},
		{name: "handed on by an install", stage: switching.StageBackup, commands: []string{"backup", "convert"}, at: switching.StageKeeper, moves: true,
			edit: func(j *switching.Journal) { j.Caller = switching.CallerInstall }},
		{name: "rolling, cut at warden", stage: switching.StageWarden, cut: true, edit: rolling, at: switching.StageKeeper},
		{name: "rolling, cut at services", stage: switching.StageServices, cut: true, edit: rolling, at: switching.StageKeeper},
		{name: "rolling, cut at keeper", stage: switching.StageKeeper, cut: true, edit: rolling, at: switching.StageKeeper},
		{name: "rolling, cut at start", stage: switching.StageStart, cut: true, edit: rolling, at: switching.StageStart},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := switchLayout(t)
			d := gone(t)
			writeJournal(t, l, c.stage, func(j *switching.Journal) {
				if c.cut {
					j.Driver = d
				}
				if c.edit != nil {
					c.edit(j)
				}
			})
			h, calls := switchKeeper(t, l, nil)
			cl := h.handedOn(calls)
			var got []string
			for _, c := range switchCalls(t, l) {
				got = append(got, c.Argv[2])
			}
			if !reflect.DeepEqual(got, c.commands) {
				t.Errorf("the commands %q, want %q", got, c.commands)
			}
			if j := cl.journal; j.Stage != c.at || j.Ended() || switching.DriverOf(sysProcs, j.Driver) != switching.DriverSelf {
				t.Errorf("the journal at the hand-over: %+v, driver %+v", j, j.Driver)
			}
			if moved := cl.bin == l.NestboxExe(newVersion); moved != c.moves {
				t.Errorf("bin/nestbox at %s", cl.bin)
			}
			if len(h.findRecords("warden.start", nil)) != 0 {
				t.Error("a warden ran")
			}
		})
	}
	t.Run("handed on, and the copy fails", func(t *testing.T) {
		t.Parallel()
		l := switchLayout(t)
		want := dataNow(t, l)
		tell(t, l, newVersion, "backup", "fail no luck")
		writeJournal(t, l, switching.StageBackup, nil)
		h, _ := switchKeeper(t, l, nil)
		h.hello()
		checkResult(t, l, switching.OutcomeReturned, switching.StageBackup, switching.CodeConvertFailed, "no luck")
		checkData(t, l, want)
	})
}

// A switch that had reached its end: what is left of it is done, and the
// process goes to the version switched to. Nothing is put back.
func TestAKeeperFinishesASwitchThatHadSucceeded(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	d := gone(t)
	writeJournal(t, l, switching.StageDone, func(j *switching.Journal) { j.Driver = d })
	h, calls := switchKeeper(t, l, nil)
	cl := h.handedOn(calls)
	if cl.bin != l.NestboxExe(newVersion) || cl.journal.Result == nil {
		t.Errorf("at the hand-over: bin/nestbox at %s, journal %+v", cl.bin, cl.journal)
	}
	checkResult(t, l, switching.OutcomeDone, switching.StageDone, "", "")

	l = switchLayout(t)
	repoint(t, l.Bin(), l.NestboxExe(newVersion))
	writeJournal(t, l, switching.StageDone, func(j *switching.Journal) { j.Driver, j.From, j.To = d, newVersion, oldVersion })
	h, _ = switchKeeper(t, l, nil)
	h.hello()
	checkResult(t, l, switching.OutcomeDone, switching.StageDone, "", "")
	if got := resolved(t, l.Bin()); got != resolved(t, l.NestboxExe(oldVersion)) {
		t.Errorf("bin/nestbox at %s", got)
	}
}

// A keeper of the version switched to has the start before it: the switch
// ends, with the link moved, once its warden has said hello.
func TestAKeeperOfTheVersionSwitchedToEndsTheSwitchAtItsWardensHello(t *testing.T) {
	t.Parallel()
	for name, kind := range map[string]string{"conversion": switching.KindConversion, "rolling": switching.KindRolling, "restore": switching.KindRestore} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := switchLayout(t)
			want := dataNow(t, l)
			repoint(t, l.Bin(), l.NestboxExe(newVersion))
			d := gone(t)
			writeJournal(t, l, switching.StageKeeper, func(j *switching.Journal) {
				j.Kind, j.Driver, j.From, j.To, j.Set = kind, d, newVersion, oldVersion, ""
			})
			h, _ := switchKeeper(t, l, nil)
			h.keeperHello()
			if j := readJournal(t, l); j.Stage != switching.StageStart || j.Ended() || switching.DriverOf(sysProcs, j.Driver) != switching.DriverSelf {
				t.Errorf("before the hello: %+v, driver %+v", j, j.Driver)
			}
			h.sayHello("warden", oldVersion)
			h.waitRecord("keeper.switch.result", nil)
			checkResult(t, l, switching.OutcomeDone, switching.StageDone, "", "")
			if got := resolved(t, l.Bin()); got != resolved(t, l.NestboxExe(oldVersion)) {
				t.Errorf("bin/nestbox at %s", got)
			}
			if got := dataNow(t, l); !reflect.DeepEqual(got, want) {
				t.Errorf("the data was changed: %q", got)
			}
		})
	}
}

// While another process drives the switch a keeper that starts runs no
// warden, looks again on its clock, and goes by what the journal says once
// that process is gone. A stop meanwhile is heard.
func TestAKeeperWaitsForAnotherDriverOfASwitch(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	want := dataNow(t, l)
	cutAt(t, l, switching.StageConvert)
	d, end := startOther(t)
	writeJournal(t, l, switching.StageConvert, func(j *switching.Journal) { j.Driver = d })
	waits := func(h *harness) {
		t.Helper()
		h.waitRecord("keeper.switch.wait", nil)
		for range 3 {
			h.waitWaiters(1, "the next look at the journal")
			h.clk.Advance(switchLook)
		}
		h.waitWaiters(1, "the next look at the journal")
		if len(h.findRecords("warden.start", nil)) != 0 || len(h.findRecords("keeper.switch.wait", nil)) != 1 {
			t.Errorf("while it waits:\n%s", h.logText())
		}
		if j := readJournal(t, l); j.Ended() || j.Driver.PID != d.PID {
			t.Errorf("the journal while another drives it: %+v", j)
		}
	}
	h, _ := switchKeeper(t, l, nil)
	waits(h)
	h.stop()
	if err := h.runReturned(); err != nil {
		t.Errorf("Run at a stop: %v", err)
	}
	h, _ = switchKeeper(t, l, nil)
	waits(h)
	end()
	h.clk.Advance(switchLook)
	h.hello()
	checkResult(t, l, switching.OutcomeReturned, switching.StageConvert, switching.CodeCutOff, "")
	checkData(t, l, want)
}

// theSame says whether the process of a service still runs, by the name of its
// start: between two processes the start times of Linux are apart when the
// host's clock was set in between.
func theSame(t *testing.T, p ipc.ServiceProc) func() bool {
	t.Helper()
	was, err := sysProcs.Get(p.PID)
	if err != nil {
		t.Fatal(err)
	}
	same := func() bool { now, err := sysProcs.Get(p.PID); return err == nil && now.Run == was.Run }
	t.Cleanup(func() {
		if same() {
			_ = sysProcs.KillGroup(p.PGID, syscall.SIGKILL)
		}
	})
	return same
}

// With real processes: the keeper is killed while the command converts. A
// command that ends when its standard input closes, and one that lives on: the
// keeper that starts at once puts nothing back before the command has let the
// lock go, then everything, and only then starts a warden.
//
//gate:slow runs real keeper processes one after another
func TestAKeeperKilledWhileTheDataIsConverted(t *testing.T) {
	t.Parallel()
	for _, do := range []string{"hold", "live-on"} {
		t.Run(do, func(t *testing.T) {
			t.Parallel()
			l := switchLayout(t)
			want := dataNow(t, l)
			tell(t, l, newVersion, "convert", do)
			h, svc := startChildHarness(t, l)
			h.hello()
			h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
			runs := theSame(t, h.waitState("a", ipc.StateRunning))
			writeJournal(t, l, switching.StageBackup, nil)
			h.mustSwitch()
			waitHeld(t, l, newVersion, "convert")
			if !runs() {
				t.Error("the service does not run on while the data is converted")
			}
			converted := dataNow(t, l)
			c := switchCalls(t, l)
			pid := c[len(c)-1].PID
			if err := svc.kill(); err != nil {
				t.Fatal(err)
			}
			_ = svc.waitExit()
			svc.start()
			if do == "live-on" {
				h.waitRecord("keeper.switch.fail", func(r logx.Record) bool { return r.Code == switching.CodeCutOff })
				pause(300 * time.Millisecond)
				if _, err := sysProcs.Get(pid); err != nil {
					t.Errorf("the command does not live on: %v", err)
				}
				if got := dataNow(t, l); !reflect.DeepEqual(got, converted) || readJournal(t, l).Ended() {
					t.Errorf("something was put back while the command held the lock: %q", got)
				}
				letGo(t, l, newVersion, "convert")
			}
			h.hello()
			checkResult(t, l, switching.OutcomeReturned, switching.StageConvert, switching.CodeCutOff, "")
			checkData(t, l, want)
			if err := svc.stop(); err != nil {
				t.Errorf("the keeper did not stop cleanly: %v", err)
			}
		})
	}
}

// With a real exec: the process that the system service manager started goes
// on as the keeper of the new version (here this same keeper, placed as that
// version), which finds itself as the driver, starts the service again and
// ends the switch at its warden's hello.
//
//gate:slow runs real keeper processes one after another
func TestASwitchKeepsTheProcess(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	h, svc := startChildHarness(t, l)
	pid := svc.pid()
	h.hello()
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
	a := h.waitState("a", ipc.StateRunning)
	runs := theSame(t, a)
	writeJournal(t, l, switching.StageBackup, nil)
	h.mustSwitch()
	if m := h.hello(); m.Version != newVersion {
		t.Fatalf("the keeper is of version %s", m.Version)
	}
	eventually(t, "the result", func() bool { return readJournal(t, l).Ended() })
	checkResult(t, l, switching.OutcomeDone, switching.StageDone, "", "")
	if b := h.waitState("a", ipc.StateRunning); b.PID == a.PID || runs() {
		t.Errorf("service a: %+v, was %+v", b, a)
	}
	starts := keeperStarts(t, l)
	if !svc.running() || starts[len(starts)-1] != fmt.Sprint(pid, " ", newVersion) {
		t.Errorf("the system service manager's process runs: %v; the starts %q, want the last of %d", svc.running(), starts, pid)
	}
	if got := resolved(t, l.Bin()); got != resolved(t, l.NestboxExe(newVersion)) {
		t.Errorf("bin/nestbox at %s", got)
	}
	if err := svc.stop(); err != nil {
		t.Errorf("the new keeper did not stop cleanly: %v", err)
	}
}
