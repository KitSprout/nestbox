package claude

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

// runsNew reports whether the keeper holds the new version's spec for the folder.
func (e *env) runsNew(folder string) bool { return e.exeOf(folder) == e.Layout.ClaudeExe(newV) }

// passFirst has the new version tried and its first folder, a, pass.
func (e *env) passFirst() {
	e.T.Helper()
	e.publish(newV)
	e.updateNow()
	if e.m.ro.Moving != "a" || !e.runsNew("a") {
		e.T.Fatalf("the first folder: %+v", e.m.ro)
	}
	e.Signal("a", "c1", "SessionStart", nil)
	e.Settle()
}

// restartWarden replaces the warden; the keeper and its services go on.
func (e *env) restartWarden() {
	e.Restart()
	e.Keeper.Hello()
	e.Settle()
}

// A new Claude Code, and a session in the first folder that nobody uses: the folder
// passes once the wait is over, not before, and the others follow.
func TestAnUnusedSessionInTheFirstFolderPassesItOnceTheWaitIsOver(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.w.c.Publish(facts.SetSession("b1", &facts.Session{ID: "b1", Folder: "b", Address: "box/b/1"}))
	e.publish(newV)
	e.updateNow()
	e.Advance(api.OnlineWait - time.Second)
	if !e.runsNew("b") || e.runsNew("a") || e.versionState(newV) != items.Trial {
		t.Fatalf("before the wait is over: %+v, state %q", e.m.ro, e.versionState(newV))
	}
	e.Advance(time.Second)
	if !e.runsNew("a") || !e.runsNew(core.EntryFolder) || e.versionState(newV) != items.InUse {
		t.Fatalf("after it: %+v, state %q", e.m.ro, e.versionState(newV))
	}
}

// What the service before says while it ends, whatever it is, judges nothing.
func TestAVerdictOfTheRunReplacedJudgesNothing(t *testing.T) {
	t.Parallel()
	for name, v := range map[string]facts.Verdict{
		"online":           {State: "online"},
		"limited":          {State: "online", Limited: true},
		"a person needed":  {State: "needs_action", Reason: "remote_control_disabled"},
		"not online":       {State: "down", Reason: "not_online_after_start"},
		"served elsewhere": {State: "starting", Reason: facts.ReasonAlreadyServed},
	} {
		e := newEnv(t, setup{folders: []string{"a"}})
		e.Keeper.Lingers = true
		e.publish(newV)
		e.updateNow()
		e.w.says("a", v)
		e.w.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: "a", Running: []string{"s"}, Unsignalled: []string{"s"}})
		e.Signal("a", "c0", "Stop", nil)
		e.Settle()
		if e.versionState(newV) != items.Trial || e.m.ro.Moving != "a" || e.m.ro.At.IsZero() {
			t.Errorf("%s: state %q, %+v", name, e.versionState(newV), e.m.ro)
			continue
		}
		e.Keeper.EndStopped()
		e.Settle()
		if e.versionState(newV) != items.Trial {
			t.Errorf("%s: judged by a hook of the run before: state %q", name, e.versionState(newV))
		}
		e.Signal("a", "c1", "SessionStart", nil)
		e.Settle()
		if e.versionState(newV) != items.InUse {
			t.Errorf("%s: state %q once the new run is online with a hook, %+v", name, e.versionState(newV), e.m.ro)
		}
	}
}

// The service before cannot be ended for longer than a new one has to come online:
// the wait goes on, and nothing is ordered twice.
func TestAServiceThatIsSlowToEndIsRestartedOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.Keeper.Lingers = true
	e.publish(newV)
	e.updateNow()
	e.Advance(3*api.OnlineWait + time.Second)
	if e.m.ro.Moving != "a" || len(e.m.ro.Again) != 0 || e.versionState(newV) != items.Trial {
		t.Fatalf("while it ends: %+v", e.m.ro)
	}
	e.Keeper.EndStopped()
	e.Settle()
	e.Signal("a", "c1", "SessionStart", nil)
	e.Settle()
	if e.versionState(newV) != items.InUse || e.w.starts["a"] != 2 {
		t.Fatalf("state %q, a started %d times", e.versionState(newV), e.w.starts["a"])
	}
}

// A later folder's launch spec cannot be built when its switch is ordered, at once
// or at idle: nothing restarts, the folder does not pass by the service that runs
// on, and it is no fault of the version. Once the spec is there, one restart
// brings the version.
func TestASwitchThatBringsNoNewRunIsTakenBackAndOrderedAgain(t *testing.T) {
	t.Parallel()
	for _, now := range []bool{false, true} {
		e := newEnv(t, setup{world: func(w *world) {
			if now {
				w.update = "restart = \"now\"\n"
			}
		}})
		e.w.lacks["b"] = true
		e.passFirst()
		e.Advance(10 * api.OnlineWait)
		if e.runsNew("b") || e.w.starts["b"] != 1 || !e.runsNew(core.EntryFolder) || e.versionState(newV) != items.Trial || len(e.EventsOf("version_rolled_back")) != 0 {
			t.Fatalf("at once %v: b started %d times, state %q, %+v", now, e.w.starts["b"], e.versionState(newV), e.m.ro)
		}
		delete(e.w.lacks, "b")
		e.Advance(2 * api.OnlineWait)
		if !e.runsNew("b") || e.w.starts["b"] != 2 || e.versionState(newV) != items.InUse {
			t.Fatalf("at once %v: with a spec b started %d times, state %q, %+v", now, e.w.starts["b"], e.versionState(newV), e.m.ro)
		}
	}
}

// The first folder's switch brings no new run: the next one tries the version.
func TestAnotherFolderTriesTheVersionWhereTheFirstCannotBeRestarted(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.w.lacks["a"] = true
	e.publish(newV)
	e.updateNow()
	e.Advance(api.OnlineWait + time.Minute) // a restart at idle waits a while for a spec first
	if e.m.ro.Moving != "b" || !e.runsNew("b") || e.versionState(newV) != items.Trial {
		t.Fatalf("%+v, state %q", e.m.ro, e.versionState(newV))
	}
	e.Signal("b", "c1", "SessionStart", nil)
	e.Settle()
	if !e.runsNew(core.EntryFolder) {
		t.Fatalf("the entry waits for a: %+v", e.m.ro)
	}
}

// The new version fails in a folder while another one's switch was taken back.
func TestATakenBackSwitchDoesNotKeepAVersionThatFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.w.lacks["b"], e.w.badIn[core.EntryFolder] = true, "down"
	e.passFirst()
	e.Advance(3 * api.OnlineWait)
	if e.versionState(newV) != "bad" || !e.m.ro.Over() || e.runsNew("a") || e.runsNew("b") || e.w.starts["b"] != 1 {
		t.Fatalf("state %q, %+v, b started %d times", e.versionState(newV), e.m.ro, e.w.starts["b"])
	}
}

// A folder whose switch brings no new run for long is told once, as a busy one is,
// until a new run comes.
func TestASwitchThatBringsNoNewRunForLongIsToldOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.delay = "10m" }})
	e.w.lacks["b"] = true
	e.passFirst()
	e.Advance(9 * time.Minute)
	if n := len(e.EventsOf("version_switch_delayed")); n != 0 {
		t.Fatalf("told %d times before its time", n)
	}
	e.Advance(30 * time.Minute)
	ev := e.EventsOf("version_switch_delayed")
	if len(ev) != 1 || ev[0].Folder != "b" || ev[0].State != "open" || !strings.Contains(ev[0].Text(), "since its service could not be restarted") {
		t.Fatalf("told %+v", ev)
	}
	delete(e.w.lacks, "b")
	e.Advance(2 * api.OnlineWait)
	if ev := e.EventsOf("version_switch_delayed"); len(ev) != 1 || ev[0].State == "open" || e.versionState(newV) != items.InUse {
		t.Fatalf("after the new run: %+v, state %q", ev, e.versionState(newV))
	}
}

// The warden is replaced between the order of a later folder and its new run, or
// just after that: the folder is judged by the new run all the same, and is started
// once for the order.
func TestAWardenReplacedWhileAFolderIsSwitchedJudgesItsNewRun(t *testing.T) {
	t.Parallel()
	for _, works := range []bool{true, false} {
		for _, runs := range []bool{false, true} { // the new run came before the new warden
			e := newEnv(t, setup{})
			if !works {
				e.w.badIn[core.EntryFolder] = "down"
			}
			e.publish(newV)
			e.updateNow()
			e.Keeper.Lingers = true
			e.Signal("a", "c1", "SessionStart", nil)
			second := e.m.ro.Moving
			if second != "b" {
				t.Fatalf("%+v", e.m.ro)
			}
			if !works {
				e.w.badIn["b"] = "down"
			}
			if runs {
				e.Keeper.EndStopped()
			}
			e.restartWarden()
			if !runs {
				if e.m.ro.Moving != "b" || e.versionState(newV) != items.Trial {
					t.Fatalf("works %v: passed by the run before: %+v", works, e.m.ro)
				}
				e.Keeper.EndStopped()
			}
			e.Advance(3 * api.OnlineWait)
			want, starts := items.InUse, 2
			if !works {
				want, starts = "bad", 3 // and back
			}
			if got := e.versionState(newV); got != want || !e.m.ro.Over() || e.w.starts["b"] != starts {
				t.Errorf("works %v, new run first %v: state %q, %+v, b started %d times", works, runs, got, e.m.ro, e.w.starts["b"])
			}
		}
	}
}

// The warden is replaced after an order that no spec could follow: the order is
// given again.
func TestAWardenReplacedAfterAnOrderWithoutASpecOrdersAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.w.lacks["b"] = true
	e.passFirst()
	e.restartWarden()
	delete(e.w.lacks, "b")
	e.Advance(3 * api.OnlineWait)
	if e.versionState(newV) != items.InUse || e.w.starts["b"] != 2 {
		t.Fatalf("state %q, %+v, b started %d times", e.versionState(newV), e.m.ro, e.w.starts["b"])
	}
}

// A rollout as 0.4.1 stored it, which names no run replaced, goes on: the folder
// being switched is judged by the run it has then, after a wait of its own.
func TestARolloutThatNamesNoRunReplacedGoesOn(t *testing.T) {
	t.Parallel()
	for _, works := range []bool{true, false} {
		e := newEnv(t, setup{})
		e.publish(newV)
		e.updateNow()
		e.w.bad[newV] = "starting" // so that b is not judged yet
		e.Signal("a", "c1", "SessionStart", nil)
		if e.m.ro.Moving != "b" {
			t.Fatalf("%+v", e.m.ro)
		}
		err := e.w.c.Tx(func(tx *store.Tx) error {
			var text string
			if err := tx.QueryRow(`SELECT rollout FROM versions_checks WHERE kind = 'claude'`).Scan(&text); err != nil {
				return err
			}
			var ro map[string]any
			if err := json.Unmarshal([]byte(text), &ro); err != nil {
				return err
			}
			if ro["replaced"] == nil {
				t.Errorf("the run replaced is not stored: %s", text)
			}
			delete(ro, "replaced")
			old, _ := json.Marshal(ro)
			_, err := tx.Exec(`UPDATE versions_checks SET rollout = ? WHERE kind = 'claude'`, string(old))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if works {
			delete(e.w.bad, newV)
		}
		e.restartWarden()
		e.Advance(api.OnlineWait - time.Second)
		if !works && e.versionState(newV) != items.Trial {
			t.Fatalf("judged before its wait: %q", e.versionState(newV))
		}
		e.Advance(2 * api.OnlineWait)
		want, starts := items.InUse, 2
		if !works {
			want, starts = "bad", 3
		}
		if got := e.versionState(newV); got != want || !e.m.ro.Over() || e.w.starts["b"] != starts {
			t.Errorf("works %v: state %q, %+v, b started %d times", works, got, e.m.ro, e.w.starts["b"])
		}
	}
}

// What the output of the new run shows counts also once it has ended.
func TestTheNewRunsVerdictCountsAfterItsEnd(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{folders: []string{"a"}, world: func(w *world) { w.bad[newV] = "starting" }})
	e.publish(newV)
	e.updateNow()
	run := e.w.runs["a"]
	stopped := 0
	e.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateStopped, ExitCode: &stopped})
	e.Settle()
	e.w.says("a", facts.Verdict{State: "starting", Reason: facts.ReasonAlreadyServed})
	e.Advance(2 * api.OnlineWait)
	if e.w.runs["a"] != run || e.versionState(newV) != items.Trial || len(e.m.ro.Again) != 0 {
		t.Fatalf("still served: state %q, %+v", e.versionState(newV), e.m.ro)
	}
	e.w.says("a", facts.Verdict{State: "needs_action", Reason: "login_invalid"})
	e.Settle()
	if ev := e.EventsOf("version_rolled_back"); e.versionState(newV) != items.Held || len(ev) != 1 || ev[0].Fields["reason"] != "login_invalid" {
		t.Fatalf("state %q, told %+v", e.versionState(newV), ev)
	}
}

// The network goes between the order and the new run, and for good: no verdict.
func TestTheNetworkGoneAfterTheOrderJudgesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.Keeper.Lingers = true
	e.publish(newV)
	e.updateNow()
	for _, f := range []string{core.EntryFolder, "a", "b"} {
		e.w.says(f, facts.Verdict{State: "down", Reason: rollout.ReasonUnreachable})
	}
	e.Advance(3 * api.OnlineWait)
	stopped := 0
	e.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateStopped, ExitCode: &stopped, Asked: true})
	e.Settle()
	e.w.says("a", facts.Verdict{State: "down", Reason: rollout.ReasonUnreachable})
	e.Advance(3 * api.OnlineWait)
	if e.versionState(newV) != items.Trial || e.m.ro.Moving != "a" || len(e.m.ro.Again) != 0 {
		t.Fatalf("state %q, %+v", e.versionState(newV), e.m.ro)
	}
}

// Where nothing waits for idle the first folder is the one with a session, busy or
// not.
func TestWithRestartNowTheVersionIsTriedFirstWhereASessionIsOpen(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) {
		w.update = "restart = \"now\"\n"
		w.busy["b"] = true
	}})
	e.w.c.Publish(facts.SetSession("b1", &facts.Session{ID: "b1", Folder: "b", Address: "box/b/1"}))
	e.publish(newV)
	e.updateNow()
	if !e.runsNew("b") || e.runsNew("a") {
		t.Fatalf("%+v", e.m.ro)
	}
}

// The service before takes nearly the whole wait to end: the new one has its own.
func TestANewRunThatComesLateHasTheWholeWait(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.bad[newV] = "starting" }})
	e.Keeper.Lingers = true
	e.publish(newV)
	e.updateNow()
	e.Advance(api.OnlineWait - 10*time.Second)
	e.Keeper.EndStopped()
	e.Settle()
	e.Advance(api.OnlineWait - time.Second)
	if e.versionState(newV) != items.Trial {
		t.Fatalf("judged before its wait is over: %q", e.versionState(newV))
	}
	e.Advance(time.Second)
	if e.versionState(newV) != "bad" {
		t.Fatalf("state %q", e.versionState(newV))
	}
}

// A request for a version ends once only folders are left whose service cannot be
// restarted, which may last; not while another can still be switched.
func TestARequestDoesNotWaitForAFolderThatCannotBeRestarted(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.update = "claude = \"off\"\n" }})
	e.w.lacks["b"] = true
	e.publish(newV)
	told := e.wanted(newV)
	e.Signal("a", "c1", "SessionStart", nil)
	e.Advance(api.OnlineWait - time.Minute)
	if len(*told) != 0 {
		t.Fatalf("told %q before a switch was taken back", *told)
	}
	e.Advance(2 * api.OnlineWait)
	if len(*told) != 1 || (*told)[0] != newV+" cannot be tried now, since b could not be restarted" || e.m.ro.Over() {
		t.Fatalf("told %q, %+v", *told, e.m.ro)
	}
	delete(e.w.lacks, "b")
	e.Advance(3 * api.OnlineWait)
	if e.versionState(newV) != items.InUse || len(*told) != 1 {
		t.Fatalf("state %q, told %q", e.versionState(newV), *told)
	}
}

// A service that had ended when its switch came: its last run says nothing of the
// version, though the keeper has the new spec.
func TestARunThatHadEndedBeforeTheSwitchJudgesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{folders: []string{"a"}})
	one := 1
	e.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateBackoff, ExitCode: &one})
	e.Settle()
	e.Keeper.Lingers = true
	e.publish(newV)
	e.updateNow()
	if e.m.ro.Moving != "a" || e.m.ro.Replaced != rollout.Run(e.w.runs["a"]) {
		t.Fatalf("%+v, ran %+v", e.m.ro, e.w.runs["a"])
	}
	e.w.says("a", facts.Verdict{State: "needs_action", Reason: "login_invalid"})
	e.Settle()
	if e.versionState(newV) != items.Trial {
		t.Fatalf("judged by the run before: %q", e.versionState(newV))
	}
}

// This module's own hold is no verdict on a version, but it takes nothing from the
// run it comes with: that one is judged once its wait is over.
func TestAHoldOfThisModuleKeepsTheRunItsVerdictIsAbout(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{folders: []string{"a"}, world: func(w *world) { w.bad[newV] = "starting" }})
	e.publish(newV)
	e.updateNow()
	e.w.says("a", facts.Verdict{State: "needs_action", Reason: holdUnavailable})
	e.Advance(api.OnlineWait)
	if e.versionState(newV) != "bad" {
		t.Fatalf("state %q, %+v", e.versionState(newV), e.m.ro)
	}
}
