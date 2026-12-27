package keeper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/switching"
)

// execCall is what the keeper left at the moment it handed its process on.
type execCall struct {
	argv, env []string
	st        State
	journal   *switching.Journal
	bin       string
	left      []string // services and wardens of the state that still ran
}

// switchKeeper starts an in-process keeper of the old version on l, whose
// exec is noted and returns execErr.
func switchKeeper(t *testing.T, l layout.Layout, execErr error) (*harness, chan execCall) {
	t.Helper()
	calls := make(chan execCall, 4)
	h := startHarnessWith(t, l, func(c *Config) {
		c.Version, c.WardenExe = oldVersion, l.NestboxExe(oldVersion)
		c.Exec = func(argv0 string, argv, env []string) error {
			if argv0 != argv[0] {
				t.Errorf("exec of %s as %q", argv0, argv)
			}
			cl := execCall{argv: argv, env: env}
			cl.st, _ = loadState(l.KeeperState())
			cl.journal, _ = switching.Read(l.SwitchJournal())
			cl.bin, _ = os.Readlink(l.Bin())
			calls <- cl
			return execErr
		}
	})
	ended := make(chan struct{})
	t.Cleanup(func() { close(ended) })
	go h.passSwitchLock(ended)
	return h, calls
}

func (h *harness) askSwitch(id string) ipc.Message {
	h.t.Helper()
	return h.request(ipc.Message{Type: ipc.TypeSwitch, ID: id, Journal: h.layout.SwitchJournal()})
}

func (h *harness) mustSwitch() {
	h.t.Helper()
	if r := h.askSwitch("sw"); r.Type != ipc.TypeAck || !r.OK || r.Code != "" {
		h.t.Fatalf("the switch: %+v", r)
	}
}

// handedOn waits for the exec and Run's return, and checks what was executed.
func (h *harness) handedOn(calls chan execCall) execCall {
	h.t.Helper()
	if err := h.runReturned(); err != nil {
		h.t.Fatalf("Run after the exec: %v; log:\n%s", err, h.logText())
	}
	select {
	case cl := <-calls:
		exe := h.layout.NestboxExe(newVersion)
		if !reflect.DeepEqual(cl.argv, []string{exe, "keeper"}) || !reflect.DeepEqual(cl.env, os.Environ()) {
			h.t.Fatalf("exec of %q (environment the keeper's: %v)", cl.argv, reflect.DeepEqual(cl.env, os.Environ()))
		}
		if len(cl.st.Services) != 0 || cl.st.Warden != nil {
			h.t.Fatalf("the state at the exec names services %v and the warden %+v", cl.st.Services, cl.st.Warden)
		}
		return cl
	default:
		h.t.Fatalf("no exec; log:\n%s", h.logText())
	}
	return execCall{}
}

// The whole of the keeper's part: the warden ends, the target copies and the
// release on the way and the target convert, each called as the two versions
// have agreed, while the services run on with their pids; one that ends
// meanwhile is noted for the next warden. Then everything stops and the
// process goes to the target's keeper, with the journal as both versions keep
// it.
func TestASwitchConvertsWhileTheServicesRunAndHandsTheProcessOn(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	placeTarget(t, l, viaVersion)
	tell(t, l, newVersion, "backup", "hold")
	tell(t, l, viaVersion, "convert", "hold")
	h, calls := switchKeeper(t, l, nil)
	h.hello()
	end := filepath.Join(l.Home, "end-b")
	s := h.startAll("1", shSpec("a", sleepy), shSpec("b", idleTrap+"while [ ! -e "+end+" ]; do sleep 0.02; done; rm "+end+"; exit 3"))
	a, b := s[0], s[1]
	w := *readState(t, l).Warden
	at := time.Date(2027, 3, 2, 14, 10, 7, 0, time.UTC)
	h.clk.AdvanceTo(at)
	writeJournal(t, l, switching.StageBackup, func(j *switching.Journal) { j.ByWay = []string{viaVersion} })

	h.mustSwitch()
	waitHeld(t, l, newVersion, "backup")
	if proc.Alive(sysProcs, w.PID, w.Start) {
		t.Error("the warden still runs while the data is copied")
	}
	mustAlive(t, "during backup", a, b)
	h.clk.AdvanceTo(at.Add(5 * time.Second))
	letGo(t, l, newVersion, "backup")
	waitHeld(t, l, viaVersion, "convert")
	mustAlive(t, "during convert", a, b)
	mustPut(t, end, "")
	waitStateFile(t, l, "b's end and its next run", func(st State) bool {
		return len(st.PendingRecords) == 1 && st.PendingRecords[0].Detail == "b exit 3" && st.Services["b"].PID != 0 && st.Services["b"].PID != b.PID
	})
	h.clk.AdvanceTo(at.Add(8 * time.Second))
	mustAlive(t, "until the services stop", a)
	letGo(t, l, viaVersion, "convert")

	cl := h.handedOn(calls)
	if alive(a) {
		t.Error("service a runs after the hand-over")
	}
	if len(cl.st.PendingRecords) != 1 || len(cl.st.Desired.Specs) != 2 {
		t.Errorf("the state at the exec: records %+v, %d specs", cl.st.PendingRecords, len(cl.st.Desired.Specs))
	}
	if cl.bin != l.NestboxExe(oldVersion) {
		t.Errorf("bin/nestbox moved to %s in an update", cl.bin)
	}
	// The journal is the sample but for the driver, this process, and the
	// release on the way.
	self, err := switching.Self(sysProcs)
	if err != nil {
		t.Fatal(err)
	}
	var want switching.Journal
	if err := json.Unmarshal(sampleFile(t, "switch.json"), &want); err != nil {
		t.Fatal(err)
	}
	want.Driver, want.ByWay = &self, []string{viaVersion}
	got, _ := json.Marshal(cl.journal)
	wanted, _ := json.Marshal(want)
	if string(got) != string(wanted) {
		t.Errorf("the journal at the exec\n%s\nwant\n%s", got, wanted)
	}
	var argvs [][]string
	for _, c := range switchCalls(t, l) {
		argvs = append(argvs, c.Argv)
		if resolved(t, c.Dir) != resolved(t, l.Data) || c.PGID != c.PID || !reflect.DeepEqual(c.Env, os.Environ()) {
			t.Errorf("%q ran in %s, in the group %d of %d, with the keeper's environment: %v", c.Argv, c.Dir, c.PGID, c.PID, reflect.DeepEqual(c.Env, os.Environ()))
		}
	}
	if want := [][]string{
		{l.NestboxExe(newVersion), "switch", "backup", "--journal", l.SwitchJournal()},
		{l.NestboxExe(viaVersion), "switch", "convert", "--journal", l.SwitchJournal()},
		{l.NestboxExe(newVersion), "switch", "convert", "--journal", l.SwitchJournal()},
	}; !reflect.DeepEqual(argvs, want) {
		t.Errorf("the commands\n%q\nwant\n%q", argvs, want)
	}
	h.waitRecord("keeper.switch.output", attrs("line", "convert begins", "stream", "stdout", "version", viaVersion))
}

// An install that converts nothing begins at the hand-over: no command runs,
// the warden and the services stop, and bin/nestbox moves before the exec.
func TestAnInstallThatConvertsNothingMovesTheLinkAndHandsOn(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	h, calls := switchKeeper(t, l, nil)
	h.hello()
	a := h.startAll("1", shSpec("a", sleepy))[0]
	writeJournal(t, l, switching.StageKeeper, func(j *switching.Journal) {
		j.Caller, j.Kind, j.Set = switching.CallerInstall, switching.KindRolling, ""
	})
	h.mustSwitch()
	cl := h.handedOn(calls)
	if alive(a) || cl.bin != l.NestboxExe(newVersion) || cl.journal.Stage != switching.StageKeeper || cl.journal.Driver == nil || cl.journal.Ended() {
		t.Errorf("service a alive: %v, bin/nestbox at %s, journal %+v", alive(a), cl.bin, cl.journal)
	}
	if c := switchCalls(t, l); len(c) != 0 {
		t.Errorf("commands ran: %+v", c)
	}
}

// Each refusal has its code, stops nothing and leaves the journal as it was.
func TestASwitchIsRefusedWithACode(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	placeTarget(t, l, viaVersion)
	open := linkKeeper(t, l, "0.5.1")
	if err := os.Rename(open, open+".kept"); err != nil {
		t.Fatal(err)
	}
	writeExecutable(t, open, []byte("#!/bin/sh\n"), 0o722)
	h, _ := switchKeeper(t, l, nil)
	h.hello()
	a := h.startAll("1", shSpec("a", sleepy))[0]
	pid := readState(t, l).Warden.PID
	for i, c := range []struct {
		what, code, says string
		stage            string
		edit             func(*switching.Journal)
		path             string
		prepare          func()
	}{
		{what: "another path", code: switching.CodeNotRecorded, says: "is not", path: filepath.Join(l.Home, "switch.json")},
		{what: "no journal", code: switching.CodeNotRecorded, says: "there is no journal", prepare: func() { os.Remove(l.SwitchJournal()) }},
		{what: "an unreadable one", code: switching.CodeNotRecorded, says: "not a journal", prepare: func() { mustPut(t, l.SwitchJournal(), "{") }},
		{what: "one that has ended", code: switching.CodeNotRecorded, says: "under way", edit: func(j *switching.Journal) { j.End(switching.OutcomeFailed, "", "", h.clk.Now()) }},
		{what: "one of Claude Code alone", code: switching.CodeNotRecorded, says: "under way", edit: func(j *switching.Journal) { j.Kind = switching.KindClaude }},
		{what: "a stage before the keeper's", code: switching.CodeNotRecorded, says: "cannot begin with", stage: switching.StageCheck},
		{what: "a stage it does not know", code: switching.CodeNotRecorded, says: "cannot begin with", stage: "polish"},
		{what: "a kind it does not know", code: switching.CodeNotRecorded, says: "cannot begin with", edit: func(j *switching.Journal) { j.Kind = "sideways" }},
		{what: "a set without a name", code: switching.CodeNotRecorded, says: "not the name of a backup set", edit: func(j *switching.Journal) { j.Set = "" }},
		{what: "one that has a driver", code: switching.CodeSwitchRunning, says: "has a driver", edit: func(j *switching.Journal) { j.Driver = &switching.Driver{PID: 1} }},
		{what: "a target that is not placed", code: switching.CodeFileRefused, says: "missing", edit: func(j *switching.Journal) { j.To = "0.6.0" }},
		{what: "a target outside", code: switching.CodeFileRefused, says: "not_version_path", edit: func(j *switching.Journal) { j.To = "../../../bin" }},
		{what: "a target others may write", code: switching.CodeFileRefused, says: "writable", edit: func(j *switching.Journal) { j.To = "0.5.1" }},
		{what: "a release on the way not placed", code: switching.CodeFileRefused, says: "0.4.7", edit: func(j *switching.Journal) { j.ByWay = []string{viaVersion, "0.4.7"} }},
	} {
		stage := c.stage
		if stage == "" {
			stage = switching.StageBackup
		}
		writeJournal(t, l, stage, c.edit)
		if c.prepare != nil {
			c.prepare()
		}
		before, _ := os.ReadFile(l.SwitchJournal())
		path := c.path
		if path == "" {
			path = l.SwitchJournal()
		}
		r := h.request(ipc.Message{Type: ipc.TypeSwitch, ID: "r" + itoa(i), Journal: path})
		if r.Type != ipc.TypeAck || r.OK || r.Code != c.code || !strings.Contains(r.Error, c.says) {
			t.Errorf("%s: %+v, want %s with %q", c.what, r, c.code, c.says)
		}
		if after, _ := os.ReadFile(l.SwitchJournal()); string(after) != string(before) {
			t.Errorf("%s: the journal was changed to %s", c.what, after)
		}
	}
	if os.Getuid() != 0 { // a journal that cannot be written: read, but not replaced
		writeJournal(t, l, switching.StageBackup, nil)
		state := filepath.Dir(l.SwitchJournal())
		if err := os.Chmod(state, 0o500); err != nil {
			t.Fatal(err)
		}
		r := h.askSwitch("w")
		_ = os.Chmod(state, 0o700)
		if r.OK || r.Code != switching.CodeNotRecorded || readJournal(t, l).Driver != nil {
			t.Errorf("a journal that cannot be written: %+v", r)
		}
	}
	if r := h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h"}); r.Type != ipc.TypeHealthReply || r.Code != "" {
		t.Errorf("health after the refusals: %+v", r)
	}
	if now := readState(t, l).Warden; now == nil || now.PID != pid || !alive(a) {
		t.Errorf("after the refusals: warden %+v (was %d), service a alive: %v", now, pid, alive(a))
	}
}

// While a switch runs, a second one and the trials of a new warden or keeper
// are refused; and during such a trial a switch is. The warden that is being
// ended for the switch is told nothing more.
func TestASwitchAndATrialRefuseEachOther(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	tell(t, l, newVersion, "backup", "hold")
	calls := make(chan execCall, 1)
	h := startHarnessWith(t, l, func(c *Config) {
		c.Version, c.WardenExe = oldVersion, l.NestboxExe(oldVersion)
		c.WardenEnv = append(c.WardenEnv, "NESTBOX_HELPER_IGNORE_TERM=1") // it can still ask while it is ended
		c.Exec = func(string, []string, []string) error { calls <- execCall{}; return nil }
	})
	h.hello()
	end := filepath.Join(l.Home, "end-a")
	h.startAll("1", shSpec("a", idleTrap+"while [ ! -e "+end+" ]; do sleep 0.02; done; rm "+end+"; exit 3"))
	writeJournal(t, l, switching.StageBackup, nil)
	h.mustSwitch()
	mustPut(t, end, "") // what happens while the warden is being ended is kept for the next one
	waitStateFile(t, l, "the end of service a", func(st State) bool {
		return len(st.PendingRecords) == 1 && st.PendingRecords[0].Detail == "a exit 3"
	})
	if r := h.askSwitch("2"); r.OK || r.Code != switching.CodeSwitchRunning || !strings.Contains(r.Error, newVersion) {
		t.Errorf("a second switch: %+v", r)
	}
	if r := h.upgrade("3", l.NestboxExe(newVersion), newVersion); r.OK || !strings.Contains(r.Error, "under way") {
		t.Errorf("a new warden: %+v", r)
	}
	if r := h.upgradeKeeper("4", l.NestboxExe(newVersion), newVersion); r.OK || !strings.Contains(r.Error, "under way") {
		t.Errorf("a new keeper: %+v", r)
	}
	h.clk.Advance(ipc.StopGrace) // the warden that ignores its end is killed
	waitHeld(t, l, newVersion, "backup")
	letGo(t, l, newVersion, "backup")
	if err := h.runReturned(); err != nil || len(calls) != 1 {
		t.Fatalf("the first switch: %v, %d execs", err, len(calls))
	}

	l = switchLayout(t)
	h, _ = switchKeeper(t, l, nil)
	h.hello()
	writeJournal(t, l, switching.StageBackup, nil)
	if r := h.upgrade("u", l.NestboxExe(newVersion), newVersion); !r.OK {
		t.Fatalf("a new warden: %+v", r)
	}
	h.waitTrialStart(1)
	h.keeperHello()
	if r := h.askSwitch("5"); r.OK || r.Code != switching.CodeSwitchRunning {
		t.Errorf("a switch before the hello of a warden on trial: %+v", r)
	}
	h.sayHello("warden", newVersion)
	h.waitTrialHello(newVersion, 1)
	if r := h.askSwitch("6"); r.OK || r.Code != switching.CodeSwitchRunning {
		t.Errorf("a switch during the trial of a new warden: %+v", r)
	}

	l = switchLayout(t)
	writeState(t, l, State{KeeperTrial: &KeeperTrial{Exe: l.NestboxExe(newVersion), Version: newVersion, From: oldVersion, Attempts: 1}})
	h = trialKeeper(t, l, l.NestboxExe(newVersion), newVersion, 1)
	h.hello()
	writeJournal(t, l, switching.StageBackup, func(j *switching.Journal) { j.To = oldVersion })
	if r := h.askSwitch("7"); r.OK || r.Code != switching.CodeSwitchRunning {
		t.Errorf("a switch asked of a keeper on trial: %+v", r)
	}
}

// Whatever fails before the services stop, the data is byte for byte as it
// was, the result says what failed, the known-good warden runs again and the
// services never stopped.
func TestAFailedStagePutsTheDataBack(t *testing.T) {
	t.Parallel()
	full := "write state/x: " + syscall.ENOSPC.Error()
	spoil := func(what string) func(*testing.T, *harness, layout.Layout) {
		return func(t *testing.T, h *harness, l layout.Layout) {
			waitHeld(t, l, newVersion, what)
			if err := os.Rename(l.NestboxExe(newVersion), l.NestboxExe(newVersion)+".kept"); err != nil {
				t.Fatal(err)
			}
			letGo(t, l, newVersion, what)
		}
	}
	for _, c := range []struct {
		name                string
		ver, what, do       string
		during              func(t *testing.T, h *harness, l layout.Layout)
		stage, code, detail string
	}{
		{name: "backup", ver: newVersion, what: "backup", do: "fail the database\tis damaged",
			stage: switching.StageBackup, code: switching.CodeConvertFailed, detail: "the database is damaged"},
		{name: "backup on a full disk", ver: newVersion, what: "backup", do: "fail " + full,
			stage: switching.StageBackup, code: switching.CodeNoSpace, detail: full},
		{name: "convert", ver: newVersion, what: "convert", do: "fail folder a cannot be converted",
			stage: switching.StageConvert, code: switching.CodeConvertFailed, detail: "folder a cannot be converted"},
		{name: "convert of a release on the way", ver: viaVersion, what: "convert", do: "fail no such table",
			stage: switching.StageConvert, code: switching.CodeConvertFailed, detail: "no such table"},
		{name: "no end", ver: newVersion, what: "convert", do: "hang", during: func(t *testing.T, h *harness, l layout.Layout) {
			other := heldPID(t, l, newVersion, "convert")
			h.clk.Advance(switchConvertLimit - time.Second)
			pause(20 * time.Millisecond)
			c := switchCalls(t, l)
			pid := c[len(c)-1].PID
			if _, err := sysProcs.Get(pid); err != nil {
				t.Errorf("the command ended before its limit: %v", err)
			}
			h.clk.Advance(time.Second)
			eventually(t, "the end of the command and its group", func() bool {
				_, err1 := sysProcs.Get(pid)
				_, err2 := sysProcs.Get(other)
				return err1 != nil && err2 != nil
			})
		}, stage: switching.StageConvert, code: switching.CodeConvertFailed, detail: "did not end within 15 minutes: still working"},
		{name: "a target spoiled before it converts", ver: newVersion, what: "backup", do: "hold", during: spoil("backup"),
			stage: switching.StageConvert, code: switching.CodeFileRefused, detail: "missing: "},
		{name: "a target spoiled before the hand-over", ver: newVersion, what: "convert", do: "hold", during: spoil("convert"),
			stage: switching.StageKeeper, code: switching.CodeFileRefused, detail: "missing: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := switchLayout(t)
			placeTarget(t, l, viaVersion)
			tell(t, l, c.ver, c.what, c.do)
			want := dataNow(t, l)
			h, _ := switchKeeper(t, l, nil)
			h.hello()
			a := h.startAll("1", shSpec("a", sleepy))[0]
			writeJournal(t, l, switching.StageBackup, func(j *switching.Journal) { j.ByWay = []string{viaVersion} })
			h.mustSwitch()
			if c.during != nil {
				c.during(t, h, l)
			}
			h.hello() // the known-good warden's, after the result was written
			checkResult(t, l, switching.OutcomeReturned, c.stage, c.code, c.detail)
			checkData(t, l, want)
			if s := h.waitState("a", ipc.StateRunning); s.PID != a.PID || !alive(a) {
				t.Errorf("service a runs as %d, was %d", s.PID, a.PID)
			}
			if kg := knownGood(readState(t, l)); kg.Version != oldVersion {
				t.Errorf("the known-good warden is %+v", kg)
			}
			// The switch is over for the keeper: another one may begin.
			writeJournal(t, l, "polish", nil)
			if r := h.askSwitch("next"); r.Code != switching.CodeNotRecorded {
				t.Errorf("the next switch: %+v", r)
			}
		})
	}
}

// A stage that cannot be written into the journal is not begun, and the way
// back does not need the journal: the data goes back and the warden runs
// although no result can be written either.
func TestAStageThatCannotBeWrittenIsNotBegun(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	tell(t, l, newVersion, "backup", "bury-journal")
	want := dataNow(t, l)
	h, _ := switchKeeper(t, l, nil)
	h.hello()
	h.setState("1", nil, nil) // ends the wait for the warden's desired state
	writeJournal(t, l, switching.StageBackup, nil)
	h.mustSwitch()
	h.hello()
	checkData(t, l, want)
	if c := switchCalls(t, l); len(c) != 1 {
		t.Errorf("%d commands ran, want the copy alone", len(c))
	}
	h.waitRecord("keeper.switch.fail", func(r logx.Record) bool { return r.Code == switching.CodeNotRecorded })
	h.waitRecord("keeper.switch.result", func(r logx.Record) bool { return r.Code == switching.CodeNotRecorded })
	// The result is written later, although nothing else happens. The try that
	// follows at once is over first: it must not find the journal away.
	h.waitWaiters(1, "the next try")
	if err := os.RemoveAll(l.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	writeJournal(t, l, switching.StageBackup, nil)
	h.clk.Advance(5 * time.Minute)
	eventually(t, "the result", func() bool { return readJournal(t, l).Ended() })
	checkResult(t, l, switching.OutcomeReturned, switching.StageConvert, switching.CodeNotRecorded, "journal")
}

// The late result goes only into the journal of its own switch: a journal that
// cannot be read or used is left as it is and looked at again, and another
// switch's ends the tries.
func TestALateResultIsWrittenIntoItsOwnJournalAlone(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	clk := clocktest.New(time.Unix(0, 0))
	k := newKeeper(Config{Layout: l, Clock: clk})
	late := func(id string) *switching.Journal {
		j := writeJournal(t, l, switching.StageConvert, func(j *switching.Journal) { j.ID = id })
		j.End(switching.OutcomeReturned, switching.CodeCutOff, "", clk.Now())
		return j
	}
	k.untold = late("sw-1")
	const later = `{"schema": 2, "id": "sw-2", "to": "0.6.0"}`
	mustPut(t, l.SwitchJournal(), later)
	for range 3 {
		k.tellResult()
		next := k.tellTimer
		k.tellResult() // as at a save of the state in between
		if b, _ := os.ReadFile(l.SwitchJournal()); string(b) != later || k.untold == nil || next == nil || k.tellTimer != next {
			t.Fatalf("a journal of a later form: %s, still to tell %v, timers %v, %v", b, k.untold != nil, next, k.tellTimer)
		}
		k.tellTimer = nil // as the loop does when it has fired
	}
	writeJournal(t, l, switching.StageConvert, func(j *switching.Journal) { j.ID = "sw-2" })
	k.tellResult()
	if j := readJournal(t, l); j.Ended() || k.untold != nil {
		t.Errorf("another switch's journal: %+v, still to tell %v", j, k.untold)
	}
	k.untold = late("sw-3")
	k.tellResult()
	if j := readJournal(t, l); !j.Ended() || k.untold != nil || k.tellTimer != nil {
		t.Errorf("its own journal: %+v, still to tell %v", j, k.untold)
	}
}

// A stage of an install that puts a set back is written again until it is; of
// any other switch it has failed.
func TestAStageOfAnInstallThatPutsASetBackIsWrittenAgain(t *testing.T) {
	t.Parallel()
	k := newKeeper(Config{Layout: newLayout(t), Clock: clocktest.New(time.Unix(0, 0))})
	for kind, want := range map[string]int{switching.KindRestore: 2, switching.KindConversion: 1} {
		tries := 0
		err := k.begin(context.Background(), &switching.Journal{Kind: kind}, func() error {
			if tries++; tries == 1 { // the first delay is none
				return errors.New("no luck")
			}
			return nil
		})
		var failed *stageError
		if tries != want || (err == nil) != (want == 2) || err != nil && (!errors.As(err, &failed) || failed.code != switching.CodeNotRecorded) {
			t.Errorf("%s: %d tries, %v", kind, tries, err)
		}
	}
}

// A keeper that is healthy in its trial takes a switch as soon as bin/nestbox
// names it, also before a health request has told it so.
func TestASwitchIsTakenOnceTheLinkNamesTheKeeperOnTrial(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	repoint(t, l.Bin(), selfLink(t))
	writeState(t, l, State{KeeperTrial: &KeeperTrial{Exe: l.NestboxExe(oldVersion), Version: oldVersion, From: "0.4.0", Attempts: 1, Stable: true}})
	h, calls := switchKeeper(t, l, nil)
	h.hello()
	writeJournal(t, l, switching.StageBackup, nil)
	if r := h.askSwitch("1"); r.OK || r.Code != switching.CodeSwitchRunning {
		t.Errorf("before the link moved: %+v", r)
	}
	repoint(t, l.Bin(), l.NestboxExe(oldVersion))
	h.mustSwitch()
	if cl := h.handedOn(calls); cl.st.KeeperTrial != nil {
		t.Errorf("the state at the exec names the trial %+v", cl.st.KeeperTrial)
	}
}

// The result's detail is one line that can be shown.
func TestTheDetailOfAResultIsOneShortLine(t *testing.T) {
	if got := oneLine("a\n b\tc "); got != "a b c" {
		t.Errorf("%q", got)
	}
	if got := oneLine(strings.Repeat("é", 1000)); len([]rune(got)) != switchDetailChars || !strings.HasSuffix(got, "é...") {
		t.Errorf("%d characters: %q", len([]rune(got)), got)
	}
}

// A command that was ended by a signal which is not the keeper's: with the
// keeper's own stop, which reaches both, nothing is written; alone, the switch
// was cut off, and the conversion has not failed.
func TestACommandEndedBySomebodyElsesSignal(t *testing.T) {
	t.Parallel()
	for _, stop := range []bool{true, false} {
		t.Run(fmt.Sprintf("the keeper stops too %v", stop), func(t *testing.T) {
			t.Parallel()
			l := switchLayout(t)
			want := dataNow(t, l)
			tell(t, l, newVersion, "convert", "live-on")
			h, _ := switchKeeper(t, l, nil)
			h.hello()
			h.setState("1", nil, nil) // ends the wait for the warden's desired state
			writeJournal(t, l, switching.StageBackup, nil)
			h.mustSwitch()
			waitHeld(t, l, newVersion, "convert")
			c := switchCalls(t, l)
			if err := syscall.Kill(c[len(c)-1].PID, syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			h.waitWaiters(2, "the command's limit and the wait for the keeper's own stop")
			if stop {
				h.stop()
				if j := readJournal(t, l); j.Ended() || j.Stage != switching.StageConvert {
					t.Errorf("the journal after the stop: %+v", j)
				}
				return
			}
			h.clk.Advance(switchStopWait)
			h.hello()
			checkResult(t, l, switching.OutcomeReturned, switching.StageConvert, switching.CodeCutOff, "signal: terminated: still working")
			checkData(t, l, want)
		})
	}
}

// A process that a command left behind with its output open does not hold the
// switch up.
//
//gate:slow the wait for the output of a command that has ended is real time
func TestACommandThatLeavesItsOutputOpenIsNotWaitedFor(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	tell(t, l, newVersion, "convert", "leave-behind")
	h, calls := switchKeeper(t, l, nil)
	h.hello()
	writeJournal(t, l, switching.StageConvert, nil)
	h.mustSwitch()
	other := heldPID(t, l, newVersion, "convert")
	defer func() { _ = syscall.Kill(other, syscall.SIGKILL) }()
	h.handedOn(calls)
	if _, err := sysProcs.Get(other); err != nil {
		t.Errorf("the process left behind has ended: %v", err)
	}
}

// slowKills is the process table in which the end of a group takes a while.
type slowKills struct{ proc.Proc }

func (s slowKills) KillGroup(pgid int, sig syscall.Signal) error {
	pause(200 * time.Millisecond)
	return s.Proc.KillGroup(pgid, sig)
}

// The keeper has not ended before the command of its switch has.
func TestAStoppingKeeperWaitsForTheCommandsEnd(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	tell(t, l, newVersion, "convert", "live-on")
	h := startHarnessWith(t, l, func(c *Config) {
		c.Version, c.WardenExe, c.Procs = oldVersion, l.NestboxExe(oldVersion), slowKills{sysProcs}
	})
	h.hello()
	writeJournal(t, l, switching.StageConvert, nil)
	h.mustSwitch()
	waitHeld(t, l, newVersion, "convert")
	h.cancel()
	if err := h.runReturned(); err != nil {
		t.Errorf("Run at a stop: %v", err)
	}
	if _, err := sysProcs.Get(switchCalls(t, l)[0].PID); err == nil {
		t.Error("the command still runs after the keeper")
	}
}

// The loop may take the end of a stopped switch before it sees the stop
// itself; the stop does not wait for that end a second time.
func TestAStopAfterTheEndOfTheSwitchWasTakenGoesOn(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	k := newKeeper(Config{Layout: l, Version: oldVersion})
	k.sw = &switchRun{to: newVersion, j: writeJournal(t, l, switching.StageBackup, nil)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	k.switchStep(ctx)
	end := <-k.switchDone()
	_, _ = k.onSwitchEnd(ctx, end)
	stopped := make(chan struct{})
	go func() { k.stopSwitch(); close(stopped) }()
	select {
	case <-stopped:
	case <-within(5 * time.Second):
		t.Fatalf("the stop waits for ever after the end %v was taken", end)
	}
}

// A stop while the services end for the hand-over wins: nothing is executed,
// and the journal stays for the next keeper.
func TestAStopDuringTheHandOverWins(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	h, calls := switchKeeper(t, l, nil)
	h.hello()
	asked, end := filepath.Join(l.Home, "asked"), filepath.Join(l.Home, "end")
	ready := filepath.Join(l.Home, "ready")
	h.startAll("1", shSpec("a", "trap 'echo x > "+asked+"' INT; echo x > "+ready+"; while [ ! -e "+end+" ]; do sleep 0.02; done"))
	waitLaunches(t, ready, 1)
	writeJournal(t, l, switching.StageKeeper, func(j *switching.Journal) {
		j.Caller, j.Kind, j.Set = switching.CallerInstall, switching.KindRolling, ""
	})
	h.mustSwitch()
	waitLaunches(t, asked, 1)
	h.cancel()
	mustPut(t, end, "")
	if err := h.runReturned(); err != nil {
		t.Errorf("Run at a stop: %v", err)
	}
	bin, _ := os.Readlink(l.Bin())
	if j := readJournal(t, l); len(calls) != 0 || j.Ended() || j.Stage != switching.StageKeeper || bin != l.NestboxExe(oldVersion) {
		t.Errorf("after the stop: %d execs, bin/nestbox at %s, journal %+v", len(calls), bin, j)
	}
}

// Data that cannot be put back whole: no warden starts on it and no result is
// written until a later try, after the restart delays, has done it.
func TestDataThatCannotBePutBackIsTriedAgainBeforeAWardenStarts(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	tell(t, l, newVersion, "convert", "wedge")
	want := dataNow(t, l)
	h, _ := switchKeeper(t, l, nil)
	h.hello()
	a := h.startAll("1", shSpec("a", sleepy))[0]
	writeJournal(t, l, switching.StageBackup, nil)
	h.mustSwitch()
	h.waitRecord("keeper.switch.back", attrs("delay", "10s"))
	h.waitWaiters(1, "the next try")
	if j := readJournal(t, l); j.Ended() || j.Stage != switching.StageConvert {
		t.Errorf("the journal while the data is half back: %+v", j)
	}
	if st := readState(t, l); st.Warden != nil {
		t.Errorf("a warden runs on data that is half back: %+v", st.Warden)
	}
	mustAlive(t, "while the data is put back", a)
	if err := os.RemoveAll(l.HostSettings()); err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(10 * time.Second)
	h.hello()
	checkResult(t, l, switching.OutcomeReturned, switching.StageConvert, switching.CodeConvertFailed, "it broke")
	checkData(t, l, want)
}

// A set put back by an install takes the place of the copy and the conversion:
// no command runs.
func TestASwitchThatPutsASetBackRunsNoCommand(t *testing.T) {
	t.Parallel()
	l := switchLayout(t)
	want := dataNow(t, l)
	if err := standInBackup(l, sampleFile(t, switching.ListName)); err != nil {
		t.Fatal(err)
	}
	if err := standInConvert(l, oldVersion); err != nil {
		t.Fatal(err)
	}
	h, calls := switchKeeper(t, l, nil)
	h.hello()
	writeJournal(t, l, switching.StageBackup, func(j *switching.Journal) {
		j.Caller, j.Kind, j.OnFailure = switching.CallerInstall, switching.KindRestore, switching.OnFailureReport
	})
	h.mustSwitch()
	cl := h.handedOn(calls)
	if c := switchCalls(t, l); len(c) != 0 || cl.journal.Stage != switching.StageKeeper {
		t.Errorf("%d commands ran; the journal at the exec: %+v", len(c), cl.journal)
	}
	checkData(t, l, want)
}
