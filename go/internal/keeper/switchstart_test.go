package keeper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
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
	other := heldPID(t, l, newVersion, "convert")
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
	t.Run("an install", func(t *testing.T) {
		t.Parallel()
		l := switchLayout(t)
		h, _ := switchKeeper(t, l, errors.New("exec format error"))
		h.hello()
		writeJournal(t, l, switching.StageKeeper, func(j *switching.Journal) {
			j.Caller, j.Kind, j.Set = switching.CallerInstall, switching.KindRolling, ""
		})
		h.mustSwitch()
		if err := h.runReturned(); err == nil {
			t.Error("Run gave no error")
		}
		// bin/nestbox names the new version, whose keeper goes on.
		if j := readJournal(t, l); j.Ended() || j.Stage != switching.StageKeeper || resolved(t, l.Bin()) != resolved(t, l.NestboxExe(newVersion)) {
			t.Errorf("bin/nestbox at %s, journal %+v", resolved(t, l.Bin()), j)
		}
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
	// Nothing runs any more at that point, so the keeper does not wait there
	// for data that does not go back.
	t.Run("neither the link nor the data moves", func(t *testing.T) {
		t.Parallel()
		l := switchLayout(t)
		cutAt(t, l, switching.StageKeeper)
		_ = os.Remove(l.HostSettings())
		mustPut(t, filepath.Join(l.HostSettings(), "in-the-way"), "")
		mustPut(t, filepath.Join(l.Bin()+".new", "in-the-way"), "")
		h, calls := switchKeeper(t, l, nil)
		h.hello()
		writeJournal(t, l, switching.StageKeeper, func(j *switching.Journal) { j.Caller = switching.CallerInstall })
		h.mustSwitch()
		if err := h.runReturned(); err == nil || len(calls) != 0 {
			t.Errorf("Run: %v, %d execs", err, len(calls))
		}
		if j := readJournal(t, l); j.Ended() || j.Stage != switching.StageKeeper {
			t.Errorf("the journal: %+v", j)
		}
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
}

// A journal that cannot be read, damaged or of a later form, is moved aside,
// in place of an earlier one, and the backup set that lies there is named and
// kept.
func TestAJournalThatCannotBeReadIsMovedAside(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	cutAt(t, l, switching.StageConvert)
	want := dataNow(t, l)
	aside := l.SwitchJournal() + ".unreadable"
	for _, text := range []string{"{", `{"schema":2,"id":"sw-1","kind":"conversion","stage":"convert"}`} {
		mustPut(t, l.SwitchJournal(), text)
		h, _ := switchKeeper(t, l, nil)
		h.hello()
		h.stop()
		if b, err := os.ReadFile(aside); string(b) != text {
			t.Errorf("aside lies %q, %v; want %q", b, err, text)
		}
		if _, err := os.Lstat(l.SwitchJournal()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the journal is still there (%v)", err)
		}
		if r := h.findRecords("keeper.switch.found", attrs("sets", setID, "aside", aside)); len(r) != 1 || r[0].Code != switching.CodeNotRecorded {
			t.Errorf("the record: %+v", r)
		}
		_ = os.Remove(aside + ".kept")
		if err := os.Rename(aside, aside+".kept"); err != nil {
			t.Fatal(err)
		}
		mustPut(t, aside, "an earlier one")
	}
	_ = os.Remove(aside)
	_ = os.Remove(aside + ".kept")
	if got := dataNow(t, l); !reflect.DeepEqual(got, want) {
		t.Errorf("the data or the set was changed: %q", got)
	}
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

	// Without the link there is no result: the new version's keeper, or this
	// one at its next start, does both.
	l = switchLayout(t)
	mustPut(t, filepath.Join(l.Bin()+".new", "in-the-way"), "")
	writeJournal(t, l, switching.StageDone, func(j *switching.Journal) { j.Driver = d })
	h, calls = switchKeeper(t, l, nil)
	if cl := h.handedOn(calls); cl.journal.Ended() || cl.bin != l.NestboxExe(oldVersion) {
		t.Errorf("at the hand-over: bin/nestbox at %s, journal %+v", cl.bin, cl.journal)
	}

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
			if name == "rolling" { // the journal cannot be written at the hello: the result comes later
				j := readJournal(t, l)
				_ = os.Remove(l.SwitchJournal())
				mustPut(t, filepath.Join(l.SwitchJournal(), "in-the-way"), "")
				h.sayHello("warden", oldVersion)
				h.waitRecord("keeper.switch.result", func(r logx.Record) bool { return r.Code == switching.CodeNotRecorded })
				h.waitWaiters(2, "the next try and the wait for the desired state")
				_ = os.RemoveAll(l.SwitchJournal())
				if err := switching.Write(l.SwitchJournal(), j); err != nil {
					t.Fatal(err)
				}
				h.clk.Advance(10 * time.Second)
			} else {
				h.sayHello("warden", oldVersion)
			}
			h.waitRecord("keeper.switch.result", attrs("outcome", switching.OutcomeDone))
			eventually(t, "the result", func() bool { return readJournal(t, l).Ended() })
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

// The state file that a later version's ordinary update left names that
// version's warden, and one on trial: a keeper of the version switched to starts
// its own, and only its hello ends the switch.
func TestTheVersionSwitchedToStartsItsOwnWarden(t *testing.T) {
	t.Parallel()
	const later, latest = "0.4.2", "0.4.3"
	for _, kind := range []string{switching.KindRolling, switching.KindRestore} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			l := switchLayout(t)
			// The later version's update began under this version's keeper.
			good := KnownGoodWarden{Exe: resolved(t, linkKeeper(t, l, later)), Version: later, Keeper: oldVersion}
			writeState(t, l, State{WardenVersions: &WardenVersions{KnownGood: &good,
				Trial: &WardenTrial{Exe: resolved(t, linkKeeper(t, l, latest)), Version: latest, Attempts: 1}},
				KeeperTrial: &KeeperTrial{Exe: l.NestboxExe(later), Version: later, From: oldVersion, Attempts: 1, Stable: true}})
			writeJournal(t, l, switching.StageKeeper, func(j *switching.Journal) {
				j.Caller, j.Kind, j.From, j.To, j.Set = switching.CallerInstall, kind, later, oldVersion, ""
			})
			h, _ := switchKeeper(t, l, nil)
			h.keeperHello()
			own := resolved(t, l.NestboxExe(oldVersion))
			h.waitRecord("warden.start", nil) // written after the hello
			if r := h.findRecords("warden.start", nil); len(r) != 1 || r[0].Attr("exe") != own {
				t.Fatalf("not its own warden was started; log:\n%s", h.logText())
			}
			st := readState(t, l)
			if got := knownGood(st); got != (KnownGoodWarden{Exe: own, Version: oldVersion, Keeper: oldVersion}) || trialOf(st) != nil {
				t.Errorf("the known-good warden is %+v, on trial %+v", got, trialOf(st))
			}
			// The warden would point bin/nestbox at a stable keeper on trial.
			if st.KeeperTrial != nil {
				t.Errorf("a keeper is still on trial: %+v", st.KeeperTrial)
			}
			h.sayHello("command", oldVersion)
			h.sayHello("warden", later)
			if r := h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h"}); r.Type != ipc.TypeHealthReply {
				t.Fatalf("health: %+v", r)
			}
			if j := readJournal(t, l); j.Ended() || j.Stage != switching.StageStart {
				t.Errorf("after the hello of another version: %+v", j)
			}
			h.sayHello("warden", oldVersion)
			eventually(t, "the result", func() bool { return readJournal(t, l).Ended() })
			checkResult(t, l, switching.OutcomeDone, switching.StageDone, "", "")
		})
	}
}

// An install that goes back to this version and was cut off before the set was
// back: the set is put back whole before this version starts, and the process
// is not handed on to its own version.
func TestAKeeperPutsTheSetBackBeforeItsOwnStart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		kind, stage string
		handedOn    bool
	}{
		{switching.KindRestore, switching.StageBackup, true},
		{switching.KindRestore, switching.StageBackup, false},
		{switching.KindRestore, switching.StageConvert, true},
		{switching.KindRestore, switching.StageConvert, false},
		{switching.KindConversion, switching.StageConvert, true},
		{switching.KindConversion, switching.StageConvert, false},
	} {
		kind, stage, handedOn := c.kind, c.stage, c.handedOn
		t.Run(fmt.Sprintf("%s, %s, handed on %v", kind, stage, handedOn), func(t *testing.T) {
			t.Parallel()
			l := switchLayout(t)
			want := dataNow(t, l)
			cutAt(t, l, switching.StageConvert)
			d := gone(t)
			writeJournal(t, l, stage, func(j *switching.Journal) {
				j.Caller, j.Kind, j.From, j.To = switching.CallerInstall, kind, newVersion, oldVersion
				if !handedOn {
					j.Driver = d
				}
			})
			h, calls := switchKeeper(t, l, nil)
			h.keeperHello()
			if j := readJournal(t, l); j.Stage != switching.StageStart || j.Ended() {
				t.Errorf("before the hello: %+v", j)
			}
			checkData(t, l, want)
			h.sayHello("warden", oldVersion)
			h.waitRecord("keeper.switch.result", nil)
			checkResult(t, l, switching.OutcomeDone, switching.StageDone, "", "")
			if len(calls) != 0 {
				t.Error("the process was handed on")
			}
		})
	}
}

// A set that an install puts back is never given up: what fails is tried
// again, and no result says that the version before runs on.
func TestASetThatAnInstallPutsBackIsCarriedOnWith(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	want := dataNow(t, l)
	cutAt(t, l, switching.StageConvert)
	exe := l.NestboxExe(newVersion)
	if err := os.Rename(exe, exe+".kept"); err != nil {
		t.Fatal(err)
	}
	d := gone(t)
	writeJournal(t, l, switching.StageConvert, func(j *switching.Journal) {
		j.Caller, j.Kind, j.Driver = switching.CallerInstall, switching.KindRestore, d
	})
	h, calls := switchKeeper(t, l, nil)
	h.waitRecord("keeper.switch.back", attrs("delay", "10s"))
	h.waitWaiters(2, "the next try and the services' start")
	if j := readJournal(t, l); j.Ended() || len(h.findRecords("warden.start", nil)) != 0 {
		t.Errorf("while the target is missing: %+v", j)
	}
	if err := os.Rename(exe+".kept", exe); err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(10 * time.Second)
	h.handedOn(calls)
	checkData(t, l, want)
}

// While a new keeper or warden is on trial, a restart could start the version
// before: a switch that was handed on is left alone until the trial is over.
// One that was cut off is put back all the same.
func TestASwitchHandedOnWaitsForTheEndOfATrial(t *testing.T) {
	t.Parallel()
	keeperTrial := func(l layout.Layout) State {
		return State{KeeperTrial: &KeeperTrial{Exe: l.NestboxExe(oldVersion), Version: oldVersion, From: "0.4.0", Attempts: 1}}
	}
	start := func(t *testing.T, l layout.Layout) (*harness, chan execCall) {
		t.Helper()
		if err := os.Remove(l.Bin()); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(selfLink(t), l.Bin()); err != nil {
			t.Fatal(err)
		}
		return switchKeeper(t, l, nil)
	}
	t.Run("a keeper's", func(t *testing.T) {
		t.Parallel()
		l := switchLayout(t)
		writeState(t, l, keeperTrial(l))
		writeJournal(t, l, switching.StageBackup, nil)
		before, _ := os.ReadFile(l.SwitchJournal())
		h, calls := start(t, l)
		h.hello()
		h.healthTrial("h1", info(oldVersion, 1, 0, false))
		if after, _ := os.ReadFile(l.SwitchJournal()); string(after) != string(before) || len(switchCalls(t, l)) != 0 {
			t.Errorf("during the trial the journal was changed to %s", after)
		}
		repoint(t, l.Bin(), l.NestboxExe(oldVersion)) // as the warden does once the trial is stable
		h.healthTrial("h2", nil)
		if cl := h.handedOn(calls); cl.st.KeeperTrial != nil || len(switchCalls(t, l)) != 2 {
			t.Errorf("at the hand-over: trial %+v, %d commands", cl.st.KeeperTrial, len(switchCalls(t, l)))
		}
	})
	t.Run("a warden's", func(t *testing.T) {
		t.Parallel()
		l := switchLayout(t)
		fw := placeWarden(t, l, "0.4.2")
		own := KnownGoodWarden{Exe: resolved(t, l.NestboxExe(oldVersion)), Version: oldVersion, Keeper: oldVersion}
		writeState(t, l, State{WardenVersions: &WardenVersions{KnownGood: &own, Trial: &WardenTrial{Exe: resolved(t, fw.exe), Version: "0.4.2"}}})
		writeJournal(t, l, switching.StageBackup, nil)
		h, calls := switchKeeper(t, l, nil)
		h.keeperHello()
		h.sayHello("warden", "0.4.2")
		h.waitTrialHello("0.4.2", 1)
		if len(switchCalls(t, l)) != 0 {
			t.Error("the switch began during the trial")
		}
		h.clk.Advance(stableAfter)
		h.handedOn(calls)
	})
	// Where the data is converted already, or is to go back to this version's
	// form, no warden may start before that is settled.
	t.Run("converted", func(t *testing.T) {
		t.Parallel()
		l := switchLayout(t)
		cutAt(t, l, switching.StageKeeper)
		writeState(t, l, keeperTrial(l))
		writeJournal(t, l, switching.StageKeeper, nil)
		h, calls := start(t, l)
		h.handedOn(calls)
		if len(h.findRecords("warden.start", nil)) != 0 {
			t.Error("a warden started on converted data")
		}
	})
	t.Run("back to this version", func(t *testing.T) {
		t.Parallel()
		l := switchLayout(t)
		want := dataNow(t, l)
		cutAt(t, l, switching.StageConvert)
		fw := placeWarden(t, l, "0.4.2")
		own := KnownGoodWarden{Exe: resolved(t, l.NestboxExe(oldVersion)), Version: oldVersion, Keeper: oldVersion}
		writeState(t, l, State{WardenVersions: &WardenVersions{KnownGood: &own, Trial: &WardenTrial{Exe: resolved(t, fw.exe), Version: "0.4.2"}}})
		writeJournal(t, l, switching.StageBackup, func(j *switching.Journal) {
			j.Caller, j.Kind, j.From, j.To = switching.CallerInstall, switching.KindRestore, newVersion, oldVersion
		})
		h, _ := switchKeeper(t, l, nil)
		h.keeperHello()
		checkData(t, l, want)
	})
	t.Run("cut off", func(t *testing.T) {
		t.Parallel()
		l := switchLayout(t)
		want := dataNow(t, l)
		cutAt(t, l, switching.StageConvert)
		writeState(t, l, keeperTrial(l))
		d := gone(t)
		writeJournal(t, l, switching.StageConvert, func(j *switching.Journal) { j.Driver = d })
		h, _ := start(t, l)
		h.hello()
		checkResult(t, l, switching.OutcomeReturned, switching.StageConvert, switching.CodeCutOff, "")
		checkData(t, l, want)
	})
}

// A stop while the data cannot be put back yet: no result is written and no
// warden starts, neither in the keeper that carried the switch out nor in one
// that found it cut off. The journal names the keeper that is at it.
func TestAStopWhileTheDataIsPutBackWritesNoResult(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	want := dataNow(t, l)
	tell(t, l, newVersion, "convert", "wedge")
	h, _ := switchKeeper(t, l, nil)
	h.hello()
	h.setState("1", nil, nil) // ends the wait for the warden's desired state
	writeJournal(t, l, switching.StageBackup, nil)
	h.mustSwitch()
	stopped := func(wardens, waiters int) {
		t.Helper()
		h.waitRecord("keeper.switch.back", attrs("delay", "10s"))
		h.waitWaiters(waiters, "the next try")
		if j := readJournal(t, l); switching.DriverOf(sysProcs, j.Driver) != switching.DriverSelf {
			t.Errorf("the driver while the data is put back: %+v", j.Driver)
		}
		h.cancel()
		if err := h.runReturned(); err != nil {
			t.Errorf("Run at a stop: %v", err)
		}
		h.stop()
		if j := readJournal(t, l); j.Ended() || len(h.findRecords("warden.start", nil)) != wardens {
			t.Errorf("after the stop: %+v; log:\n%s", j, h.logText())
		}
	}
	stopped(1, 1)
	d := gone(t)
	j := readJournal(t, l)
	j.Driver = d
	if err := switching.Write(l.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
	h, _ = switchKeeper(t, l, nil)
	stopped(0, 2) // the services' start without a warden waits too
	if err := os.RemoveAll(l.HostSettings()); err != nil {
		t.Fatal(err)
	}
	h, _ = switchKeeper(t, l, nil)
	h.hello()
	checkResult(t, l, switching.OutcomeReturned, switching.StageConvert, switching.CodeCutOff, "")
	checkData(t, l, want)
}

// A keeper that starts and cannot get on with a switch, since the data cannot
// be put back whole, its lock is held, or the journal cannot be read now: no
// warden starts. The services start from the stored desired state after the
// wait for a warden, once, and run on when a later try has gone well.
func TestTheServicesStartWhileASwitchCannotBeSettled(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		block func(t *testing.T, l layout.Layout) (clear func())
	}{
		{"the data cannot be put back", func(t *testing.T, l layout.Layout) func() {
			_ = os.Remove(l.HostSettings())
			mustPut(t, filepath.Join(l.HostSettings(), "in-the-way"), "")
			return func() { _ = os.RemoveAll(l.HostSettings()) }
		}},
		{"the lock is held", func(t *testing.T, l layout.Layout) func() {
			release, err := fsx.TryLock(l.SwitchLock())
			if err != nil {
				t.Fatal(err)
			}
			return release
		}},
		{"the journal cannot be read now", func(t *testing.T, l layout.Layout) func() {
			b, err := os.ReadFile(l.SwitchJournal())
			if err != nil {
				t.Fatal(err)
			}
			_ = os.Remove(l.SwitchJournal())
			mustPut(t, filepath.Join(l.SwitchJournal(), "in-the-way"), "") // a folder is read as no file is
			return func() { _ = os.RemoveAll(l.SwitchJournal()); mustPut(t, l.SwitchJournal(), string(b)) }
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := switchLayout(t)
			want := dataNow(t, l)
			cutAt(t, l, switching.StageConvert)
			writeState(t, l, State{Desired: Desired{Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}}})
			d := gone(t)
			writeJournal(t, l, switching.StageConvert, func(j *switching.Journal) { j.Driver = d })
			clear := c.block(t, l)
			// Without passSwitchLock before the way is clear: the clock moves
			// here alone.
			h := startHarnessWith(t, l, func(cfg *Config) { cfg.Version, cfg.WardenExe = oldVersion, l.NestboxExe(oldVersion) })
			h.waitWaiters(2, "the next try and the services' start")
			h.clk.Advance(keeperWardenWait - time.Second)
			h.waitWaiters(2, "the next try and the services' start")
			if len(h.findRecords("service.start", nil)) != 0 {
				t.Error("a service started before the wait was over")
			}
			h.clk.Advance(time.Second)
			st := waitStateFile(t, l, "service a", func(st State) bool { return st.Services["a"].PID != 0 })
			clear()
			if len(h.findRecords("warden.start", nil)) != 0 || readJournal(t, l).Ended() {
				t.Error("a warden started, or a result was written, before the switch was settled")
			}
			h.waitWaiters(1, "the next try")
			passed := make(chan struct{})
			t.Cleanup(func() { close(passed) })
			go h.passSwitchLock(passed)
			h.clk.Advance(5 * time.Minute)
			h.hello()
			checkResult(t, l, switching.OutcomeReturned, switching.StageConvert, switching.CodeCutOff, "")
			checkData(t, l, want)
			if now := h.waitState("a", ipc.StateRunning); now.PID != st.Services["a"].PID || !alive(now) {
				t.Errorf("service a runs as %+v, was %+v", now, st.Services["a"])
			}
			h.clk.Advance(keeperWardenWait)
			for range 5 { // the loop has its turns
				h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h"})
			}
			if n := len(h.findRecords("keeper.fallback", nil)); n != 1 {
				t.Errorf("%d records of the start from the stored state", n)
			}
		})
	}
}

// ended is what endOtherKeepers does with the processes in run/keeper.json
// under the process table procs.
func ended(ctx context.Context, t *testing.T, procs proc.Proc, ps ...proc.Info) error {
	t.Helper()
	l := newLayout(t)
	st := otherKeeperState{}
	for _, p := range ps {
		st.Processes = append(st.Processes, struct {
			PID  int    `json:"pid"`
			Run  string `json:"run"`
			PGID int    `json:"pgid"`
		}{p.PID, p.Run, p.PGID})
	}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	mustPut(t, filepath.Join(filepath.Dir(l.KeeperState()), "keeper.json"), string(b))
	return newKeeper(Config{Layout: l, Procs: procs}).endOtherKeepers(ctx)
}

// noAnswer is a process table that cannot be asked, and that ends nothing.
type noAnswer struct {
	proc.Proc
	err  error
	sent int
}

func (n *noAnswer) Get(pid int) (proc.Info, error) {
	if n.err != nil {
		return proc.Info{}, n.err
	}
	return n.Proc.Get(pid)
}
func (n *noAnswer) KillGroup(int, syscall.Signal) error { n.sent++; return nil }

// The data is touched only once what the later keeper left is gone: a process
// table that cannot be asked has not said so, and a stop ends the wait.
func TestTheEndOfALaterKeepersProcessesIsWaitedFor(t *testing.T) {
	t.Parallel()
	p, ctx := detached(t), context.Background()
	table := &noAnswer{Proc: sysProcs, err: errors.New("too many open files")}
	if err := ended(ctx, t, table, p); err == nil || table.sent != 0 {
		t.Errorf("a process table that cannot be asked: %v, %d signals", err, table.sent)
	}
	table.err = proc.ErrNotFound
	if err := ended(ctx, t, table, p); err != nil || table.sent != 0 {
		t.Errorf("a process that is gone: %v, %d signals", err, table.sent)
	}
	table.err = nil
	stop, cancel := context.WithCancel(ctx)
	realClock.AfterFunc(20*time.Millisecond, cancel)
	from := realClock.Now()
	if err := ended(stop, t, table, p); err == nil || table.sent != 1 || realClock.Now().Sub(from) > groupGoneWait/2 {
		t.Errorf("a stop while it does not end: %v, %d signals, after %s", err, table.sent, realClock.Now().Sub(from))
	}
	if err := ended(ctx, t, slowKill{sysProcs, realClock}, p); err != nil {
		t.Error(err)
	}
	if now, err := sysProcs.Get(p.PID); err == nil && !now.Ended && now.Run == p.Run {
		t.Error("it is not gone when the wait is over")
	}
}

// A switch that was handed on and whose journal cannot be read when the trial
// is over is told once.
func TestAHandedOnSwitchThatCannotBeReadIsToldOnce(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	mustPut(t, filepath.Join(l.SwitchJournal(), "in-the-way"), "")
	sink := &logtest.Sink{}
	k := newKeeper(Config{Layout: l, Version: oldVersion, Log: logx.New(sink, realClock, nil, "keeper")})
	k.handedOn = true
	k.takeHandedOn()
	k.takeHandedOn()
	if r := sink.Find("keeper", "keeper.switch", switching.CodeNotRecorded, ""); len(r) != 1 || k.sw != nil {
		t.Errorf("records %+v, switch %+v", r, k.sw)
	}
}

// Both platforms' samples of the state file of a later version's keeper, the
// same byte for byte in the tests of the version that writes them.
func TestTheProcessesOfALaterKeeperAreRead(t *testing.T) {
	for name, run := range map[string]string{"keeper.json": "1803996607.104233", "keeper-linux.json": "0b7e6c1e-52a4-4f0a-9a53-6c1f7c1c9a44:2291"} {
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		var st otherKeeperState
		if err := json.Unmarshal(b, &st); err != nil {
			t.Fatal(err)
		}
		if len(st.Processes) != 4 || st.Processes[0].PID != 813 || st.Processes[0].PGID != 812 || st.Processes[0].Run != run || st.Processes[3].PID != 822 {
			t.Errorf("%s: %+v", name, st.Processes)
		}
	}
}

// watchedKills is the process table that tells each signal before it is sent.
type watchedKills struct {
	proc.Proc
	told func(target int, group bool)
}

func (w watchedKills) KillGroup(pgid int, sig syscall.Signal) error {
	w.told(pgid, true)
	return w.Proc.KillGroup(pgid, sig)
}

func (w watchedKills) Signal(pid int, sig syscall.Signal) error {
	w.told(pid, false)
	return w.Proc.Signal(pid, sig)
}

// What the killed keeper of the version switched to left running ends before
// the data is taken back from it: what its state file names by pid and start,
// each with its group, but for one in this keeper's own group, and nothing
// else. A switch that was cut off earlier had no such keeper.
func TestWhatALaterKeeperLeftEndsBeforeTheDataIsPutBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, stage string
		ends        bool
		spoil       string
	}{
		{"keeper", switching.StageKeeper, true, ""},
		{"start", switching.StageStart, true, ""},
		{"convert", switching.StageConvert, false, ""},
		{"no such field", switching.StageStart, false, `{"schema": 2}`},
		{"unreadable", switching.StageStart, false, "{"},
		{"unknown stage", "polish", true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := switchLayout(t)
			want := dataNow(t, l)
			cutAt(t, l, c.stage)
			service, other, unnamed := detached(t), detached(t), detached(t)
			warden := detachedHere(t)
			var state map[string]any
			if err := json.Unmarshal(sampleKeeper(t), &state); err != nil {
				t.Fatal(err)
			}
			type entry map[string]any
			state["processes"] = []entry{
				{"pid": warden.PID, "run": warden.Run, "pgid": warden.PGID},
				{"pid": 1 << 30, "run": service.Run, "pgid": 1 << 30},
				{"pid": other.PID, "run": other.Run + "0", "pgid": other.PGID},
				{"pid": unnamed.PID, "pgid": unnamed.PGID},
				{"pid": os.Getpid(), "run": warden.Run, "pgid": warden.PGID},
				{"pid": service.PID, "run": service.Run, "pgid": service.PGID},
			}
			b, _ := json.Marshal(state)
			if c.spoil != "" {
				b = []byte(c.spoil)
			}
			mustPut(t, filepath.Join(filepath.Dir(l.KeeperState()), "keeper.json"), string(b))
			d := gone(t)
			writeJournal(t, l, c.stage, func(j *switching.Journal) { j.Driver = d })
			var mu sync.Mutex
			sent := map[int]bool{}
			h := startHarnessWith(t, l, func(cfg *Config) {
				cfg.Version, cfg.WardenExe = oldVersion, l.NestboxExe(oldVersion)
				cfg.Procs = watchedKills{sysProcs, func(target int, group bool) {
					mu.Lock()
					defer mu.Unlock()
					sent[target] = group
					if _, err := os.Stat(filepath.Join(l.BackupSet(setID), switching.ListName)); err != nil {
						t.Errorf("%d is ended after the set was taken: %v", target, err)
					}
				}}
			})
			h.hello()
			checkResult(t, l, switching.OutcomeReturned, c.stage, switching.CodeCutOff, "")
			checkData(t, l, want)
			mu.Lock()
			got := fmt.Sprint(sent)
			mu.Unlock()
			wanted := map[int]bool{}
			if c.ends {
				wanted = map[int]bool{warden.PID: false, service.PGID: true}
			}
			if got != fmt.Sprint(wanted) {
				t.Errorf("signals to %s, want %v", got, wanted)
			}
			for what, p := range map[string]proc.Info{"the service": service, "the warden": warden} {
				if now, err := sysProcs.Get(p.PID); (err != nil || now.Ended || now.Run != p.Run) != c.ends {
					t.Errorf("%s: %+v, %v; want ended %v", what, now, err, c.ends)
				}
			}
			for what, p := range map[string]proc.Info{"one with another start": other, "one without a start": unnamed} {
				if now, err := sysProcs.Get(p.PID); err != nil || now.Run != p.Run {
					t.Errorf("%s was ended: %+v, %v", what, now, err)
				}
			}
		})
	}
}

func sampleKeeper(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "keeper-linux.json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// detachedHere is detached in this process's own group, as a warden is in its
// keeper's.
func detachedHere(t *testing.T) proc.Info {
	t.Helper()
	out, err := exec.Command("sh", "-c", "sleep 30 >/dev/null 2>&1 & echo $!").Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	info, err := sysProcs.Get(pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if now, err := sysProcs.Get(pid); err == nil && now.Run == info.Run {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	if info.PGID != syscall.Getpgrp() {
		t.Fatalf("process group %d is not this one's", info.PGID)
	}
	return info
}

// Also where nothing was converted, a command of the driver that is gone ends
// before the switch goes on: the lock it holds is waited for, and the wait is
// told. A lock that cannot be opened is told as that.
func TestASwitchCutOffGoesOnOnlyUnderTheLock(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	d := gone(t)
	writeJournal(t, l, switching.StageKeeper, func(j *switching.Journal) { j.Kind, j.Set, j.Driver = switching.KindRolling, "", d })
	mustPut(t, filepath.Join(l.SwitchLock(), "in-the-way"), "")
	h, calls := switchKeeper(t, l, nil)
	h.waitRecord("keeper.switch.back", func(r logx.Record) bool { return r.Code == "lock_failed" && r.Attr("delay") == "10s" })
	h.waitWaiters(2, "the next try and the services' start")
	if err := os.RemoveAll(l.SwitchLock()); err != nil {
		t.Fatal(err)
	}
	release, err := fsx.TryLock(l.SwitchLock())
	if err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(10 * time.Second)
	h.waitRecord("keeper.switch.lock", nil)
	h.waitWaiters(2, "the next look at the lock and the services' start")
	if len(calls) != 0 || len(h.findRecords("keeper.stop", nil)) != 0 {
		t.Error("the switch went on while the lock was held")
	}
	release()
	h.clk.Advance(time.Second)
	h.handedOn(calls)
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
		// A journal that cannot be read for a moment is not set aside.
		if err := os.Rename(l.SwitchJournal(), l.SwitchJournal()+".kept"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(l.SwitchJournal(), 0o700); err != nil {
			t.Fatal(err)
		}
		h.clk.Advance(switchLook)
		h.waitRecord("keeper.switch.found", attrs("delay", "10s"))
		if err := os.Remove(l.SwitchJournal()); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(l.SwitchJournal()+".kept", l.SwitchJournal()); err != nil {
			t.Fatal(err)
		}
		h.waitWaiters(2, "the next look and the services' start")
		h.clk.Advance(10 * time.Second)
		h.waitWaiters(2, "the next look and the services' start")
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
			// The keeper's own waits at full length: none ends the command,
			// however slow the computer is.
			h, svc := startChildHarnessScaled(t, l, 1)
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
	h, svc := startChildHarnessScaled(t, l, 1)
	pid := svc.pid()
	h.hello()
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
	a := h.waitState("a", ipc.StateRunning)
	runs := theSame(t, a)
	writeJournal(t, l, switching.StageBackup, nil)
	h.mustSwitch()
	if m := h.keeperHello(); m.Version != newVersion {
		t.Fatalf("the keeper is of version %s", m.Version)
	}
	h.sayHello("warden", newVersion)
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "2", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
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
