package rollout

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

const (
	wait  = 3 * time.Minute
	delay = 168 * time.Hour
)

// oldRun is every folder's run before its switch, newRun the one after it.
var oldRun, newRun = Run{PID: 1, Start: t0.Add(-time.Hour)}, Run{PID: 2, Start: t0}

func obs(now time.Time, fs ...Folder) Obs {
	return Obs{Now: now, Folders: fs, OnlineWait: wait, DelayAfter: delay}
}

func idle(name string) Folder {
	return Folder{Name: name, Idle: true, Running: true, Online: "online", Version: "1.0.0", Process: oldRun, Run: oldRun}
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
	if e, _ := find(effs, SetState); e.State != items.Trial {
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
	s, ok := Applied(s, SwitchApplied, folder, oldRun, at)
	if !ok {
		t.Fatalf("switch of %s not taken: %+v", folder, s)
	}
	s.Arrived = true // its new run came at once
	return s
}

// onNew is the folder's service on the new version, with its verdict on the new run.
func onNew(f Folder) Folder { f.Version, f.Process, f.Run = "2.0.0", newRun, newRun; return f }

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
	if !slices.Equal(kinds(effs), []Kind{Passed, SetState, Finished}) || effs[1].State != items.InUse {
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
	if e.State != items.Bad {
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
	s, _ = Applied(s, ReturnApplied, "a", newRun, t0.Add(wait))
	if s.VersionFor("a", "1.0.0") != "1.0.0" {
		t.Fatalf("a is still to run the version that failed: %+v", s)
	}
	if _, effs := Step(s, obs(t0.Add(wait), a, idle("b"))); len(effs) != 0 {
		t.Fatalf("while the run of the version that failed goes on: %+v", effs)
	}
	if _, effs := Step(s, obs(t0.Add(wait), idle("a"), idle("b"))); !slices.Equal(kinds(effs), []Kind{Finished}) {
		t.Fatalf("effects %+v", effs)
	}
}

// What the way back makes of what is seen of a folder once its return was carried out.
func TestAReturnedFolderIsBackByARunOfThePreviousVersion(t *testing.T) {
	third := Run{PID: 3, Start: t0.Add(wait)}
	for name, c := range map[string]struct {
		see   func(*Folder)
		later time.Duration
		want  string // over, waits, again
	}{
		"the new run runs":                           {func(f *Folder) { f.Version, f.Process, f.Run = "1.0.0", third, newRun }, 0, "over"},
		"the new run has ended":                      {func(f *Folder) { f.Version, f.Running, f.Process, f.Run = "1.0.0", false, Run{}, third }, 0, "over"},
		"the run before still ends":                  {func(f *Folder) { f.Version = "1.0.0" }, 0, "waits"},
		"the run before is slow to end":              {func(f *Folder) { f.Version = "1.0.0" }, 2 * wait, "waits"},
		"it has ended, and the new one starts":       {func(f *Folder) { f.Version, f.Running, f.Process = "1.0.0", false, Run{} }, 0, "waits"},
		"no spec yet":                                {func(*Folder) {}, wait - time.Second, "waits"},
		"no spec in time":                            {func(*Folder) {}, wait, "again"},
		"started anew on the version that failed":    {func(f *Folder) { f.Process, f.Run = third, third }, wait, "again"},
		"held, not running":                          {func(f *Folder) { f.Held, f.Running, f.Process = true, false, Run{} }, 0, "over"},
		"held, still on the version that failed":     {func(f *Folder) { f.Held = true }, 0, "waits"},
		"nothing known of its runs":                  {func(f *Folder) { f.Version, f.Running, f.Process, f.Run = "1.0.0", false, Run{}, Run{} }, 0, "waits"},
		"the new run, seen by a warden started anew": {func(f *Folder) { f.Version, f.Process, f.Run = "1.0.0", third, Run{} }, 0, "over"},
	} {
		s, ok := Applied(State{Version: "2.0.0", Previous: "1.0.0", Stage: Back, Switched: []string{"a"}}, ReturnApplied, "a", newRun, t0)
		if !ok || !Due(s, obs(t0, idle("a"))).Equal(t0.Add(wait)) {
			t.Fatalf("%s: %+v, due %v", name, s, Due(s, obs(t0, idle("a"))))
		}
		f := onNew(idle("a"))
		c.see(&f)
		got := "waits"
		next, effs := Step(s, obs(t0.Add(c.later), f))
		if e, again := find(effs, Return); again && e.Folder == "a" && e.Version == "1.0.0" && e.Now == !f.Running {
			got = "again"
		} else if next.Over() {
			got = "over"
		} else if len(effs) != 0 {
			got = "other"
		}
		if got != c.want {
			t.Errorf("%s: %s, %+v, %+v", name, got, next, effs)
		}
		if got != "again" {
			continue
		}
		if _, effs := Step(next, obs(t0.Add(5*wait), f)); len(effs) != 0 {
			t.Errorf("%s: ordered twice: %+v", name, effs)
		}
		if next, ok = Applied(next, ReturnApplied, "a", newRun, t0.Add(5*wait)); !ok || len(next.Returning) != 1 || next.Returning[0].At.IsZero() {
			t.Errorf("%s: carried out again: %+v", name, next)
		}
	}
}

// A return ordered and not carried out is ordered again after a warden's restart; the
// new run of one carried out is waited for from then on.
func TestResumeGoesOnWithAWayBack(t *testing.T) {
	now := t0.Add(time.Hour)
	s := State{Version: "2.0.0", Previous: "1.0.0", Stage: Back, Switched: []string{"a"},
		Returning: []Returning{{Folder: "b", At: t0, Replaced: newRun}, {Folder: "c"}, {Folder: "gone", At: t0}}}
	r, effs := Resume(s, obs(now, onNew(idle("a")), onNew(idle("b")), onNew(idle("c"))))
	var ordered []string
	for _, e := range effs {
		if e.Kind == Return {
			ordered = append(ordered, e.Folder)
		}
	}
	if !slices.Equal(ordered, []string{"a", "c"}) || len(r.Returning) != 2 || !r.Returning[0].At.Equal(now) || !r.Returning[0].Replaced.Same(newRun) {
		t.Fatalf("ordered %v, %+v", ordered, r)
	}
	if !s.Returning[0].At.Equal(t0) {
		t.Error("the state given was changed")
	}
}

func TestCanaryThatDoesNotRunIsBadAndReturnsAtOnce(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.Running, a.Online, a.Idle = false, "down", false
	_, effs := Step(s, obs(t0.Add(wait), a))
	if e, _ := find(effs, SetState); e.State != items.Bad || e.Reason != ReasonDidNotRun {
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
	if e, _ := find(effs, SetState); e.State != items.Held || e.Reason != ReasonLimited {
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
	if e, _ := find(effs, SetState); e.State != items.Held || e.Reason != "remote_control_disabled" {
		t.Fatalf("effects %+v", effs)
	}
}

func TestCanaryWithASilentSessionHoldsTheVersion(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.HookSilent = true
	_, effs := Step(s, obs(t0.Add(time.Minute), a))
	if e, _ := find(effs, SetState); e.State != items.Held || e.Reason != ReasonNoHookSignal {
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
	s, _ = Applied(s, SwitchApplied, "b", oldRun, t0.Add(2*delay))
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
	if _, ok := Applied(s, SwitchApplied, "b", oldRun, t0); ok {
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
	if e, _ := find(effs, SetState); e.State != items.Verified {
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
	if e, ok := find(effs, SetState); !ok || e.State != items.InUse {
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
	} else if e, _ := find(effs, SetState); e.State != items.Bad {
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
	s = switched(t, s, "a", t0)
	later := obs(t0.Add(delay*2), idle("a"), busy)
	later.Immediate = true
	later.Folders[0] = onNew(later.Folders[0])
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

// The run that a switch replaces judges nothing, whatever it says; its limits, its
// need of a person and its silent sessions are the version's before.
func TestTheRunReplacedJudgesNothing(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	s = switched(t, s, "a", t0)
	for name, say := range map[string]func(*Folder){
		"online":        func(f *Folder) { f.Hook = true },
		"limited":       func(f *Folder) { f.Limited = true },
		"silent":        func(f *Folder) { f.HookSilent = true },
		"needs action":  func(f *Folder) { f.Online, f.Reason = "needs_action", "login_invalid" },
		"served":        func(f *Folder) { f.Online, f.Reason = "starting", ReasonAlreadyServed },
		"no run known":  func(f *Folder) { f.Run = Run{} },
		"no longer run": func(f *Folder) { f.Running, f.Online = false, "down" },
	} {
		for _, sent := range []bool{false, true} { // the keeper has the new spec
			a := idle("a")
			if sent {
				a.Version = "2.0.0"
			}
			say(&a)
			if s2, effs := Step(s, obs(t0.Add(wait-time.Second), a, idle("b"))); len(effs) != 0 || s2.Moving != "a" || !s2.At.Equal(t0) {
				t.Errorf("%s, sent %v: %+v %+v", name, sent, s2, effs)
			}
		}
	}
	// A run of the spec before is none of the version's, though it began later.
	a := idle("a")
	a.Process, a.Run, a.Hook = newRun, newRun, true
	if s2, effs := Step(s, obs(t0.Add(time.Minute), a, idle("b"))); len(effs) != 0 || s2.Stage != Canary {
		t.Errorf("a new run of the old version: %+v %+v", s2, effs)
	}
	// Online counts for the run that runs now alone.
	a = onNew(idle("a"))
	a.Hook, a.Process = true, Run{PID: 3}
	if s2, effs := Step(s, obs(t0.Add(time.Minute), a, idle("b"))); len(effs) != 0 || s2.Stage != Canary {
		t.Errorf("online of a run that ended: %+v %+v", s2, effs)
	}
}

// A run is known by the name of its start where both have one, whatever the clock was
// set to; against one that was stored without a name, by the time.
func TestARunIsKnownByTheNameOfItsStart(t *testing.T) {
	run := Run{PID: 7, Start: t0, Name: "boot-b:100"}
	for name, c := range map[string]struct {
		x    Run
		same bool
	}{
		"the clock set since":              {Run{PID: 7, Start: t0.Add(27 * time.Hour), Name: "boot-b:100"}, true},
		"another start at nearly the time": {Run{PID: 7, Start: t0.Add(time.Second / 2), Name: "boot-b:130"}, false},
		"stored without a name":            {Run{PID: 7, Start: t0.Add(time.Second / 2)}, true},
		"stored without, another time":     {Run{PID: 7, Start: t0.Add(2 * time.Second)}, false},
		"another process":                  {Run{PID: 8, Start: t0, Name: "boot-b:100"}, false},
	} {
		if run.Same(c.x) != c.same || c.x.Same(run) != c.same {
			t.Errorf("%s: same %v and %v, want %v", name, run.Same(c.x), c.x.Same(run), c.same)
		}
	}
}

// A new run that has ended goes on saying what its output showed.
func TestAnEndedNewRunIsJudged(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a"), idle("b")))
	s = switched(t, s, "a", t0)
	a := onNew(idle("a"))
	a.Running, a.Process, a.Online, a.Reason = false, Run{}, "needs_action", "remote_control_disabled"
	if _, effs := Step(s, obs(t0.Add(time.Minute), a, idle("b"))); len(effs) == 0 || effs[0].State != items.Held {
		t.Errorf("effects %+v", effs)
	}
	a.Online, a.Reason = "starting", ReasonAlreadyServed
	if s2, effs := Step(s, obs(t0.Add(wait), a, idle("b"))); len(effs) != 0 || !s2.At.Equal(t0.Add(wait)) {
		t.Errorf("%+v %+v", s2, effs)
	}
}

// A switch that no new run follows is taken back after the wait: the folders whose
// switch brings none take turns behind the others, and none keeps another waiting.
func TestFoldersWhoseSwitchBringsNoNewRunTakeTurnsBehindTheOthers(t *testing.T) {
	now := t0
	folders := []Folder{idle("a"), idle("b"), idle("c"), idle("d")}
	step := func(s State) (State, []Effect) { return Step(s, obs(now, folders...)) }
	s, _ := step(New("2.0.0", "1.0.0", t0))
	var order []string
	for range 7 {
		order = append(order, s.Moving)
		moving := s.Moving
		s = switched(t, s, moving, now)
		now = now.Add(wait)
		if moving == "c" {
			c := onNew(idle("c"))
			c.Hook = true
			folders[2] = c
		}
		var effs []Effect
		s, effs = step(s)
		if _, back := find(effs, TakenBack); back == (moving == "c") {
			t.Fatalf("%s: %+v", moving, effs)
		}
		if _, bad := find(effs, RolledBack); bad || slices.Contains(s.Switched, moving) != (moving == "c") {
			t.Fatalf("%s: %+v %+v", moving, s, effs)
		}
	}
	if want := []string{"a", "b", "c", "d", "a", "b", "d"}; !slices.Equal(order, want) {
		t.Errorf("ordered %v, want %v", order, want)
	}
	// One that is busy waits; the others whose switch was taken back do not wait for it.
	s.Moving, s.Again = "", []string{"a", "b"}
	folders[3].Idle = false
	if s, _ = step(s); s.Moving != "a" {
		t.Errorf("%+v", s)
	}
}

// A service before that is still ending, or a new one without a verdict, is no order
// that came to nothing: the wait begins anew.
func TestASwitchUnderWayIsNotTakenBack(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a")))
	s = switched(t, s, "a", t0)
	ending := idle("a")
	ending.Version = "2.0.0"
	unjudged := ending
	unjudged.Process = newRun
	for _, a := range []Folder{ending, unjudged} {
		if s2, effs := Step(s, obs(t0.Add(wait), a)); len(effs) != 0 || !s2.At.Equal(t0.Add(wait)) || s2.Replaced != oldRun {
			t.Errorf("%+v %+v", s2, effs)
		}
	}
	// Ended and held, as by a cause that its last run showed: no new one comes.
	ended := ending
	ended.Running, ended.Process, ended.Held, ended.Online, ended.Reason = false, Run{}, true, "needs_action", "remote_control_disabled"
	s2, effs := Step(s, obs(t0.Add(wait), ended, idle("b")))
	if _, back := find(effs, TakenBack); !back || s2.Moving != "b" {
		t.Errorf("%+v %+v", s2, effs)
	}
}

// Told once, though its switch is ordered again and again, and over with a new run.
func TestAFolderWhoseSwitchBringsNoNewRunIsToldLikeABusyOne(t *testing.T) {
	for _, immediate := range []bool{false, true} {
		at := func(now time.Time, fs ...Folder) Obs {
			o := obs(now, fs...)
			o.Immediate = immediate
			return o
		}
		s, _ := Step(New("2.0.0", "1.0.0", t0), at(t0, idle("a")))
		told := 0
		now := t0
		for ; now.Before(t0.Add(delay + time.Hour)); now = now.Add(time.Hour) {
			s = switched(t, s, "a", now)
			var effs []Effect
			s, effs = Step(s, at(now.Add(wait), idle("a")))
			if e, ok := find(effs, Delayed); ok && e.Folder == "a" {
				told++
			}
			if _, over := find(effs, Undelayed); over {
				t.Fatalf("over at %v", now)
			}
		}
		if told != 1 {
			t.Errorf("immediate %v: told %d times", immediate, told)
		}
		s = switched(t, s, "a", now)
		s, effs := Step(s, at(now.Add(time.Minute), onNew(idle("a"))))
		if _, over := find(effs, Undelayed); !over || len(s.Delayed)+len(s.Again) != 0 {
			t.Errorf("immediate %v: with a new run %+v %+v", immediate, s, effs)
		}
	}
}

func TestImmediateModeTriesAnOrdinaryFolderWithASessionFirstBusyOrNot(t *testing.T) {
	entry, busy := idle("entry"), idle("b")
	entry.Entry, entry.Sessions = true, true
	busy.Idle, busy.Sessions = false, true
	o := obs(t0, entry, idle("a"), busy)
	o.Immediate = true
	if s, _ := Step(New("2.0.0", "1.0.0", t0), o); s.Moving != "b" {
		t.Fatalf("state %+v", s)
	}
}

// After a restart of the warden the run replaced still judges nothing.
func TestResumeKeepsTheRunReplaced(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a")))
	s = switched(t, s, "a", t0)
	ending := idle("a")
	ending.Version, ending.Hook = "2.0.0", true
	r, _ := Resume(s, obs(t0.Add(time.Hour), ending))
	if r.Replaced != oldRun {
		t.Fatalf("%+v", r)
	}
	if r, effs := Step(r, obs(t0.Add(time.Hour), ending)); len(effs) != 0 || r.Moving != "a" {
		t.Errorf("%+v %+v", r, effs)
	}
	// One whose spec never went out is dropped with it.
	if r, _ = Resume(s, obs(t0.Add(time.Hour), idle("a"))); r.Moving != "" || r.Replaced != (Run{}) {
		t.Errorf("%+v", r)
	}
}

// A new run that comes late has the whole wait, once: a later one does not begin it
// anew.
func TestTheWaitCountsFromTheFirstNewRun(t *testing.T) {
	s, _ := Step(New("2.0.0", "1.0.0", t0), obs(t0, idle("a")))
	s, _ = Applied(s, SwitchApplied, "a", oldRun, t0)
	came := t0.Add(wait - time.Second)
	a := onNew(idle("a"))
	a.Online = "starting"
	s, effs := Step(s, obs(came, a))
	if len(effs) != 0 || !s.At.Equal(came) {
		t.Fatalf("%+v %+v", s, effs)
	}
	a.Process, a.Run = Run{PID: 3}, Run{PID: 3}
	if s, effs = Step(s, obs(came.Add(wait-time.Second), a)); len(effs) != 0 || !s.At.Equal(came) {
		t.Fatalf("%+v %+v", s, effs)
	}
	if s, _ = Step(s, obs(came.Add(wait), a)); s.Stage != Back {
		t.Fatalf("%+v", s)
	}
}

// Another warden can read the start of the same process a little apart.
func TestARunIsKnownByItsProcessThoughItsStartIsReadALittleApart(t *testing.T) {
	near, reused := oldRun, oldRun
	near.Start, reused.Start = near.Start.Add(500*time.Millisecond), reused.Start.Add(time.Hour)
	if !near.Same(oldRun) || reused.Same(oldRun) || newRun.Same(oldRun) || (Run{Start: t0}).Same(Run{Start: t0.Add(500 * time.Millisecond)}) {
		t.Error("runs are told apart wrongly")
	}
}

// together is a rollout that the user asked for in folder, whose first folder, a, passed.
func together(t *testing.T, asker string, fs ...Folder) State {
	t.Helper()
	s := New("2.0.0", "1.0.0", t0)
	s.Now, s.By = true, &switchlog.Asker{Folder: asker}
	o := obs(t0, fs...)
	o.Immediate = true
	s, _ = Step(s, o)
	s = switched(t, s, "a", t0)
	s.Stage, s.First = Rolling, "a"
	s.unmove()
	return s
}

func ordered(effs []Effect, k Kind) (out []string) {
	for _, e := range effs {
		if e.Kind == k {
			out = append(out, e.Folder)
		}
	}
	return out
}

func TestTheFolderThatAskedTriesTheVersionOnlyWhereNoOtherCan(t *testing.T) {
	for _, c := range []struct {
		fs   []Folder
		want string
	}{{[]Folder{idle("a"), idle("b")}, "b"}, {[]Folder{idle("a"), held("b")}, "a"}, {[]Folder{idle("a")}, "a"}} {
		s := New("2.0.0", "1.0.0", t0)
		s.Now, s.By = true, &switchlog.Asker{Folder: "a"}
		o := obs(t0, c.fs...)
		o.Immediate = true
		if s, _ = Step(s, o); s.Moving != c.want {
			t.Errorf("%d folders: %q tries it, want %q", len(c.fs), s.Moving, c.want)
		}
	}
}

func TestTheOthersAreOrderedTogetherOnlyWhereTheUserAskedAndNothingStandsAgainstIt(t *testing.T) {
	a, b, c, d := onNew(idle("a")), idle("b"), idle("c"), idle("d")
	b.Idle = false
	for name, x := range map[string]struct {
		now, immediate, later bool
		want                  []string
	}{
		"asked for":            {true, true, false, []string{"b", "c"}},
		"a job runs":           {true, false, true, nil},
		"restarts at once":     {false, true, false, []string{"b"}},
		"by itself, once idle": {false, false, false, []string{"c"}},
	} {
		s := together(t, "d", idle("a"), b, c, d)
		s.Now = x.now
		o := obs(t0, a, b, c, d)
		o.Immediate, o.Later = x.immediate, x.later
		if _, effs := Step(s, o); !slices.Equal(ordered(effs, Switch), x.want) {
			t.Errorf("%s: ordered %q, want %q", name, ordered(effs, Switch), x.want)
		}
	}
}

// One fails while another's switch is not carried out yet: that is cancelled, and those
// that run the version go back.
func TestAFailureCancelsWhatIsStillOrdered(t *testing.T) {
	s := together(t, "", idle("a"), idle("b"), idle("c"))
	a, b, c := onNew(idle("a")), onNew(idle("b")), idle("c")
	o := obs(t0, a, idle("b"), c)
	o.Immediate = true
	s, _ = Step(s, o)
	s, _ = Applied(s, SwitchApplied, "b", oldRun, t0)
	b.Online, b.Reason = "needs_action", "login_invalid"
	o = obs(t0, a, b, c)
	o.Immediate = true
	s, effs := Step(s, o)
	if s.Stage != Back || !slices.Equal(ordered(effs, Cancel), []string{"c"}) || !slices.Equal(ordered(effs, Return), []string{"a", "b"}) || s.AnyJudged() {
		t.Errorf("%+v, %+v", s, effs)
	}
	if _, ok := Applied(s, SwitchApplied, "c", oldRun, t0); ok {
		t.Error("a switch carried out after the failure is taken")
	}
}

// A folder of those switched together that is turned off or held meanwhile holds nothing
// up; one that cannot reach the backend while another can is judged.
func TestTheOthersSwitchedTogetherAreJudgedEachByItself(t *testing.T) {
	s := together(t, "", idle("a"), idle("b"), idle("c"))
	a := onNew(idle("a"))
	o := obs(t0, a, idle("b"), idle("c"))
	o.Immediate = true
	s, _ = Step(s, o)
	s, _ = Applied(s, SwitchApplied, "b", oldRun, t0)
	b := onNew(idle("b"))
	b.Online, b.Reason = "down", ReasonUnreachable
	o = obs(t0, a, b, held("c"))
	o.Immediate = true
	s, effs := Step(s, o)
	if len(s.Together) != 1 || !slices.Equal(ordered(effs, Cancel), []string{"c"}) || !Judging(s, o) || Due(s, o) != t0.Add(wait) {
		t.Fatalf("%+v, %+v, due %v", s, effs, Due(s, o))
	}
	o.Now = t0.Add(wait)
	if s, _ = Step(s, o); s.Stage != Back || s.Reason != ReasonNotOnline {
		t.Errorf("unreachable alone: %+v", s)
	}
}

// The run that a switch replaces says nothing of any of the folders switched together.
func TestTheRunReplacedJudgesNoneOfThoseSwitchedTogether(t *testing.T) {
	s := together(t, "", idle("a"), idle("b"), idle("c"))
	a := onNew(idle("a"))
	at := func(now time.Time, fs ...Folder) Obs { o := obs(now, fs...); o.Immediate = true; return o }
	s, _ = Step(s, at(t0, a, idle("b"), idle("c")))
	for _, f := range []string{"b", "c"} {
		s, _ = Applied(s, SwitchApplied, f, oldRun, t0)
	}
	ends := idle("b")
	ends.Version = "2.0.0" // the run before, online, with the new spec
	s, _ = Step(s, at(t0.Add(time.Minute), a, ends, onNew(idle("c"))))
	if len(s.Together) != 1 || s.Together[0].Folder != "b" || s.Together[0].Arrived {
		t.Fatalf("%+v", s.Together)
	}
	// After a restart of the warden its wait begins anew; one whose service has not the
	// version's spec is ordered again.
	later := t0.Add(time.Hour)
	if r, effs := Resume(s, at(later, a, ends, onNew(idle("c")))); len(r.Together) != 1 || !r.Together[0].At.Equal(later) || len(effs) != 0 {
		t.Errorf("resumed: %+v, %+v", r.Together, effs)
	}
	if r, effs := Resume(s, at(later, a, idle("b"), onNew(idle("c")))); len(r.Together) != 0 || slices.Contains(r.Switched, "b") || !slices.Equal(ordered(effs, Cancel), []string{"b"}) {
		t.Errorf("resumed without the spec: %+v, %+v", r, effs)
	}
	if len(s.Together) != 1 || !s.Together[0].At.Equal(t0) {
		t.Errorf("the state before was changed: %+v", s.Together)
	}
	// Turned off, it is not waited for.
	if s, _ = Step(s, at(later, a, onNew(idle("c")))); !s.Over() {
		t.Errorf("removed: %+v", s)
	}
}

// Asked for while it waits for idle: in the rollout it goes with the others, and the folder
// that asked does not try the version where another can.
func TestASwitchThatWaitsWhenTheUserAsksGoesWithTheOthers(t *testing.T) {
	a, b, c := idle("a"), idle("b"), idle("c")
	s := New("2.0.0", "1.0.0", t0)
	s.Moving, s.Now, s.By = "a", true, &switchlog.Asker{Folder: "a"}
	o := obs(t0, a, b, c)
	o.Immediate = true
	first, effs := Step(s, o)
	if first.Moving != "b" || !slices.Equal(ordered(effs, Cancel), []string{"a"}) {
		t.Errorf("the first folder: %+v, %+v", first, effs)
	}
	if again, effs := Step(first, o); again.Moving != "b" || len(effs) != 0 {
		t.Errorf("ordered again: %+v", effs)
	}
	s = together(t, "", a, b, c)
	s.Moving = "b"
	o = obs(t0, onNew(a), b, c)
	o.Immediate = true
	if s, effs = Step(s, o); s.Moving != "" || !slices.Equal(ordered(effs, Cancel), []string{"b"}) || !slices.Equal(ordered(effs, Switch), []string{"b", "c"}) {
		t.Errorf("the others: %+v, %+v", s, effs)
	}
	if p, effs := Pause(s); len(p.Together) != 0 || !slices.Equal(ordered(effs, Cancel), []string{"b", "c"}) {
		t.Errorf("paused: %+v, %+v", p, effs)
	}
}

// Only a verdict that is to come soon is one to wait for.
func TestJudgingLeavesOutWhatCanLast(t *testing.T) {
	base := together(t, "", idle("a"), idle("b"), idle("c"))
	base.Together = []Moved{{Folder: "b", At: t0, Replaced: oldRun}}
	base.Switched = append(base.Switched, "b")
	for name, change := range map[string]func(*State, *Folder){
		"soon":                   func(*State, *Folder) {},
		"held for another cause": func(_ *State, f *Folder) { f.HeldElsewhere = true },
		"still served":           func(_ *State, f *Folder) { f.Online, f.Reason = "down", ReasonAlreadyServed },
		"not restarted before":   func(s *State, _ *Folder) { s.Again = []string{"b"} },
		"on the way back":        func(s *State, _ *Folder) { s.Stage = Back },
		"no network":             func(_ *State, f *Folder) { f.Online, f.Reason = "down", ReasonUnreachable },
	} {
		s, b := clone(base), onNew(idle("b"))
		change(&s, &b)
		a := onNew(idle("a"))
		if name == "no network" {
			a.Online = "down"
		}
		if got := Judging(s, obs(t0, a, b)); got != (name == "soon") {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Every service was started on the version together with a new nestbox: each is judged by
// its own run, but for a held one and one that the keeper starts with another version.
func TestEveryServiceStartedTogetherIsJudged(t *testing.T) {
	s := New("2.0.0", "1.0.0", t0)
	s.Stage, s.All, s.Switched = Rolling, true, []string{"a"}
	if s.VersionFor("x", "1.0.0") != "2.0.0" {
		t.Error("a folder is not given the version")
	}
	off := onNew(held("b"))
	off.Running = false
	s, _ = Resume(s, obs(t0, onNew(idle("a")), off, onNew(idle("c")), idle("d")))
	if s.All || !slices.Equal(s.Switched, []string{"a", "c"}) || len(s.Together) != 2 || !s.Together[1].At.Equal(t0) {
		t.Errorf("%+v", s)
	}
}
