package claude

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

// lookWith makes a look during which meanwhile happens, before the site answers.
func (e *env) lookWith(meanwhile func()) *api.ClaudeVersions {
	e.T.Helper()
	release, done := e.site.Hold("/latest"), false
	e.m.Look(func() { done = true })
	meanwhile()
	release()
	e.Settle()
	if !done {
		e.T.Fatal("not told of the end")
	}
	return e.m.Versions()
}

// What is asked for while a look is under way is carried out once it has ended.
func TestWhatIsAskedForDuringALookIsNotLost(t *testing.T) {
	t.Parallel()
	off := setup{world: func(w *world) { w.update = "claude = \"off\"\n" }}
	w := newEnv(t, off)
	w.publish(newV)
	told := &[]string{}
	w.lookWith(func() { w.m.Want(newV, nil, func() {}, func(why string) { *told = append(*told, why) }) })
	w.Signal("a", "c1", "SessionStart", nil)
	onlyTold(t, "one that wants a version", told, "")
	if v := w.w.c.Facts().ClaudeInUse(); v != newV {
		t.Errorf("in use %q", v)
	}
	none := newEnv(t, off)
	none.publish(oldV)
	told = &[]string{}
	none.lookWith(func() { none.m.Want(newV, nil, func() {}, func(why string) { *told = append(*told, why) }) })
	onlyTold(t, "with none that will do", told, "the newest on the channel")

	n := newEnv(t, off)
	n.publish(newV)
	n.lookWith(func() {
		req, err := api.NewRequest(coredecl.OpUpdateNw, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.TTY = true
		n.W.Request(coretest.Terminal(), req, func(api.Response) {})
	})
	if n.m.ro.Over() || n.m.ro.Version != newV {
		t.Errorf("update run during a look: %+v", n.m.ro)
	}
}

// A look says of a version what is known of it, and is none while a rollout is under way.
func TestALookSaysWhatStandsAgainstTheVersion(t *testing.T) {
	t.Parallel()
	bad := newEnv(t, setup{world: func(w *world) {
		w.update, w.rows = "claude = \"off\"\n", []string{`('` + newV + `', 'bad', 'not_online', '', 0, 0)`}
	}})
	bad.publish(newV)
	if v := bad.lookWith(func() {}); v.Outcome != api.OutcomeBad || v.Reason != "not_online" || bad.versionState(newV) != items.Bad {
		t.Errorf("one that failed here: %+v", v)
	}
	low := newEnv(t, setup{world: func(w *world) { w.update = "claude = \"off\"\n" }})
	low.publish(newV)
	if o, r := low.m.foundOnly(newV, "2.1.400"); o != api.OutcomeRefused || r != api.ReasonBelowMinimum {
		t.Errorf("below the minimum: %s, %s", o, r)
	}
	busy := newEnv(t, setup{world: func(w *world) { w.busy["a"], w.busy["b"], w.busy[core.EntryFolder] = true, true, true }})
	busy.publish(newV)
	busy.updateNow()
	hits, ran := busy.site.Hits("/latest"), false
	busy.m.Look(func() { ran = true })
	busy.Settle()
	if !ran || busy.site.Hits("/latest") != hits || busy.m.Versions().Outcome != api.OutcomeSwitching {
		t.Errorf("during a rollout: told %v, %d requests, %+v", ran, busy.site.Hits("/latest")-hits, busy.m.Versions())
	}
}

// Once the first folder has proved the version, the switch ends with the last folder and
// not with the wait for the one that is switched.
func TestTheRolloutAfterTheFirstFolderNamesTheFoldersItWaitsFor(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{folders: []string{"a", "b", "c"}, world: func(w *world) { w.busy["c"], w.late = true, true }})
	e.publish(newV)
	e.updateNow()
	for range 60 {
		if e.m.ro.Stage == rollout.Rolling {
			s := e.m.Versions().Switch
			if s == nil || s.EndsAt != "" || s.WaitingFor != "idle" || !slices.Contains(s.Folders, "c") {
				t.Fatalf("%+v; rollout %+v", s, e.m.ro)
			}
		}
		e.Advance(5 * time.Second)
	}
	if e.m.ro.Stage != rollout.Rolling {
		t.Fatalf("rollout %+v", e.m.ro)
	}
	e.m.ro.Moving, e.m.ro.At = "b", e.Clock.Now()
	if s := e.m.Versions().Switch; s.EndsAt != "" || s.WaitingFor != "idle" || !slices.Equal(s.Folders, []string{"c"}) {
		t.Errorf("while another is switched: %+v", s)
	}
}

// No service is switched while a job of another module runs, idle or not, and the form says
// for which one it waits.
func TestASwitchWaitsForTheOthersJobsAndSaysForWhich(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.w.jobs.Set("login_renewal", true)
	e.publish(newV)
	e.updateNow()
	e.Settle()
	s := e.m.Versions().Switch
	if e.exeOf("a") != e.Layout.ClaudeExe(oldV) || s == nil || s.WaitingFor != "login_renewal" || len(s.Folders) != 0 {
		t.Fatalf("a runs %s, %+v", e.exeOf("a"), s)
	}
	e.w.jobs.Set("login_renewal", false)
	e.Settle()
	if s := e.m.Versions().Switch; e.exeOf("a") != e.Layout.ClaudeExe(newV) || s == nil || s.WaitingFor != "" || s.EndsAt == "" {
		t.Errorf("after it a runs %s, %+v", e.exeOf("a"), s)
	}
}

// The folder is picked when the job has ended, among those that are idle then.
func TestAFolderThatIsBusyAfterTheJobIsNotWaitedForAlone(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.w.jobs.Set("login_renewal", true)
	e.publish(newV)
	e.updateNow()
	e.Settle()
	e.w.setBusy("a", true)
	e.w.jobs.Set("login_renewal", false)
	e.Settle()
	if e.exeOf("b") != e.Layout.ClaudeExe(newV) || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Errorf("a runs %s, b %s; rollout %+v", e.exeOf("a"), e.exeOf("b"), e.m.ro)
	}
}

// A service on a version that failed goes back during a job of another module too: its end
// cuts none short. One at work is waited for, and the form names it and not the job.
func TestTheWayBackWaitsForNoJob(t *testing.T) {
	t.Parallel()
	for _, busy := range []bool{false, true} {
		e := newEnv(t, setup{world: func(w *world) { w.bad[newV] = "down" }})
		e.publish(newV)
		e.updateNow()
		e.Settle()
		if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
			t.Fatalf("a runs %s", e.exeOf("a"))
		}
		e.w.jobs.Set("login_renewal", true)
		e.w.setBusy("a", busy)
		e.Advance(2 * api.OnlineWait)
		if back := e.exeOf("a") == e.Layout.ClaudeExe(oldV); back == busy || e.versionState(newV) != items.Bad {
			t.Errorf("busy %v: back %v, the version is %s", busy, back, e.versionState(newV))
		}
		if !busy {
			continue
		}
		if s := e.m.Versions().Switch; s == nil || s.Stage != "rollback" || s.WaitingFor != "idle" || !slices.Equal(s.Folders, []string{"a"}) {
			t.Errorf("while a is at work: %+v", s)
		}
		e.w.setBusy("a", false)
		e.Settle()
		if e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
			t.Error("idle, it still waits for the job")
		}
	}
}
