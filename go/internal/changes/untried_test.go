package changes_test

import (
	"testing"
	"time"

	"nestbox/internal/changes"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

// untried is a world whose keeper waits before it starts a service again, and tells when a
// run began.
func untried(t *testing.T) *world {
	t.Helper()
	w := newWorldWith(t, "", &others{spec: true})
	w.Keeper.Delays, w.Keeper.Clock = true, w.Clock.Now
	return w
}

// ends has web's service end by itself n times, and wait for its next start after the last.
func (w *world) ends(n int) {
	w.T.Helper()
	for i := range n {
		if i > 0 && !w.Keeper.Again("web") {
			w.T.Fatal("web does not wait for its next start")
		}
		w.Settle()
		w.Keeper.Exit("web", 1)
		w.Settle()
	}
}

func (w *world) online(folder string) {
	w.o.c.Publish(facts.SetOnline(ipc.Folder(folder), facts.Verdict{State: "online"}))
	w.Settle()
}

// capacity checks whether web has the capacity 8 of confirmCapacity, or fell back once.
func (w *world) capacity(when string, stays bool) {
	w.T.Helper()
	v, fell := keyCapacity.For(w.o.c.Settings(), "web"), len(w.EventsOf("settings_rolled_back"))
	if stays != (v.Set && v.V == 8) || stays != (fell == 0) || fell > 1 {
		w.T.Fatalf("%s: the capacity is %+v, fallen back %d times", when, v, fell)
	}
}

// with checks that web's service runs with the capacity, or does not run.
func (w *world) with(capacity string) {
	w.T.Helper()
	p, _ := w.W.Facts().Service(ipc.Folder("web"))
	specs, _, _ := w.Keeper.State()
	args, got := specs[ipc.Folder("web")].Args, ""
	if p.State == ipc.StateRunning && len(args) > 0 {
		got = args[len(args)-1]
	}
	if got != capacity {
		w.T.Fatalf("web runs with the capacity %q, want %q: %+v", got, capacity, p)
	}
}

const aWait = 3*time.Minute + time.Second

// A service that ended again and again waits for its next start: new start options end the
// wait, and are kept once it came online with them.
func TestNewStartOptionsStartAServiceThatWaitsForItsNextStart(t *testing.T) {
	t.Parallel()
	w := untried(t)
	w.ends(6)
	w.Advance(7 * time.Second)
	w.with("")
	w.confirmCapacity()
	w.Settle()
	w.with("8")
	w.Advance(time.Minute)
	w.online("web")
	w.Advance(10 * time.Minute)
	w.capacity("ten minutes later", true)
}

// A setting that reaches every folder starts each of them that waits.
func TestASettingOfEveryFolderStartsThoseThatWaitForTheirNextStart(t *testing.T) {
	t.Parallel()
	w := untried(t)
	w.ends(6)
	w.Keeper.Exit(core.EntryFolder, 1)
	w.Settle()
	w.confirmByCode(w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "defaults.spawn", Value: "worktree"})))
	w.Settle()
	for _, f := range []string{core.EntryFolder, "web"} {
		if w.Keeper.PID(f) == 0 {
			t.Errorf("%s was not started", f)
		}
	}
}

// Options that stop a service which waited are put back as any others: by its failed starts,
// or by the time since the first.
func TestStartOptionsThatStopAServiceWhichWaitedFallBack(t *testing.T) {
	t.Parallel()
	w := untried(t)
	w.ends(6)
	w.confirmCapacity()
	w.ends(2)
	w.capacity("after two failed starts", true)
	w.Keeper.Again("web")
	w.ends(1)
	w.capacity("after three", false)

	w = untried(t)
	w.ends(6)
	w.confirmCapacity()
	w.ends(1)
	w.Advance(aWait - 2*time.Second)
	w.capacity("before the time is over", true)
	w.Advance(2 * time.Second)
	w.capacity("after it", false)
}

// Nothing is judged while a hold keeps the service off. The wait begins with its first start.
func TestStartOptionsOfAHeldFolderAreJudgedFromItsFirstStart(t *testing.T) {
	t.Parallel()
	for name, restarts := range map[string]bool{"one warden": false, "another warden meanwhile": true} {
		for _, comes := range []bool{true, false} {
			w := untried(t)
			w.o.c.Services().Hold(ipc.Folder("web"), "login_invalid")
			w.Settle()
			w.ends(1)
			w.confirmCapacity()
			w.Advance(5 * time.Minute)
			w.with("")
			if restarts {
				w.Restart()
			}
			w.Advance(5 * time.Minute)
			w.capacity(name+", while it is held", true)
			w.o.c.Services().Release(ipc.Folder("web"), "login_invalid")
			w.Settle()
			w.with("8")
			w.Advance(aWait - 2*time.Second)
			w.capacity(name+", before a full wait", true)
			if comes {
				w.online("web")
			}
			w.Advance(10 * time.Minute)
			w.capacity(name+", after it", comes)
		}
	}
}

// A start that the system refuses is one with the new options, though the service never runs.
func TestStartOptionsWithWhichTheSystemStartsNothingFallBack(t *testing.T) {
	t.Parallel()
	w := untried(t)
	w.ends(1)
	w.Keeper.RefusesStarts = true
	w.confirmCapacity()
	for range 2 {
		w.Settle()
		w.capacity("before the third refused start", true)
		w.Keeper.Again("web")
	}
	w.Settle()
	w.capacity("after it", false)
	if ev := w.EventsOf("settings_rolled_back"); ev[0].Fields["reason"] != "the service stopped 3 times, the last time its program could not be started" {
		t.Errorf("the reason is %q", ev[0].Fields["reason"])
	}

	w = untried(t)
	w.Keeper.RefusesStarts = true
	w.confirmCapacity()
	w.Advance(time.Minute)
	w.Restart()
	w.Advance(aWait - time.Minute - 2*time.Second)
	w.capacity("before a full wait since the one refused start", true)
	w.Advance(2 * time.Second)
	w.capacity("after it", false)
}

// A warden that comes while the service runs with the new options counts from that start:
// one the warden before saw, or one that nobody did.
func TestTheWaitForNewStartOptionsGoesOnWithTheNextWarden(t *testing.T) {
	t.Parallel()
	w := untried(t)
	w.ends(1)
	w.confirmCapacity()
	w.Advance(time.Minute)
	w.Restart()
	w.Advance(aWait - time.Minute - 2*time.Second)
	w.capacity("before a full wait", true)
	w.Advance(2 * time.Second)
	w.capacity("after it", false)

	w = untried(t)
	w.o.c.Services().Hold(ipc.Folder("web"), "login_invalid")
	w.Settle()
	w.ends(1)
	w.confirmCapacity()
	w.Advance(10 * time.Minute)
	w.W.Close()
	m, _ := w.Keeper.Last(ipc.TypeSetState)
	m.Holds = nil // as if the hold had ended just before the warden did
	if err := w.Keeper.Send(m); err != nil {
		t.Fatal(err)
	}
	w.Clock.Advance(time.Minute)
	w.Restart()
	w.with("8")
	w.capacity("a minute after the start", true)
	w.Advance(aWait - time.Minute - 2*time.Second)
	w.capacity("before a full wait since the start", true)
	w.Advance(2 * time.Second)
	w.capacity("after it", false)
}

// While the launch spec cannot be built the service starts with the options of before, if at
// all, and that says nothing of the new ones.
func TestStartOptionsAreNotJudgedWhileTheServiceCannotStartWithThem(t *testing.T) {
	t.Parallel()
	w := untried(t)
	w.ends(1)
	w.o.spec = false
	w.confirmCapacity()
	for range 4 {
		w.Advance(5 * time.Minute)
		w.Keeper.Again("web")
		w.ends(1)
	}
	w.capacity("while it cannot start with them", true)
	w.o.spec = true
	w.o.c.Services().InvalidateSpecs()
	w.Settle()
	w.Keeper.Again("web")
	w.Settle()
	w.with("8")
	w.Advance(aWait)
	w.capacity("a full wait after the first start with them", false)
}

// The service that new start options replace can still be found online while it ends: that
// says nothing of them.
func TestTheServiceBeforeComingOnlineKeepsNoStartOptions(t *testing.T) {
	t.Parallel()
	w := untried(t)
	w.Keeper.Lingers = true
	p, _ := w.W.Facts().Service(ipc.Folder("web"))
	w.confirmCapacity()
	w.Settle()
	w.o.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "online", Run: facts.RunOf(p)}))
	w.Settle()
	w.Keeper.EndStopped()
	w.Settle()
	w.with("8")
	w.o.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "starting"}))
	w.Advance(aWait)
	w.capacity("never online with them", false)
}
