package rollout

import (
	"slices"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

const (
	wait  = 3 * time.Minute
	delay = 168 * time.Hour
)

func obs(now time.Time, fs ...Folder) Obs {
	return Obs{Now: now, Folders: fs, OnlineWait: wait, DelayAfter: delay}
}

func idle(name string) Folder {
	return Folder{Name: name, Idle: true, Running: true, Online: "online", Version: "1.0.0"}
}

func kinds(effs []Effect) []Kind {
	var out []Kind
	for _, e := range effs {
		out = append(out, e.Kind)
	}
	return out
}

func find(effs []Effect, k Kind) (Effect, bool) {
	for _, e := range effs {
		if e.Kind == k {
			return e, true
		}
	}
	return Effect{}, false
}

func TestCanaryIsAnIdleOrdinaryFolderBeforeTheEntry(t *testing.T) {
	s := New("2.0.0", "1.0.0", t0)
	entry := idle("entry")
	entry.Entry = true
	busy := idle("a")
	busy.Idle = false
	s, effs := Step(s, obs(t0, entry, busy, idle("b")))
	if s.Moving != "b" || s.Stage != Canary {
		t.Fatalf("state %+v", s)
	}
	e, ok := find(effs, Switch)
	if !ok || e.Folder != "b" || e.Version != "2.0.0" {
		t.Fatalf("effects %+v", effs)
	}
	if e, _ := find(effs, SetState); e.State != StateCanary {
		t.Fatalf("effects %+v", effs)
	}
	// Ordered once: a second step waits for the switch.
	if _, effs := Step(s, obs(t0, entry, busy, idle("b"))); len(effs) != 0 {
		t.Fatalf("ordered again: %+v", effs)
	}
}

// Only a session shows that a version still loads nestbox's plugin.
func TestCanaryIsAnIdleFolderWithASessionBeforeOneWithout(t *testing.T) {
	entry, busy, talked := idle("entry"), idle("a"), idle("c")
	entry.Entry, entry.Sessions = true, true
	busy.Idle, busy.Sessions = false, true
	talked.Sessions = true
	if s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, entry, busy, idle("b"), talked)); s.Moving != "c" {
		t.Fatalf("state %+v", s)
	}
	if s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, entry, busy, idle("b"))); s.Moving != "b" {
		t.Fatalf("an ordinary folder comes before the entry: %+v", s)
	}
}

func TestOnlyTheEntryIdleIsTheCanary(t *testing.T) {
	entry := idle("entry")
	entry.Entry = true
	busy := idle("a")
	busy.Idle = false
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, busy, entry))
	if s.Moving != "entry" {
		t.Fatalf("state %+v", s)
	}
}

func TestNoIdleFolderOrdersNothing(t *testing.T) {
	busy := idle("a")
	busy.Idle = false
	s, effs := Step(New("2.0.0", "1.0.0", t0), obs(t0, busy))
	if s.Moving != "" || len(effs) != 0 {
		t.Fatalf("state %+v effects %+v", s, effs)
	}
}

func switched(t *testing.T, s State, folder string, at time.Time) State {
	t.Helper()
	s, ok := Applied(s, SwitchApplied, folder, at)
	if !ok {
		t.Fatalf("switch of %s not taken: %+v", folder, s)
	}
	return s
}

func onNew(f Folder) Folder { f.Version = "2.0.0"; return f }

func TestCanaryPassesOnlineWithAHookSignalThenTheRestFollowOneAtATime(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b"), idle("c")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.Online = "starting"
	if s2, effs := Step(s, obs(t0.Add(time.Minute), a, idle("b"), idle("c"))); len(effs) != 0 || s2.Stage != Canary {
		t.Fatalf("judged while starting: %+v %+v", s2, effs)
	}
	a.Online, a.Hook = "online", true
	s, effs := Step(s, obs(t0.Add(time.Minute), a, idle("b"), idle("c")))
	if s.Stage != Rolling || s.Moving != "b" {
		t.Fatalf("state %+v", s)
	}
	if e, ok := find(effs, Switch); !ok || e.Folder != "b" {
		t.Fatalf("effects %+v", effs)
	}
	// c waits until b is confirmed.
	s = switched(t, s, "b", t0.Add(2*time.Minute))
	b := onNew(idle("b"))
	b.Online = "starting"
	if _, effs := Step(s, obs(t0.Add(2*time.Minute), a, b, idle("c"))); len(effs) != 0 {
		t.Fatalf("c ordered before b is online: %+v", effs)
	}
	b.Online = "online" // no hook needed after the canary
	s, effs = Step(s, obs(t0.Add(3*time.Minute), a, b, idle("c")))
	if s.Moving != "c" {
		t.Fatalf("state %+v %+v", s, effs)
	}
	s = switched(t, s, "c", t0.Add(4*time.Minute))
	s, effs = Step(s, obs(t0.Add(5*time.Minute), a, b, onNew(idle("c"))))
	if !slices.Equal(kinds(effs), []Kind{SetState, Finished}) || effs[0].State != StateActive {
		t.Fatalf("effects %+v", effs)
	}
	if !s.Over() {
		t.Fatalf("state %+v", s)
	}
}

func TestCanaryNotConnectingRollsBackAsBad(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.Online, a.Reason = "down", "not_online_after_start"
	s, effs := Step(s, obs(t0.Add(wait), a, idle("b")))
	if s.Stage != Back {
		t.Fatalf("state %+v", s)
	}
	e, _ := find(effs, SetState)
	if e.State != StateBad {
		t.Fatalf("effects %+v", effs)
	}
	if e, ok := find(effs, Return); !ok || e.Folder != "a" || e.Now {
		t.Fatalf("effects %+v", effs)
	}
	if _, ok := find(effs, RolledBack); !ok {
		t.Fatalf("effects %+v", effs)
	}
	if _, ok := find(effs, Switch); ok {
		t.Fatalf("b switched: %+v", effs)
	}
	s, _ = Applied(s, ReturnApplied, "a", t0.Add(wait))
	if _, effs := Step(s, obs(t0.Add(wait), idle("a"), idle("b"))); !slices.Equal(kinds(effs), []Kind{Finished}) {
		t.Fatalf("effects %+v", effs)
	}
}

func TestCanaryThatDoesNotRunIsBadAndReturnsAtOnce(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.Running, a.Online, a.Idle = false, "down", false
	_, effs := Step(s, obs(t0.Add(wait), a))
	if e, _ := find(effs, SetState); e.State != StateBad || e.Reason != ReasonDidNotRun {
		t.Fatalf("effects %+v", effs)
	}
	if e, _ := find(effs, Return); !e.Now {
		t.Fatalf("a service that does not run returns at once: %+v", effs)
	}
}

func TestLimitedCanaryHoldsTheVersion(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.Limited, a.Hook = true, true
	_, effs := Step(s, obs(t0.Add(time.Minute), a))
	if e, _ := find(effs, SetState); e.State != StateHeld || e.Reason != ReasonLimited {
		t.Fatalf("effects %+v", effs)
	}
	if e, _ := find(effs, Return); e.Now {
		t.Fatalf("a running canary returns once idle: %+v", effs)
	}
}

func TestCanaryNeedingAPersonHoldsTheVersion(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.Online, a.Reason = "needs_action", "remote_control_disabled"
	_, effs := Step(s, obs(t0.Add(time.Second), a))
	if e, _ := find(effs, SetState); e.State != StateHeld || e.Reason != "remote_control_disabled" {
		t.Fatalf("effects %+v", effs)
	}
}

func TestCanaryWithASilentSessionHoldsTheVersion(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.HookSilent = true
	_, effs := Step(s, obs(t0.Add(time.Minute), a))
	if e, _ := find(effs, SetState); e.State != StateHeld || e.Reason != ReasonNoHookSignal {
		t.Fatalf("effects %+v", effs)
	}
}

func TestCanaryOnlineWithNoSessionPassesAfterTheWait(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	if s2, _ := Step(s, obs(t0.Add(time.Minute), a, idle("b"))); s2.Stage != Canary {
		t.Fatalf("passed before the wait with no hook: %+v", s2)
	}
	if s2, _ := Step(s, obs(t0.Add(wait), a, idle("b"))); s2.Stage != Rolling {
		t.Fatalf("state %+v", s2)
	}
}

func TestFailureAfterTheCanaryReturnsEverySwitchedService(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.Hook = true
	s, _ = Step(s, obs(t0, a, idle("b")))
	s = switched(t, s, "b", t0)
	b := onNew(idle("b"))
	b.Online = "down"
	s, effs := Step(s, obs(t0.Add(wait), a, b))
	var back []string
	for _, e := range effs {
		if e.Kind == Return {
			back = append(back, e.Folder)
		}
	}
	if s.Stage != Back || !slices.Equal(back, []string{"a", "b"}) {
		t.Fatalf("state %+v effects %+v", s, effs)
	}
}

func TestBusyFolderPastTheDelayGetsOneEventAndItEndsWhenSwitched(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.Hook = true
	b := idle("b")
	b.Idle = false
	s, _ = Step(s, obs(t0, a, b))
	if due := Due(s, obs(t0, a, b)); !due.Equal(t0.Add(delay)) {
		t.Fatalf("due %v", due)
	}
	s, effs := Step(s, obs(t0.Add(delay), a, b))
	if e, ok := find(effs, Delayed); !ok || e.Folder != "b" {
		t.Fatalf("effects %+v", effs)
	}
	if _, effs := Step(s, obs(t0.Add(2*delay), a, b)); len(effs) != 0 {
		t.Fatalf("told twice: %+v", effs)
	}
	b.Idle = true
	s, _ = Step(s, obs(t0.Add(2*delay), a, b))
	s, _ = Applied(s, SwitchApplied, "b", t0.Add(2*delay))
	if len(s.Delayed) != 0 {
		t.Fatalf("state %+v", s)
	}
}

func TestDisabledCanaryIsReplaced(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	s, effs := Step(s, obs(t0, idle("b")))
	if s.Moving != "b" {
		t.Fatalf("state %+v %+v", s, effs)
	}
	if e, ok := find(effs, Cancel); !ok || e.Folder != "a" {
		t.Fatalf("effects %+v", effs)
	}
}

func TestStaleSwitchIsNotTaken(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	if _, ok := Applied(s, SwitchApplied, "b", t0); ok {
		t.Fatal("a switch nobody ordered was taken")
	}
}

func TestResumeAfterAWardenRestart(t *testing.T) {
	ordered, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a")))
	// The switch was ordered but not carried out: a fresh trial.
	r, effs := Resume(ordered, obs(t0.Add(time.Hour), idle("a")))
	if r.Moving != "" || r.Stage != Canary {
		t.Fatalf("state %+v", r)
	}
	if e, _ := find(effs, SetState); e.State != StateVerified {
		t.Fatalf("effects %+v", effs)
	}
	if _, ok := find(effs, Cancel); !ok {
		t.Fatalf("effects %+v", effs)
	}
	// The switch was carried out: its window starts again from now.
	done := switched(t, ordered, "a", t0)
	r, _ = Resume(done, obs(t0.Add(time.Hour), onNew(idle("a"))))
	if r.Moving != "a" || !r.At.Equal(t0.Add(time.Hour)) {
		t.Fatalf("state %+v", r)
	}
	// The record says switched but the service does not run the version:
	// the switch is taken back and the trial is fresh.
	r, _ = Resume(done, obs(t0.Add(time.Hour), idle("a")))
	if r.Moving != "" || len(r.Switched) != 0 {
		t.Fatalf("state %+v", r)
	}
	// A rollback in progress goes on.
	a := onNew(idle("a"))
	a.Online = "down"
	back, _ := Step(done, obs(t0.Add(wait), a))
	r, effs = Resume(back, obs(t0.Add(time.Hour), a))
	if r.Stage != Back {
		t.Fatalf("state %+v", r)
	}
	if e, ok := find(effs, Return); !ok || e.Folder != "a" {
		t.Fatalf("effects %+v", effs)
	}
}

func TestVersionFor(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	s = switched(t, s, "a", t0)
	if v := s.VersionFor("a", "1.0.0"); v != "2.0.0" {
		t.Fatal(v)
	}
	if v := s.VersionFor("b", "1.0.0"); v != "1.0.0" {
		t.Fatal(v)
	}
	if v := (State{}).VersionFor("b", "1.0.0"); v != "1.0.0" {
		t.Fatal(v)
	}
}

func held(name string) Folder { f := idle(name); f.Held = true; return f }

func TestAHeldFolderIsNeverPickedAndDoesNotKeepTheRolloutOpen(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, held("a"), idle("b")))
	if s.Moving != "b" {
		t.Fatalf("state %+v", s)
	}
	s = switched(t, s, "b", t0)
	b := onNew(idle("b"))
	b.Hook = true
	s, effs := Step(s, obs(t0.Add(time.Minute), held("a"), b))
	if !s.Over() {
		t.Fatalf("state %+v effects %+v", s, effs)
	}
	if e, ok := find(effs, SetState); !ok || e.State != StateActive {
		t.Fatalf("effects %+v", effs)
	}
}

func TestEveryFolderHeldWaitsForTheCanary(t *testing.T) {
	s, effs := Step(New("2.0.0", "1.0.0", t0), obs(t0, held("a"), held("b")))
	if s.Over() || s.Moving != "" || len(effs) != 0 {
		t.Fatalf("state %+v effects %+v", s, effs)
	}
}

func TestAMovingFolderHeldBeforeItsSwitchIsReplaced(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	s, effs := Step(s, obs(t0, held("a"), idle("b")))
	if s.Moving != "b" {
		t.Fatalf("state %+v", s)
	}
	if e, ok := find(effs, Cancel); !ok || e.Folder != "a" {
		t.Fatalf("effects %+v", effs)
	}
}

func TestASwitchedFolderGoneDuringARollbackDoesNotKeepItOpen(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.Online, a.Idle = "down", false
	back, _ := Step(s, obs(t0.Add(wait), a, idle("b")))
	if back.Stage != Back {
		t.Fatalf("state %+v", back)
	}
	if r, effs := Step(back, obs(t0.Add(wait+time.Minute), idle("b"))); !r.Over() {
		t.Fatalf("state %+v effects %+v", r, effs)
	}
	r, effs := Resume(back, obs(t0.Add(time.Hour), idle("b")))
	if len(r.Switched) != 0 || len(effs) != 0 {
		t.Fatalf("state %+v effects %+v", r, effs)
	}
}

func TestANetworkOutageDuringTheCanaryWaitExtendsItInsteadOfMarkingTheVersion(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.Online, a.Reason = "down", "unreachable"
	b := idle("b")
	b.Online, b.Reason = "down", "unreachable"
	// Every service is unreachable: the host's network, not the version.
	s, effs := Step(s, obs(t0.Add(time.Hour), a, b))
	if s.Stage != Canary || len(effs) != 0 || !s.At.Equal(t0.Add(time.Hour)) {
		t.Fatalf("state %+v effects %+v", s, effs)
	}
	// The network is back; the wait runs again in full, then the canary is
	// judged on its own.
	a.Online, a.Reason = "starting", ""
	if s2, effs := Step(s, obs(t0.Add(time.Hour+wait-time.Second), a, idle("b"))); s2.Stage != Canary || len(effs) != 0 {
		t.Fatalf("state %+v effects %+v", s2, effs)
	}
	a.Online = "online"
	if s2, _ := Step(s, obs(t0.Add(time.Hour+wait), a, idle("b"))); s2.Stage != Rolling {
		t.Fatalf("state %+v", s2)
	}
	// Unreachable while the old version's services are online is the version's.
	a.Online, a.Reason = "down", "unreachable"
	if _, effs := Step(s, obs(t0.Add(time.Hour+wait), a, idle("b"))); len(effs) == 0 {
		t.Fatal("not judged")
	} else if e, _ := find(effs, SetState); e.State != StateBad {
		t.Fatalf("effects %+v", effs)
	}
}

func TestAHoldAnotherModulePlacedDuringTheCanaryWaitExtendsIt(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.Online, a.Reason, a.Held, a.HeldElsewhere = "needs_action", "login_invalid", true, true
	s, effs := Step(s, obs(t0.Add(wait), a, idle("b")))
	if s.Stage != Canary || len(effs) != 0 || !s.At.Equal(t0.Add(wait)) {
		t.Fatalf("state %+v effects %+v", s, effs)
	}
}

func TestImmediateModePicksTheFirstFolderBusyOrNotAndSwitchesAtOnce(t *testing.T) {
	entry := idle("entry")
	entry.Entry = true
	busy := idle("a")
	busy.Idle = false
	o := obs(t0, entry, busy, idle("b"))
	o.Immediate = true
	s, effs := Step(New("2.0.0", "1.0.0", t0), o)
	if s.Moving != "a" {
		t.Fatalf("state %+v", s)
	}
	if e, ok := find(effs, Switch); !ok || e.Folder != "a" || !e.Now {
		t.Fatalf("effects %+v", effs)
	}
	// The entry stays last even then.
	o = obs(t0, entry)
	o.Immediate = true
	if s, _ := Step(New("2.0.0", "1.0.0", t0), o); s.Moving != "entry" {
		t.Fatalf("state %+v", s)
	}
}

func TestImmediateModeFollowsOnePassedFolderWithTheNextAtOnceAndNeverTellsOfDelay(t *testing.T) {
	busy := idle("b")
	busy.Idle = false
	o := obs(t0, idle("a"), busy)
	o.Immediate = true
	s, _ := Step(New("2.0.0", "1.0.0", t0), o)
	s, _ = Applied(s, SwitchApplied, "a", t0)
	later := obs(t0.Add(delay*2), idle("a"), busy)
	later.Immediate = true
	a := later.Folders[0]
	a.Version = "2.0.0"
	later.Folders[0] = a
	s, effs := Step(s, later)
	if s.Stage != Rolling || s.Moving != "b" {
		t.Fatalf("state %+v", s)
	}
	if e, ok := find(effs, Switch); !ok || !e.Now {
		t.Fatalf("effects %+v", effs)
	}
	if _, told := find(effs, Delayed); told {
		t.Fatalf("a delay was told: %+v", effs)
	}
}

func TestASwitchWaitingForIdleIsOrderedAtOnceWhenTheModeBecomesImmediate(t *testing.T) {
	busy := idle("a")
	busy.Idle = false
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, busy))
	if s.Moving != "" {
		t.Fatalf("state %+v", s)
	}
	idleAfter, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"))) // an ordinary wait for idle
	o := obs(t0, busy)
	o.Immediate = true
	s2, effs := Step(idleAfter, o)
	if e, ok := find(effs, Switch); !ok || !e.Now || !s2.Forced {
		t.Fatalf("state %+v effects %+v", s2, effs)
	}
	if _, effs := Step(s2, o); len(effs) != 0 {
		t.Fatalf("ordered again: %+v", effs)
	}
}

func TestAFolderClaudeCodeStillHoldsAsServedExtendsTheWaitInsteadOfMarkingTheVersion(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.Online, a.Reason = "starting", ReasonAlreadyServed
	s, effs := Step(s, obs(t0.Add(wait), a, idle("b")))
	if s.Stage != Canary || len(effs) != 0 || !s.At.Equal(t0.Add(wait)) {
		t.Fatalf("state %+v effects %+v", s, effs)
	}
	a.Reason = ""
	if _, effs := Step(s, obs(t0.Add(2*wait), a, idle("b"))); len(effs) == 0 {
		t.Fatal("never judged once the folder is let go")
	}
}
