package keeper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

// converted makes the data as `convert` leaves it, with its set beside it.
func converted(t *testing.T, l layout.Layout) {
	t.Helper()
	if err := saveSet(l, aSwitch(nil), true); err != nil {
		t.Fatal(err)
	}
	if err := convertData(l, switchTo, true); err != nil {
		t.Fatal(err)
	}
}

func dataConverted() map[string]string {
	return map[string]string{"state/nestbox.db": "old db, " + switchTo, "config/host.toml": "host of " + switchTo, "config/rules.toml": "rules of " + switchTo}
}

// handedOver is the journal as the hand-over within one process leaves it.
func handedOver(j *switchlog.Journal) { j.Stage, j.Driver = switchlog.StageKeeper, ownDriver() }

// The new version's keeper takes the switch over from the keeper of 0.4.1 by
// the two files that one leaves: the journal both versions keep a sample of, and
// its state in the form of that version. It starts its own warden, which counts
// as on trial until the first service is online; then the links move, the result
// is written, and what earlier conversions left goes.
func TestTheNewVersionTakesOverFromAnOlderKeeper(t *testing.T) {
	t.Parallel()
	const to, set = "0.5.0", "set-20270302T141007Z-0.4.1"
	l := switchHost(t)
	exe := placeWarden(t, l, to).exe
	journal, err := os.ReadFile(filepath.Join("..", "switchlog", "testdata", "switch.json"))
	if err != nil {
		t.Fatal(err)
	}
	older := []byte(olderState)
	if err := errors.Join(putFile(l.SwitchJournal(), string(journal)), putFile(l.KeeperState(), olderState),
		putFile(filepath.Join(l.OlderServiceFiles(), "web", "settings.json"), "{}"),
		putFile(filepath.Join(l.BackupSet(set), "manifest.json"), `{"schema": 1, "id": "`+set+`", "files": []}`),
		putFile(filepath.Join(l.BackupSet("set-20260101T000000Z-0.4.0"), "manifest.json"), `{"schema": 1}`)); err != nil {
		t.Fatal(err)
	}
	// Its own file from an earlier time counts for nothing.
	writeState(t, l, statefile.State{Desired: statefile.Desired{Disabled: []ipc.Service{ipc.Folder("stale")}}})

	h, _ := switchKeeper(t, l, to, exe)
	m := h.keeperHello()
	if m.Version != to || m.KnownGoodWarden != "0.4.1" || len(m.Specs) != 1 || m.Specs[0].Name != "web" {
		t.Fatalf("the keeper's hello: %+v", m)
	}
	st := readState(t, l)
	if !slices.Equal(st.Desired.Disabled, []ipc.Service{ipc.Folder("api")}) || st.Desired.Holds[0].Name != "docs" || len(st.PendingRecords) != 1 {
		t.Errorf("the state taken over: %+v", st)
	}
	j := readJournal(t, l)
	if j.Stage != switchlog.StageStart || !reflect.DeepEqual(j.Driver, ownDriver()) || j.Trial.Attempts != 1 || len(j.Extensions) != 1 || j.AskedBy == nil {
		t.Errorf("the journal at the start: %+v", j)
	}

	// Before its hello, and by a hello of another version, the warden is not
	// trusted.
	if r := h.request(ipc.Message{Type: ipc.TypeSetState, ID: "early"}); r.OK {
		t.Error("a warden without a hello was obeyed")
	}
	h.sayHello("warden", "0.4.1")
	h.waitRecord("switch.hello", func(r record) bool { return r.Code == "hello_not_counted" })
	h.sayHello("warden", to)
	h.waitMsg(ipc.TypePendingRecords)
	if s := h.waitSwitchState(switchlog.StageStart, false); s.To != to || s.Attempts != 1 {
		t.Errorf("the warden was told %+v", s)
	}
	h.healthKnownGood("h1", "0.4.1")
	if resolved(t, l.Bin()) != ownExe(t) || readJournal(t, l).Result != nil {
		t.Error("the switch ended before the first service was online")
	}
	yes := true
	if r := h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{Folder: "web", OK: true, ClaudeOK: &yes}}); !r.OK {
		t.Fatalf("switch_canary: %+v", r)
	}
	h.waitSwitchState(switchlog.StageDone, false)
	if s := h.waitSwitchState(switchlog.StageDone, true); s.Result.Outcome != switchlog.OutcomeDone || s.Result.Code != "" {
		t.Errorf("the result told: %+v", s.Result)
	}
	j = h.waitResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	if j.Canary == nil || j.Canary.Folder != "web" || !*j.Canary.ClaudeOK {
		t.Errorf("the canary in the journal: %+v", j.Canary)
	}
	if got, _ := os.Readlink(l.Bin()); got != exe {
		t.Errorf("bin/nestbox names %s", got)
	}
	setThere(t, l, set, true)
	setThere(t, l, "set-20260101T000000Z-0.4.0", false)
	if _, err := os.Stat(filepath.Join(l.OlderServiceFiles(), "web", "settings.json")); err != nil {
		t.Errorf("the file that the service of a version gone back to uses: %v", err)
	}
	if got, _ := os.ReadFile(l.KeeperState()); !bytes.Equal(got, older) {
		t.Errorf("the older version's state file is now\n%s", got)
	}
	h.healthKnownGood("h2", to)
	if r := h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c2", Canary: &ipc.SwitchCanary{OK: true}}); r.OK {
		t.Error("a second canary was taken")
	}
}

// Each way in which the start check of an update fails: everything stops, the
// data is put back, the result is written, and the process goes back to the
// keeper that bin/nestbox names.
func TestAnUpdateWhoseStartFailsGoesBack(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		fail   func(h *harness)
		detail string
	}{
		"no hello": {func(h *harness) { h.passWait(wardenHelloTimeout) }, "the warden said no hello within 1m0s"},
		"it ended": {func(h *harness) { h.endWarden() }, "the warden ended before its hello: exit status 0"},
		"no canary": {func(h *harness) {
			h.helloTo()
			h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h"})
			h.clk.Advance(switchCanaryWithin)
		}, "the warden did not say within 10m0s how the first service did"},
		"it ended after its hello": {func(h *harness) { h.helloTo(); h.endWarden() },
			"the warden ended before the first service was online: exit status 0"},
		"the canary": {func(h *harness) {
			h.helloTo()
			up := filepath.Join(h.layout.Home, "web-up") // once its trap is set: a shell can pass over a SIGINT before
			h.send(ipc.Message{Type: ipc.TypeSetState, ID: "s", Specs: []ipc.LaunchSpec{shSpec("web", launchLog(up, "up"))}})
			waitLaunches(h.t, up, 1)
			h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{Folder: "web", Reason: "never\nregistered"}})
		}, "the service of web did not come online: never registered"},
		"the canary, for the Claude Code": {func(h *harness) {
			h.helloTo()
			no := false
			h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{Folder: "web", ClaudeOK: &no, Reason: "no_hook_signal"}})
		}, "the service of web does not work with the new Claude Code: no_hook_signal"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := switchHost(t)
			converted(t, l)
			writeJournal(t, l, aSwitch(handedOver))
			h, execs := nextKeeper(t, l)
			h.keeperHello()
			tc.fail(h)
			c := h.waitExec(execs, ownExe(t))
			if r := c.journal.Result; r == nil || r.Outcome != switchlog.OutcomeReturned || r.Stage != switchlog.StageStart ||
				r.Code != switchlog.CodeStartFailed || r.Detail != tc.detail {
				t.Errorf("the result: %+v", r)
			}
			if f := c.journal.Trial.Failures; len(f) != 1 || f[0].Detail != tc.detail {
				t.Errorf("the failures: %+v", f)
			}
			if c.state.Warden != nil || len(c.state.Services) != 0 {
				t.Errorf("the state: %+v", c.state)
			}
			wantData(t, l, dataBefore)
			setThere(t, l, setName, false)
		})
	}
}

// A service that had to be killed takes nothing from the end of the warden,
// which is stopped after the services: it is told to end, and waited for,
// before the data is put back and the process handed on.
func TestAWayBackEndsTheWardenAfterAServiceThatHadToBeKilled(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	converted(t, l)
	writeJournal(t, l, aSwitch(handedOver))
	mark := filepath.Join(l.Home, "warden-term")
	h, execs := nextKeeper(t, l, func(c *Config) {
		c.WardenEnv = append(c.WardenEnv, "NESTBOX_HELPER_TERM_MARK="+mark) // only SIGTERM ends it
		c.Procs = slowKill{proc.System(), clock.Real()}                     // the grace of the warden begins later than that of the services
	})
	h.keeperHello()
	h.helloTo()
	stubborn, deaf := stubbornSpec(l, "web")
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "s", Specs: []ipc.LaunchSpec{stubborn}})
	web := h.waitState("web", ipc.StateRunning)
	eventually(t, "the trap", deaf)
	h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{Folder: "web", Reason: "never registered"}})
	eventually(t, "the end of the grace", func() bool {
		if len(h.findRecords("keeper.stop", func(r record) bool { return r.Code == "shutdown_grace_passed" })) > 0 {
			return true
		}
		h.clk.Advance(keeperShutdownGrace)
		return false
	})
	c := h.waitExec(execs, ownExe(t))
	if _, err := os.Stat(mark); err != nil {
		t.Errorf("the warden was not told to end: %v; log:\n%s", err, h.logText())
	}
	if len(h.findRecords("warden.exit", nil)) == 0 {
		t.Error("the warden was not waited for")
	}
	if alive(web) || c.state.Warden != nil || len(c.state.Services) != 0 {
		t.Errorf("left at the hand-over: the service %v, %+v", alive(web), c.state)
	}
	wantData(t, l, dataBefore)
}

// While the set cannot be put back whole no warden starts and no result is
// written. The process goes back to the version before all the same, whose
// keeper starts the services from the state stored before the switch, and goes
// on trying; the result has the reason the new version was left for.
func TestAWayBackThatIsHeldUp(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	converted(t, l)
	if err := errors.Join(os.Remove(l.HostSettings()), putFile(filepath.Join(l.HostSettings(), "in the way"), "")); err != nil {
		t.Fatal(err)
	}
	writeState(t, l, statefile.State{Desired: statefile.Desired{Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}}})
	writeJournal(t, l, aSwitch(handedOver))
	h, execs := nextKeeper(t, l)
	h.keeperHello()
	h.helloTo()
	if r := h.request(ipc.Message{Type: ipc.TypeSetState, ID: "s", Specs: []ipc.LaunchSpec{shSpec("new", sleepy)}}); !r.OK {
		t.Fatal(r.Error)
	}
	h.endWarden()
	c := h.waitExec(execs, ownExe(t))
	if c.journal.Result != nil || c.journal.Trial == nil || len(c.journal.Trial.Failures) != 1 {
		t.Fatalf("the journal at the way back: %+v, %+v", c.journal, c.journal.Trial)
	}
	if sp := c.state.Desired.Specs; len(sp) != 1 || sp[0].Name != "a" {
		t.Errorf("the state at the way back: %+v", sp)
	}

	h, _ = switchKeeper(t, l, harnessVersion, "")
	h.waitRecords("switch.put_back", 2) // tried at once, and after a wait
	h.waitWaiters(2, "the next try and the desired state")
	h.clk.Advance(keeperWardenWait)
	h.waitRecord("service.start", nil)
	h.noWarden("with the set half put back")
	if readJournal(t, l).Result != nil {
		t.Error("a result was written with the set half put back")
	}
	if err := os.RemoveAll(l.HostSettings()); err != nil {
		t.Fatal(err)
	}
	h.untilResult()
	j := h.waitResult(switchlog.OutcomeReturned, switchlog.StageStart, switchlog.CodeStartFailed)
	if !strings.Contains(j.Result.Detail, "the warden ended before the first service was online") {
		t.Errorf("the reason: %+v", j.Result)
	}
	h.hello()
	if a := h.waitState("a", ipc.StateRunning); a.Restarts != 0 {
		t.Errorf("the service was started again: %+v", a)
	}
	wantData(t, l, dataBefore)
}

// A backup set on a volume that is away is not one that was put back: the switch has
// no end and no warden starts before the volume is there again, while the services
// run.
func TestAWayBackWithoutTheVolumeOfTheSet(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{switchlog.StageConvert, switchlog.StageStart} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			l := switchHost(t)
			volume := filepath.Join(l.Home, "volume")
			if err := errors.Join(os.MkdirAll(filepath.Join(volume, "backups"), 0o700), os.MkdirAll(filepath.Dir(l.DBBackups()), 0o700),
				os.Symlink(filepath.Join(volume, "backups"), l.DBBackups())); err != nil {
				t.Fatal(err)
			}
			converted(t, l)
			writeState(t, l, statefile.State{Desired: statefile.Desired{Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}}})
			gone := func(there bool) {
				t.Helper()
				from, to := volume, volume+".away"
				if there {
					from, to = to, from
				}
				if err := os.Rename(from, to); err != nil {
					t.Fatal(err)
				}
			}
			if stage == switchlog.StageStart { // it goes away under the new version's keeper
				writeJournal(t, l, aSwitch(handedOver))
				h, execs := nextKeeper(t, l)
				h.keeperHello()
				h.helloTo()
				gone(false)
				h.endWarden()
				if c := h.waitExec(execs, ownExe(t)); c.journal.Result != nil {
					t.Fatalf("a result without the volume: %+v", c.journal.Result)
				}
			} else {
				writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { j.Stage, j.Driver = stage, goneDriver() }))
				gone(false)
			}
			h, _ := switchKeeper(t, l, harnessVersion, "")
			h.waitRecords("switch.put_back", 2) // tried at once, and after a wait
			h.waitWaiters(2, "the next try and the desired state")
			h.clk.Advance(keeperWardenWait)
			h.waitRecord("service.start", nil)
			h.noWarden("without the volume of the set")
			if r := readJournal(t, l).Result; r != nil {
				t.Errorf("a result was written without the volume: %+v", r)
			}
			wantData(t, l, dataConverted())
			gone(true)
			h.untilResult()
			if r := readJournal(t, l).Result; r.Outcome != switchlog.OutcomeReturned || r.Stage != stage {
				t.Errorf("the result: %+v", r)
			}
			h.hello()
			wantData(t, l, dataBefore)
			setThere(t, l, setName, false)
		})
	}
}

// untilResult lets one wait of the keeper after the other pass until the journal has a
// result. While the keeper works and has set none the time stands still.
func (h *harness) untilResult() {
	h.t.Helper()
	eventually(h.t, "the end of the switch", func() bool {
		if next, ok := h.clk.Next(); ok {
			h.clk.AdvanceTo(next)
		}
		j, _ := switchlog.Read(h.layout.SwitchJournal())
		return j != nil && j.Result != nil
	})
}

// However long the data is worked on when a keeper starts, the services start
// after the usual wait, without a warden. A lock that is held for long is told
// in the log.
func TestTheServicesDoNotWaitForTheData(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		journal func(*switchlog.Journal)
		locked  bool
	}{
		"a conversion that was cut off": {func(j *switchlog.Journal) { j.Stage, j.Driver = switchlog.StageConvert, goneDriver() }, true},
		"a way back that was cut off": {func(j *switchlog.Journal) {
			byInstall(j)
			j.Kind, j.Stage, j.Driver = switchlog.KindRestore, switchlog.StageConvert, goneDriver()
		}, true},
		"a conversion that was handed on": {func(j *switchlog.Journal) {}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := switchHost(t)
			writeState(t, l, statefile.State{Desired: statefile.Desired{Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}}})
			release := func() {}
			if tc.locked {
				halfConverted(t, l, false)
				var err error
				if release, err = fsx.TryLock(l.SwitchLock()); err != nil {
					t.Fatal(err)
				}
			} else {
				tellStandIn(t, l, switchTo, "backup hang")
			}
			defer release()
			writeJournal(t, l, aSwitch(tc.journal))
			h, execs := switchKeeper(t, l, harnessVersion, "")
			if tc.locked {
				h.waitWaiters(3, "the lock, the word on it, the desired state")
				h.clk.Advance(switchLockTold)
				h.waitRecord("switch.lock", nil)
			} else {
				eventually(t, "the copy", func() bool { _, err := os.Stat(filepath.Join(l.Home, "hangs")); return err == nil })
				h.waitWaiters(2, "the copy's limit and the desired state")
			}
			h.clk.Advance(keeperWardenWait)
			h.waitRecord("service.start", nil)
			h.noWarden("while the data is worked on")
			if !tc.locked {
				return
			}
			if j := readJournal(t, l); j.Result != nil || resolved(t, l.Bin()) != ownExe(t) {
				t.Errorf("something went on without the lock: %+v", j)
			}
			release()
			if name == "a way back that was cut off" {
				eventually(t, "the hand-over", func() bool { h.clk.Advance(10 * time.Millisecond); return len(execs) > 0 })
				h.waitExec(execs, l.NestboxExe(switchTo))
			} else {
				h.untilResult()
			}
			wantData(t, l, dataBefore)
		})
	}
}

// helloTo greets as the new version's warden and waits until it counts.
func (h *harness) helloTo() {
	h.t.Helper()
	h.sayHello("warden", switchTo)
	h.waitSwitchState(switchlog.StageStart, false)
	h.waitWaiters(3, "the keeper's waits") // the canary, the watch on health, the warden's desired state
}

// A failed start of an install puts nothing back: the result says so, and the
// new version goes on starting its warden after the restart delays.
func TestAnInstallWhoseStartFailsStays(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	converted(t, l)
	repoint(t, l.Bin(), l.NestboxExe(switchTo))
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { byInstall(j); handedOver(j) }))
	h, _ := nextKeeper(t, l)
	h.keeperHello()
	h.endWarden()
	h.waitResult(switchlog.OutcomeFailed, switchlog.StageStart, switchlog.CodeStartFailed)
	wantData(t, l, dataConverted())
	setThere(t, l, setName, true)
	h.keeperHello() // at once
	h.endWarden()
	h.waitRecord("warden.restart", nil)
	h.passWait(h.retry(1))
	h.keeperHello()
	h.sayHello("warden", switchTo)
	if s := h.waitSwitchState(switchlog.StageStart, true); s.Result.Outcome != switchlog.OutcomeFailed {
		t.Errorf("the warden that came up at last was told %+v", s.Result)
	}
}

// The start check of an install ends with the warden's hello. Cut off in it,
// the new version's keeper goes on with it by its own state: that of the older
// version counts only at the hand-over.
func TestAnInstallCutOffInItsStart(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	converted(t, l)
	if err := putFile(l.KeeperState(), olderState); err != nil {
		t.Fatal(err)
	}
	writeState(t, l, statefile.State{Desired: statefile.Desired{Disabled: []ipc.Service{ipc.Folder("mine")}}})
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) {
		byInstall(j)
		j.From, j.Stage, j.Driver, j.Trial = "0.4.1", switchlog.StageStart, goneDriver(), &switchlog.Trial{Attempts: 1}
	}))
	h, _ := nextKeeper(t, l)
	h.keeperHello()
	if st := readState(t, l); !slices.Equal(st.Desired.Disabled, []ipc.Service{ipc.Folder("mine")}) {
		t.Errorf("the state: %+v", st.Desired)
	}
	h.sayHello("warden", switchTo)
	h.waitResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	wantData(t, l, dataConverted())
	setThere(t, l, setName, true)
}

// A warden that asks for its own end inside the start check starts again; the
// check goes on from its beginning.
func TestAWardenThatAsksForItsEndInTheStartCheck(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { j.Kind = switchlog.KindRolling; handedOver(j) }))
	h, _ := nextKeeper(t, l)
	h.keeperHello()
	h.helloTo()
	h.request(ipc.Message{Type: ipc.TypeWardenEnding, ID: "e"})
	h.endWarden()
	h.keeperHello()
	if r := h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{OK: true}}); r.OK {
		t.Error("the canary counted before the new hello")
	}
	h.sayHello("warden", switchTo)
	if r := h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{OK: true, Reason: "none to judge"}}); !r.OK {
		t.Errorf("a canary with no folder: %+v", r)
	}
	h.waitResult(switchlog.OutcomeDone, switchlog.StageDone, "")
}

// An automatic update tries its start again before it goes back; and a keeper
// that answers no health in the check is ended by a watch of its own.
func TestTheAttemptsOfAnAutomaticUpdate(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) {
		j.Caller, j.Kind = switchlog.CallerAutomatic, switchlog.KindRolling
		handedOver(j)
	}))
	for n := 1; n <= trialFailLimit; n++ {
		found := findSwitch(t, l, switchTo)
		if found.usual || found.exec == nil {
			t.Fatalf("attempt %d: %+v", n, found)
		}
		j := readJournal(t, l)
		if n < trialFailLimit {
			if found.exec.argv[0] != found.own || j.Result != nil || j.Trial.Attempts != n+1 || len(j.Trial.Failures) != n {
				t.Fatalf("after attempt %d: %q, %+v, %+v", n, found.exec.argv, j, j.Trial)
			}
			continue
		}
		if found.exec.argv[0] != ownExe(t) || j.Result == nil || j.Result.Code != switchlog.CodeStartFailed {
			t.Fatalf("after the last attempt: %q, %+v", found.exec.argv, j)
		}
	}
}

// The attempt that the version before counted as it handed the process on is not
// counted again by the new one. What converts has one, whoever began it.
func TestAnAttemptIsCountedOnce(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	converted(t, l)
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) {
		handedOver(j)
		j.Caller, j.Trial = switchlog.CallerAutomatic, &switchlog.Trial{Attempts: 1}
	}))
	found := findSwitch(t, l, switchTo) // its warden cannot be started
	j := readJournal(t, l)
	if j.Trial.Attempts != 1 || len(j.Trial.Failures) != 1 || j.Result == nil || j.Result.Code != switchlog.CodeStartFailed || found.exec.argv[0] != ownExe(t) {
		t.Errorf("the journal: %+v, %+v", j, j.Trial)
	}
	wantData(t, l, dataBefore)
}

// wasCutOff are n attempts, each cut off, of which the last is not noted yet.
func wasCutOff(n int) *switchlog.Trial {
	t := &switchlog.Trial{Attempts: n}
	for range n - 1 {
		t.Failures = append(t.Failures, switchlog.Failure{Stage: switchlog.StageStart, Code: switchlog.CodeCutOff, Detail: "x"})
	}
	return t
}

// An install whose start was cut off again and again: after the limit that is
// its result, and the keeper goes on as after any start.
func TestAnInstallCutOffInItsStartAgainAndAgain(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	converted(t, l)
	journal := func(n int) {
		writeJournal(t, l, aSwitch(func(j *switchlog.Journal) {
			byInstall(j)
			j.Stage, j.Driver, j.Trial = switchlog.StageStart, goneDriver(), wasCutOff(n)
		}))
	}
	journal(trialFailLimit - 1)
	h, _ := nextKeeper(t, l)
	h.keeperHello()
	if j := readJournal(t, l); j.Result != nil || j.Trial.Attempts != trialFailLimit || j.Stage != switchlog.StageStart {
		t.Errorf("before the limit: %+v, %+v", j, j.Trial)
	}
	h.stop()
	journal(trialFailLimit)
	h, _ = nextKeeper(t, l)
	h.keeperHello()
	h.waitResult(switchlog.OutcomeFailed, switchlog.StageStart, switchlog.CodeStartFailed)
	h.sayHello("warden", switchTo)
	h.waitSwitchState(switchlog.StageStart, true)
	wantData(t, l, dataConverted())
}

// With real processes: a new version whose keeper ends before it can write
// anything is not started without end. The system service manager starts the
// version before each time; that one gives an automatic update up after its
// attempts.
//
//gate:slow runs real keeper processes one after another
func TestANewVersionThatEndsAtOnceIsGivenUp(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	if err := os.Remove(l.Bin()); err != nil { // the harness makes it
		t.Fatal(err)
	}
	fw := fakeWarden{mode: filepath.Join(l.NestboxDir(switchTo), "mode"), launches: filepath.Join(l.NestboxDir(switchTo), "launches")}
	fw.setMode(t, "exit")
	h, svc := startChildHarness(t, l)
	h.hello()
	h.mustSwitch(aSwitch(func(j *switchlog.Journal) {
		j.Caller, j.Kind, j.Stage = switchlog.CallerAutomatic, switchlog.KindRolling, switchlog.StageKeeper
	}))
	for range 2 * trialFailLimit {
		if err := svc.waitExit(); exitCode(err) != 7 {
			t.Fatalf("the keeper ended with %v", err)
		}
		if fw.starts(t) >= trialFailLimit {
			break
		}
		svc.start()
	}
	svc.start()
	h.hello()
	h.waitResult(switchlog.OutcomeReturned, switchlog.StageKeeper, switchlog.CodeCutOff)
	if n := fw.starts(t); n != trialFailLimit {
		t.Errorf("the new version was started %d times", n)
	}
}

func TestANewKeeperThatAnswersNoHealthInItsStartCheck(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	writeJournal(t, l, aSwitch(handedOver))
	exits := make(chan int, 1)
	h, _ := nextKeeper(t, l, func(c *Config) { c.Exit = func(code int) { exits <- code } })
	h.keeperHello()
	h.helloTo()
	h.clk.Advance(newKeeperHealthWithin)
	select {
	case code := <-exits:
		if code != 1 {
			t.Errorf("exit %d", code)
		}
	case <-within(patience):
		t.Fatal("the keeper did not exit")
	}
	// That is no cut: the version failed, and is not tried once more.
	if f := readJournal(t, l).Trial.Failures; len(f) != 1 || f[0].Code != switchlog.CodeStartFailed || !strings.Contains(f[0].Detail, "no health within 5m") {
		t.Errorf("the failures: %+v", f)
	}
}

// A failure is known to the keeper that starts next, whatever comes between: the host goes
// down while the services end for the way back.
func TestAFailureIsWrittenDownAtOnce(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{switchlog.StageWarden, switchlog.StageStart} {
		l := switchHost(t)
		k, _, _ := driving(t, l, harnessVersion, aSwitch(func(j *switchlog.Journal) {
			j.Kind, j.Stage, j.Trial = switchlog.KindRolling, stage, &switchlog.Trial{Attempts: 1}
		}))
		k.wardenExit = make(chan error) // one runs, so nothing follows before it has ended
		k.switchFailed(logx.Code(errors.New("x"), switchlog.CodeStartFailed))
		if j := readJournal(t, l); j.Result != nil || len(j.Trial.Failures) != 1 || j.Trial.Failures[0].Code != switchlog.CodeStartFailed {
			t.Errorf("%s: %+v, %+v", stage, j, j.Trial)
		}
	}
}

// What a keeper of the version before does with a switch it finds at its start.
func TestAKeeperOfTheVersionBeforeFindsASwitch(t *testing.T) {
	t.Parallel()
	at := func(stage string, d func() *switchlog.Driver) func(*switchlog.Journal) {
		return func(j *switchlog.Journal) { j.Stage, j.Driver = stage, d() }
	}
	nobody := func() *switchlog.Driver { return nil }
	rolling := func(next func(*switchlog.Journal)) func(*switchlog.Journal) {
		return func(j *switchlog.Journal) { next(j); j.Kind = switchlog.KindRolling }
	}
	automatic := func(next func(*switchlog.Journal)) func(*switchlog.Journal) {
		return func(j *switchlog.Journal) {
			next(j)
			j.Caller, j.Kind = switchlog.CallerAutomatic, switchlog.KindRolling
		}
	}
	// attempts is n attempts, of which the last ones, failed in all, are known
	// to have ended for a reason.
	attempts := func(n, failed int, next func(*switchlog.Journal)) func(*switchlog.Journal) {
		return func(j *switchlog.Journal) {
			next(j)
			j.Trial = &switchlog.Trial{Attempts: n}
			for range failed {
				j.Trial.Failures = append(j.Trial.Failures, switchlog.Failure{Stage: switchlog.StageKeeper, Code: switchlog.CodeStartFailed, Detail: "exec format error"})
			}
		}
	}
	cuts := func(n int, next func(*switchlog.Journal)) func(*switchlog.Journal) {
		return func(j *switchlog.Journal) { next(j); j.Trial = wasCutOff(n) }
	}
	none := func(*testing.T, layout.Layout) {}
	for name, tc := range map[string]struct {
		journal func(*switchlog.Journal)
		disk    func(*testing.T, layout.Layout)
		// The process is handed on to the other version (true), or this one
		// starts as usual, with the journal left alone ("") or ended.
		handsOn     bool
		ended, code string
		data        map[string]string
		bad         bool
	}{
		"cut off in its check":  {journal: at(switchlog.StageCheck, goneDriver), disk: none},
		"of Claude Code":        {journal: func(j *switchlog.Journal) { j.Kind, j.Stage = switchlog.KindClaude, "rollout" }, disk: none},
		"that has ended":        {journal: func(j *switchlog.Journal) { j.End(switchlog.OutcomeFailed, switchlog.CodeNoSpace, "", time.Unix(0, 0)) }, disk: none},
		"cut off in the backup": {journal: at(switchlog.StageBackup, goneDriver), ended: switchlog.OutcomeReturned, code: switchlog.CodeCutOff, disk: unfinishedSet},
		"cut off in the conversion": {journal: at(switchlog.StageConvert, goneDriver), ended: switchlog.OutcomeReturned, code: switchlog.CodeCutOff,
			disk: func(t *testing.T, l layout.Layout) { halfConverted(t, l, false) }},
		"cut off while it was put back": {journal: at(switchlog.StageConvert, goneDriver), ended: switchlog.OutcomeReturned, code: switchlog.CodeCutOff,
			disk: func(t *testing.T, l layout.Layout) { halfConverted(t, l, true) }},
		"cut off once it was put back":  {journal: at(switchlog.StageStart, ownDriver), ended: switchlog.OutcomeReturned, code: switchlog.CodeCutOff, disk: none},
		"cut off at the hand-over":      {journal: at(switchlog.StageKeeper, goneDriver), ended: switchlog.OutcomeReturned, code: switchlog.CodeCutOff, disk: converted},
		"cut off in the start":          {journal: at(switchlog.StageStart, goneDriver), ended: switchlog.OutcomeReturned, code: switchlog.CodeCutOff, disk: converted},
		"at a stage of a later version": {journal: at("polish", goneDriver), ended: switchlog.OutcomeReturned, code: switchlog.CodeCutOff, disk: converted},
		"handed on":                     {journal: at(switchlog.StageBackup, nobody), handsOn: true, disk: none, data: dataConverted()},
		"handed on at its conversion": {journal: at(switchlog.StageConvert, nobody), handsOn: true, data: dataConverted(), disk: func(t *testing.T, l layout.Layout) {
			if err := saveSet(l, aSwitch(nil), true); err != nil {
				t.Fatal(err)
			}
		}},
		"handed on at a stage of a later version": {journal: at("polish", nobody), ended: switchlog.OutcomeReturned, code: switchlog.CodeCutOff, disk: converted},
		"of a later kind": {journal: func(j *switchlog.Journal) { at(switchlog.StageKeeper, goneDriver)(j); j.Kind = "sideways" }, ended: switchlog.OutcomeReturned,
			code: switchlog.CodeCutOff, disk: converted},
		"without a conversion, cut off for the last time on trial as the warden": {journal: rolling(cuts(2, at(switchlog.StageWarden, goneDriver))), disk: none,
			ended: switchlog.OutcomeReturned, code: switchlog.CodeCutOff},
		"of an automatic update, after the last start of the warden": {journal: automatic(attempts(trialFailLimit, trialFailLimit, at(switchlog.StageWarden, goneDriver))),
			disk: none, ended: switchlog.OutcomeReturned, code: switchlog.CodeStartFailed, bad: true},
		"without a conversion, while the services restart": {journal: rolling(at(switchlog.StageServices, goneDriver)), handsOn: true, disk: none},
		"handed on, and its conversion fails": {journal: at(switchlog.StageBackup, nobody), ended: switchlog.OutcomeReturned, code: switchlog.CodeConvertFailed,
			disk: func(t *testing.T, l layout.Layout) { tellStandIn(t, l, switchTo, "convert fail x") }, bad: true},
		"without a conversion, while the services stopped": {journal: rolling(at(switchlog.StageKeeper, goneDriver)), handsOn: true, disk: none},
		"without a conversion, in its start":               {journal: rolling(cuts(1, at(switchlog.StageStart, goneDriver))), handsOn: true, disk: none},
		"without a conversion, before its start":           {journal: rolling(cuts(1, at(switchlog.StageKeeper, goneDriver))), handsOn: true, disk: none},
		"without a conversion, in its start for the last time": {journal: rolling(cuts(2, at(switchlog.StageStart, goneDriver))), disk: none,
			ended: switchlog.OutcomeReturned, code: switchlog.CodeCutOff},
		"without a conversion, not handed over": {journal: rolling(attempts(1, 1, at(switchlog.StageKeeper, goneDriver))), disk: none,
			ended: switchlog.OutcomeReturned, code: switchlog.CodeStartFailed, bad: true},
		"of an automatic update, in its first start": {journal: automatic(attempts(1, 0, at(switchlog.StageStart, goneDriver))), handsOn: true, disk: none},
		"of an automatic update, in its last start": {journal: automatic(cuts(trialFailLimit, at(switchlog.StageStart, goneDriver))), disk: none,
			ended: switchlog.OutcomeReturned, code: switchlog.CodeCutOff},
		"of an automatic update, after its last start": {journal: automatic(attempts(trialFailLimit, trialFailLimit, at(switchlog.StageStart, goneDriver))), disk: none,
			ended: switchlog.OutcomeReturned, code: switchlog.CodeStartFailed, bad: true},
		"of an install, before its start": {journal: rolling(func(j *switchlog.Journal) { byInstall(j); attempts(1, 0, at(switchlog.StageKeeper, goneDriver))(j) }),
			handsOn: true, disk: none},
		"that puts a set back": {journal: func(j *switchlog.Journal) {
			at(switchlog.StageConvert, goneDriver)(j)
			byInstall(j)
			j.Kind = switchlog.KindRestore
		}, disk: func(t *testing.T, l layout.Layout) { halfConverted(t, l, true) }, handsOn: true},
		"that puts a set back, handed on without one": {journal: func(j *switchlog.Journal) {
			at(switchlog.StageBackup, nobody)(j)
			byInstall(j)
			j.Kind = switchlog.KindRestore
		}, disk: none, ended: switchlog.OutcomeReturned, code: switchlog.CodeConvertFailed},
		"that had put its set back": {journal: func(j *switchlog.Journal) {
			at(switchlog.StageConvert, goneDriver)(j)
			byInstall(j)
			j.Kind = switchlog.KindRestore
		}, disk: none, handsOn: true},
		"that had succeeded": {journal: at(switchlog.StageDone, goneDriver), handsOn: true, ended: switchlog.OutcomeDone, disk: converted, data: dataConverted()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := switchHost(t)
			tc.disk(t, l)
			j := aSwitch(tc.journal)
			writeJournal(t, l, j)
			before, _ := os.ReadFile(l.SwitchJournal())
			found := findSwitch(t, l, harnessVersion)
			if found.usual == tc.handsOn || (found.exec != nil) != tc.handsOn {
				t.Fatalf("the keeper started as usual: %v, handed on: %+v", found.usual, found.exec)
			}
			if tc.handsOn {
				if found.exec.argv[0] != l.NestboxExe(switchTo) {
					t.Errorf("handed on to %q", found.exec.argv)
				}
				was := 0
				if j.Trial != nil {
					was = j.Trial.Attempts
				}
				if j := found.exec.journal; tc.ended == "" && (j.Stage != switchlog.StageKeeper || j.Result != nil || j.Trial.Attempts != was+1 || len(j.Trial.Failures) != was) {
					t.Errorf("the journal at the hand-over: %+v, %+v", j, j.Trial)
				}
			}
			switch {
			case tc.ended != "":
				if r := readJournal(t, l).Result; r == nil || r.Outcome != tc.ended || r.Code != tc.code {
					t.Errorf("the switch ended %+v, want %s with %q", r, tc.ended, tc.code)
				}
			case !tc.handsOn:
				if after, _ := os.ReadFile(l.SwitchJournal()); !bytes.Equal(after, before) {
					t.Errorf("a switch that asks for nothing was touched:\n%s", after)
				}
			}
			if tc.data == nil {
				tc.data = dataBefore
			}
			wantData(t, l, tc.data)
			if left, _ := filepath.Glob(l.BackupSet("set-*")); (len(left) != 0) != (tc.data["config/rules.toml"] != "") {
				t.Errorf("the sets left: %v", left)
			}
			if j := readJournal(t, l); tc.ended != "" && (j.Kind != switchlog.KindRestore && j.Result.AgainstVersion()) != tc.bad {
				t.Errorf("against the version: %+v, want %v", j.Result, tc.bad)
			}
		})
	}
}

// An install of the same number from another file: until the hand-over a keeper
// of that number is the one before, and data that was half converted goes back.
func TestASwitchToTheSameNumberIsCutOff(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	halfConverted(t, l, false)
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) {
		byInstall(j)
		j.From, j.Stage, j.Driver = switchTo, switchlog.StageConvert, goneDriver()
	}))
	if found := findSwitch(t, l, switchTo); !found.usual || found.exec != nil {
		t.Errorf("the keeper went on: %+v", found)
	}
	if r := readJournal(t, l).Result; r == nil || r.Outcome != switchlog.OutcomeReturned || r.Stage != switchlog.StageConvert || r.Code != switchlog.CodeCutOff {
		t.Errorf("the switch ended %+v", r)
	}
	wantData(t, l, dataBefore)
}

// Going back to a set, cut off while it was put back and found by a keeper of
// the version gone back to: it puts back the rest, moves the links, and goes on
// with the start itself; nothing counts as done before.
func TestAWayBackCutOffIsFinishedByItsOwnVersion(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		stage  string
		driver *switchlog.Driver
	}{
		"cut off while it was put back":       {switchlog.StageConvert, goneDriver()},
		"cut off before":                      {switchlog.StageBackup, goneDriver()},
		"handed on":                           {switchlog.StageBackup, nil},
		"handed on when it is to be put back": {switchlog.StageConvert, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := switchHost(t)
			halfConverted(t, l, tc.driver != nil && tc.stage == switchlog.StageConvert)
			writeJournal(t, l, aSwitch(func(j *switchlog.Journal) {
				byInstall(j)
				j.Kind, j.From, j.Stage, j.Driver = switchlog.KindRestore, "0.6.0", tc.stage, tc.driver
			}))
			h, execs := nextKeeper(t, l)
			h.keeperHello()
			if j := readJournal(t, l); j.Stage != switchlog.StageStart || j.Result != nil || !reflect.DeepEqual(j.Driver, ownDriver()) {
				t.Errorf("the journal when the warden starts: %+v", j)
			}
			wantData(t, l, dataBefore)
			setThere(t, l, setName, false)
			if got, _ := os.Readlink(l.Bin()); got != l.NestboxExe(switchTo) {
				t.Errorf("bin/nestbox names %s", got)
			}
			h.sayHello("warden", switchTo)
			h.waitResult(switchlog.OutcomeDone, switchlog.StageDone, "")
			if len(execs) != 0 {
				t.Error("the keeper handed its process on to its own version")
			}
		})
	}
}

// A keeper that is stopped while a set cannot be put back leaves no result and
// has started no warden: the next one goes on.
func TestAStopWhileTheDataIsPutBack(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	halfConverted(t, l, false)
	if err := errors.Join(os.Remove(l.HostSettings()), putFile(filepath.Join(l.HostSettings(), "in the way"), "")); err != nil {
		t.Fatal(err)
	}
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { j.Stage, j.Driver = switchlog.StageConvert, goneDriver() }))
	h, _ := switchKeeper(t, l, harnessVersion, "")
	h.waitRecords("switch.put_back", 2) // tried at once, and after a wait
	h.waitWaiters(2, "the next try and the desired state")
	h.stop()
	if j := readJournal(t, l); j.Result != nil || !reflect.DeepEqual(j.Driver, ownDriver()) || len(h.wardenExes()) != 0 {
		t.Errorf("after the stop: %+v, the wardens %q", j, h.wardenExes())
	}
	if err := os.RemoveAll(l.HostSettings()); err != nil {
		t.Fatal(err)
	}
	if found := findSwitch(t, l, harnessVersion); !found.usual {
		t.Errorf("the next keeper: %+v", found)
	}
	if r := readJournal(t, l).Result; r == nil || r.Code != switchlog.CodeCutOff {
		t.Errorf("the result: %+v", r)
	}
	wantData(t, l, dataBefore)
}

// unfinishedSet is a copy cut off before its list was written.
func unfinishedSet(t *testing.T, l layout.Layout) {
	t.Helper()
	if err := saveSet(l, aSwitch(nil), false); err != nil {
		t.Fatal(err)
	}
}

// halfConverted is data of which the first file is converted; with moved that
// one has been moved back from the set already.
func halfConverted(t *testing.T, l layout.Layout, moved bool) {
	t.Helper()
	converted(t, l)
	if moved {
		if err := os.Rename(filepath.Join(l.BackupSet(setName), "files/state/nestbox.db"), l.DB()); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := errors.Join(os.Remove(l.RulesSettings()), putFile(l.HostSettings(), dataBefore["config/host.toml"])); err != nil {
		t.Fatal(err)
	}
}

// The new version's keeper that finds its switch in the stage `done`, with one
// link moved and no result, ends it without another start check. The data is no
// longer that of a version with the older state file, so that file goes too.
func TestASwitchThatHadSucceededIsEnded(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	converted(t, l)
	repoint(t, l.Bin(), l.NestboxExe(switchTo))
	if err := errors.Join(putFile(l.KeeperState(), olderState), putFile(filepath.Join(l.OlderServiceFiles(), "web", "settings.json"), "{}")); err != nil {
		t.Fatal(err)
	}
	writeState(t, l, statefile.State{})
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { j.From, j.Stage, j.Driver = "0.5.8", switchlog.StageDone, goneDriver() }))
	h, _ := nextKeeper(t, l)
	h.keeperHello()
	h.waitResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	h.sayHello("warden", switchTo)
	h.waitSwitchState(switchlog.StageDone, true)
	if got, _ := os.Readlink(l.PluginMarket()); got != l.NestboxDir(switchTo) {
		t.Errorf("the marketplace's link names %s", got)
	}
	setThere(t, l, setName, true)
	if _, err := os.Stat(l.KeeperState()); err == nil {
		t.Error("the older state file is still there")
	}
	if _, err := os.Stat(l.OlderServiceFiles()); err == nil {
		t.Error("the services' files at their former place are still there")
	}
}

// Without its link a switch that had succeeded gets no result: the process goes
// to the new version all the same, whose keeper finds the same journal.
func TestASwitchThatHadSucceededWithoutItsLink(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	converted(t, l)
	if err := putFile(filepath.Join(l.Bin()+".switch", "in the way"), ""); err != nil {
		t.Fatal(err)
	}
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { j.Stage, j.Driver = switchlog.StageDone, goneDriver() }))
	found := findSwitch(t, l, harnessVersion)
	if found.exec == nil || found.exec.argv[0] != l.NestboxExe(switchTo) || found.exec.journal.Result != nil || found.exec.journal.Stage != switchlog.StageDone {
		t.Fatalf("the keeper did %+v", found)
	}
	wantData(t, l, dataConverted())
	setThere(t, l, setName, true)
	if err := os.RemoveAll(l.Bin() + ".switch"); err != nil {
		t.Fatal(err)
	}
	findSwitch(t, l, switchTo)
	if r := readJournal(t, l).Result; r == nil || r.Outcome != switchlog.OutcomeDone {
		t.Errorf("the result: %+v", r)
	}
	if got, _ := os.Readlink(l.Bin()); got != l.NestboxExe(switchTo) {
		t.Errorf("bin/nestbox names %s", got)
	}
}

// A link that cannot be moved at the end of a switch is tried again, and the
// switch has no result until it is.
func TestTheLinkIsTriedAgainAtTheEnd(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	converted(t, l)
	blocked := l.Bin() + ".switch"
	if err := putFile(filepath.Join(blocked, "in the way"), ""); err != nil {
		t.Fatal(err)
	}
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { byInstall(j); handedOver(j) }))
	h, _ := nextKeeper(t, l)
	h.keeperHello()
	h.sayHello("warden", switchTo)
	h.waitRecord("switch.done", nil)
	if j := readJournal(t, l); j.Stage != switchlog.StageDone || j.Result != nil {
		t.Errorf("without its link: %+v", j)
	}
	h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h"}) // else its watch ends it as the time goes on
	if err := os.RemoveAll(blocked); err != nil {
		t.Fatal(err)
	}
	h.untilResult()
	h.waitResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	if got, _ := os.Readlink(l.Bin()); got != l.NestboxExe(switchTo) {
		t.Errorf("bin/nestbox names %s", got)
	}
}

// A process that cannot be handed on ends the keeper; the attempt counts.
func TestAProcessThatCannotBeHandedOn(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { j.Kind, j.Stage = switchlog.KindRolling, switchlog.StageKeeper }))
	h, _ := switchKeeper(t, l, harnessVersion, "", func(c *Config) {
		c.Exec = func(string, []string, []string) error { return errors.New("exec format error") }
	})
	if err := h.runReturned(); err == nil {
		t.Fatal("the keeper ended without an error")
	}
	j := readJournal(t, l)
	if j.Result != nil || j.Stage != switchlog.StageKeeper || j.Trial == nil || j.Trial.Attempts != 1 || j.Trial.Failures[0].Detail != "exec format error" {
		t.Errorf("the journal: %+v, %+v", j, j.Trial)
	}
}

// A switch that another process drives is waited for, with no warden and no
// service started; when that process is gone the switch is settled.
func TestASwitchThatAnotherProcessDrives(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	writeState(t, l, statefile.State{Desired: statefile.Desired{Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}}})
	halfConverted(t, l, false)
	driver := exec.Command("/bin/sleep", "600")
	if err := driver.Start(); err != nil {
		t.Fatal(err)
	}
	ended := false
	end := func() {
		if !ended {
			ended = true
			_ = driver.Process.Kill()
			_ = driver.Wait()
		}
	}
	defer end()
	info, err := sysProcs.Get(driver.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) {
		j.Stage, j.Driver = switchlog.StageConvert, &switchlog.Driver{PID: info.PID, Run: info.Run}
	}))
	h, _ := switchKeeper(t, l, harnessVersion, "")
	for range 3 {
		h.waitWaiters(1, "the keeper's waits")
		h.stillWaiting(1, "only the next look at the driver")
		h.clk.Advance(switchLook)
	}
	h.noWarden("while another process drives")
	if j := readJournal(t, l); j.Driver.PID != info.PID || j.Result != nil {
		t.Errorf("the journal was taken from its driver: %+v", j)
	}
	end()
	h.waitWaiters(1, "the keeper's waits")
	h.clk.Advance(switchLook)
	h.hello()
	h.waitResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeCutOff)
	wantData(t, l, dataBefore)
}

// A journal that cannot be read is moved aside, its set stays, and the version
// that bin/nestbox names starts, also when that is not this keeper's.
func TestAJournalThatCannotBeRead(t *testing.T) {
	t.Parallel()
	badSet, _ := json.Marshal(aSwitch(func(j *switchlog.Journal) { j.Stage, j.Set = switchlog.StageConvert, "../x" }))
	for name, text := range map[string]string{"damaged": `{`, "of a later form": `{"schema": 9, "stage": "convert"}`, "naming no set": string(badSet)} {
		for _, version := range []string{harnessVersion, switchTo} {
			t.Run(name+" "+version, func(t *testing.T) {
				t.Parallel()
				l := switchHost(t)
				converted(t, l)
				if err := putFile(l.SwitchJournal(), text); err != nil {
					t.Fatal(err)
				}
				if version == harnessVersion { // the keeper that looks is the one bin/nestbox names
					repoint(t, l.Bin(), filepath.Join(l.Home, "no such nestbox"))
				}
				found := findSwitch(t, l, version)
				if other := version != harnessVersion; found.usual == other || (found.exec != nil) != other {
					t.Fatalf("the keeper did %+v", found)
				}
				if found.exec != nil && found.exec.argv[0] != ownExe(t) {
					t.Errorf("handed to %q", found.exec.argv)
				}
				if b, _ := os.ReadFile(l.SwitchJournal() + ".unreadable"); string(b) != text {
					t.Errorf("moved aside: %q", b)
				}
				if _, err := os.Lstat(l.SwitchJournal()); err == nil {
					t.Error("the journal is still in its place")
				}
				wantData(t, l, dataConverted())
				setThere(t, l, setName, true)
			})
		}
	}
}

// A journal that cannot be read for the moment stays where it is: no warden
// starts, since the data may be half converted, the services do after the usual
// wait, and the switch is settled as soon as the journal can be read.
func TestAJournalThatCannotBeReadForTheMoment(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	writeState(t, l, statefile.State{Desired: statefile.Desired{Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}}})
	halfConverted(t, l, false)
	unreadable(t, l)
	h, _ := switchKeeper(t, l, harnessVersion, "")
	for n := range 3 {
		h.waitRecords("switch.journal", n+1)
		h.waitWaiters(2, "the next try and the desired state")
		h.clk.Advance(h.retry(n))
	}
	h.waitWaiters(2, "the next try and the desired state")
	h.clk.Advance(keeperWardenWait)
	h.waitRecord("service.start", nil)
	h.noWarden("with a journal that cannot be read")
	h.waitRecords("switch.journal", 5)
	h.waitWaiters(1, "the next try")
	h.clk.Advance(h.retry(9))
	h.waitRecords("switch.journal", 6)
	h.waitWaiters(1, "the next try")
	if n := len(h.findRecords("keeper.fallback", nil)); n != 1 {
		t.Errorf("the services were started %d times", n)
	}
	if _, err := os.Lstat(l.SwitchJournal() + ".unreadable"); err == nil {
		t.Fatal("the journal was moved aside")
	}
	if err := os.Remove(l.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { j.Stage, j.Driver = switchlog.StageConvert, goneDriver() }))
	h.untilResult()
	h.waitResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeCutOff)
	h.hello()
	if a := h.waitState("a", ipc.StateRunning); a.Restarts != 0 {
		t.Errorf("the service was started again: %+v", a)
	}
	wantData(t, l, dataBefore)
}

// Which file has the state is known by the journal alone: the state is opened
// again once that can be read.
func TestTheStateIsOpenedAgainOnceTheJournalCanBeRead(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	converted(t, l)
	if err := putFile(l.KeeperState(), olderState); err != nil {
		t.Fatal(err)
	}
	writeState(t, l, statefile.State{Desired: statefile.Desired{Disabled: []ipc.Service{ipc.Folder("stale")}}})
	unreadable(t, l)
	h, _ := nextKeeper(t, l)
	h.waitRecords("switch.journal", 2) // the first try again comes at once
	h.waitWaiters(2, "the next try and the desired state")
	if err := os.Remove(l.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { handedOver(j); j.From = "0.4.1" }))
	h.clk.Advance(h.retry(1))
	h.keeperHello()
	if st := readState(t, l); !slices.Equal(st.Desired.Disabled, []ipc.Service{ipc.Folder("api")}) {
		t.Errorf("the state: %+v", st.Desired)
	}
}

// The services that started meanwhile end before the process goes to the
// version that bin/nestbox names, whose keeper starts its own.
func TestNoServiceIsLeftWhereADamagedJournalSendsTheProcessBack(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	writeState(t, l, statefile.State{Desired: statefile.Desired{Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}}})
	converted(t, l)
	unreadable(t, l)
	h, execs := switchKeeper(t, l, switchTo, l.NestboxExe(switchTo))
	h.waitRecords("switch.journal", 2)
	h.waitWaiters(2, "the next try and the desired state")
	h.clk.Advance(keeperWardenWait)
	eventually(t, "the service", func() bool { st, _ := statefile.Load(l.KeeperFile()); return st.Services[ipc.Folder("a")].PID != 0 })
	a := readState(t, l).Services[ipc.Folder("a")]
	if err := errors.Join(os.Remove(l.SwitchJournal()), putFile(l.SwitchJournal(), "{")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the way back", func() bool { h.clk.Advance(h.retry(9)); return len(execs) > 0 })
	c := h.waitExec(execs, ownExe(t))
	if proc.Alive(sysProcs, a.PID, a.Start) || len(c.state.Services) != 0 {
		t.Errorf("left at the hand-over: %+v, alive %v", c.state.Services, proc.Alive(sysProcs, a.PID, a.Start))
	}
}

// unreadable puts a journal in its place that no user can read: a link to
// itself.
func unreadable(t *testing.T, l layout.Layout) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(l.SwitchJournal()), 0o700), os.RemoveAll(l.SwitchJournal()),
		os.Symlink(l.SwitchJournal(), l.SwitchJournal())); err != nil {
		t.Fatal(err)
	}
}

// An install whose target cannot be started leaves the links as they were: the
// version before starts again by bin/nestbox and puts the data back.
func TestTheLinksStayWhenTheTargetIsRefused(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	k, _ := quietKeeper(l)
	k.sw.now = k.newSwitching(aSwitch(func(j *switchlog.Journal) {
		byInstall(j)
		j.Stage, j.Driver = switchlog.StageKeeper, ownDriver()
	}))
	if err := os.Rename(l.NestboxDir(switchTo), l.NestboxDir(switchTo)+".gone"); err != nil {
		t.Fatal(err)
	}
	defer os.Rename(l.NestboxDir(switchTo)+".gone", l.NestboxDir(switchTo))
	if err := k.handOn(context.Background()); err == nil {
		t.Fatal("the keeper handed its process on to nothing")
	}
	if got := resolved(t, l.Bin()); got != ownExe(t) {
		t.Errorf("bin/nestbox names %s", got)
	}
}

// The warden ends right after it said that the first service did not come
// online: the reason of the switch's end is what it said.
func TestTheCanarysReasonStays(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	k, _ := quietKeeper(l)
	k.sw.now = k.newSwitching(aSwitch(func(j *switchlog.Journal) {
		j.Kind, j.Stage, j.Trial = switchlog.KindRolling, switchlog.StageStart, &switchlog.Trial{Attempts: 1}
	}))
	k.sw.now.hello = true
	j := k.sw.now.j
	k.onSwitchCanary(ipc.Message{Canary: &ipc.SwitchCanary{Folder: "web", Reason: "never registered"}}, func(error) {})
	if !k.switchWardenExited(nil) {
		t.Error("the warden's end was taken for one of its own")
	}
	if f := j.Trial.Failures; len(f) != 1 || !strings.Contains(f[0].Detail, "never registered") {
		t.Errorf("the reasons: %+v", f)
	}
}

// With real processes: a keeper is killed while the other version's command
// converts the data. The command ends by itself, since nobody holds its input
// any more; the keeper that the system service manager starts puts the data back
// only then. The next switch goes through, by an exec in the same process, and
// back again by another when the new version's warden fails.
//
//gate:slow runs real keeper processes one after another
func TestASwitchWithRealProcesses(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	if err := os.Remove(l.Bin()); err != nil { // the harness makes it
		t.Fatal(err)
	}
	tellStandIn(t, l, switchTo, "convert hang")
	h, svc := startChildHarness(t, l)
	h.hello()
	h.mustSwitch(aSwitch(nil))
	eventually(t, "the conversion", func() bool { _, err := os.Stat(filepath.Join(l.Home, "hangs")); return err == nil })
	calls := standInCalls(t, l)
	if err := svc.kill(); err != nil {
		t.Fatal(err)
	}
	_ = svc.waitExit()
	svc.start()
	h.hello()
	h.waitResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeCutOff)
	wantData(t, l, dataBefore)
	if _, err := sysProcs.Get(calls[len(calls)-1].PID); !errors.Is(err, proc.ErrNotFound) {
		t.Errorf("the command outlived the lock: %v", err)
	}

	tellStandIn(t, l, switchTo, "")
	pid := svc.pid()
	h.mustSwitch(aSwitch(nil))
	if m := h.keeperHello(); m.Version != switchTo {
		t.Fatalf("hello from the keeper %s", m.Version)
	}
	h.endWarden()
	if m := h.hello(); m.Version != harnessVersion {
		t.Fatalf("hello from the keeper %s after the way back", m.Version)
	}
	h.waitResult(switchlog.OutcomeReturned, switchlog.StageStart, switchlog.CodeStartFailed)
	wantData(t, l, dataBefore)
	if !svc.running() || svc.pid() != pid {
		t.Error("the system service manager saw the keeper end")
	}
	starts := keeperStarts(t, l)
	var versions []string
	for _, s := range starts {
		_, v, _ := strings.Cut(s, " ")
		versions = append(versions, v)
	}
	if want := []string{harnessVersion, harnessVersion, switchTo, harnessVersion}; !slices.Equal(versions, want) {
		t.Errorf("the keepers started: %q", starts)
	}
}
