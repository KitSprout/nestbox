package claude

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/versions/items"
)

// freshV is a verified version that never ran on this host.
const freshV = "2.1.352"

func withFresh(w *world) {
	w.rows = append(w.rows, `('`+freshV+`', 'verified', '', '`+sum(content(freshV))+`', 0, 0)`)
}

func TestAnUnverifiedVersionIsNeverStartedEvenWhenAServiceCrashes(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{claude: func(c core.Core, exe string) (claudecliClaude, error) {
		return standIn(t, c, "2.1.349") // the downloaded version does not verify
	}})
	e.publish(newV)
	e.updateNow()
	if e.versionState(newV) != items.Refused {
		t.Fatalf("state %q", e.versionState(newV))
	}
	// The new version's executable is on the host, unverified.
	if _, err := os.Stat(e.Layout.ClaudeExe(newV)); err != nil {
		t.Fatal(err)
	}
	// A service killed by the system restarts on the verified version.
	e.Keeper.Exit("a", -1)
	e.Keeper.Exit("b", 1)
	e.Settle()
	for _, f := range []string{"a", "b"} {
		p, _ := e.W.Facts().Service(ipc.Folder(f))
		if p.State != ipc.StateRunning || e.exeOf(f) != e.Layout.ClaudeExe(oldV) || e.W.Facts().ClaudeVersion(ipc.Folder(f)) != oldV {
			t.Fatalf("%s: state %q exe %q version %q", f, p.State, e.exeOf(f), e.W.Facts().ClaudeVersion(ipc.Folder(f)))
		}
	}
}

func TestOffModeRepairsOntoAVersionThatRanHereNeverANeverRunOne(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(l layout.Layout) {
		plant(t, l, ranV, content(ranV))
		plant(t, l, freshV, content(freshV))
	}, world: func(w *world) { withRan(w); withFresh(w); w.update = "claude = \"off\"\n" }})
	breakOld(t, e.Layout) // the release site does not have it: no download
	e.Advance(executableCheckInterval)
	for _, f := range []string{core.EntryFolder, "a", "b"} {
		if e.exeOf(f) != e.Layout.ClaudeExe(ranV) {
			t.Fatalf("%s runs %q", f, e.exeOf(f))
		}
	}
	if e.versionState(freshV) != items.Verified {
		t.Fatalf("the never-run version is %q", e.versionState(freshV))
	}
}

func TestWithNothingUsableAutoModeUsesAVerifiedNeverRunVersionAndOffModeDoesNot(t *testing.T) {
	t.Parallel()
	for _, off := range []bool{false, true} {
		e := newEnv(t, setup{before: func(l layout.Layout) { plant(t, l, freshV, content(freshV)) },
			world: func(w *world) {
				withFresh(w)
				if off {
					w.update = "claude = \"off\"\n"
				}
			}})
		breakOld(t, e.Layout)
		e.Advance(executableCheckInterval)
		if !off {
			if e.exeOf("a") != e.Layout.ClaudeExe(freshV) || e.versionState(freshV) != items.InUse ||
				len(e.W.Holds(ipc.Folder("a"))) != 0 {
				t.Fatalf("auto: a %q state %q holds %+v", e.exeOf("a"), e.versionState(freshV), e.W.Holds(ipc.Folder("a")))
			}
			continue
		}
		if e.exeOf("a") == e.Layout.ClaudeExe(freshV) || len(e.W.Holds(ipc.Folder("a"))) != 1 ||
			len(e.EventsOf("claude_unavailable")) != 1 {
			t.Fatalf("off: a %q holds %+v events %+v", e.exeOf("a"), e.W.Holds(ipc.Folder("a")), e.EventsOf("claude_unavailable"))
		}
	}
}

func TestTheBriefOfflineSwitchIsADeclaredLimit(t *testing.T) {
	d := decl.New(items.Module)
	(&Part{}).Declare(d)
	if !slices.ContainsFunc(d.Limits(), func(l decl.Limit) bool { return l.Name == "folder_offline_while_switching" }) {
		t.Fatalf("limits %+v", d.Limits())
	}
}

func TestAVersionBelowTheMinimumGivesNoServiceAnExecutableAndRecordsOneEvent(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.installV = "2.1.338" }, before: func(l layout.Layout) {
		plant(t, l, "2.1.338", content("2.1.338"))
	}})
	for _, f := range []string{core.EntryFolder, "a", "b"} {
		if exe := e.exeOf(f); exe != "" {
			t.Fatalf("%s is given %q", f, exe)
		}
	}
	evs := e.EventsOf("claude_unavailable")
	if len(evs) != 1 || evs[0].State != "open" || !strings.Contains(evs[0].What, "2.1.338") ||
		!strings.Contains(evs[0].What, "2.1.339") || evs[0].ToDo != "Run 'nestbox update run' to take a newer version." {
		t.Fatalf("events %+v (install changes nothing here; update run takes a newer version)", evs)
	}
	if cc, _ := e.w.c.Status().Host["claude_code"].Value.(*api.ClaudeVersions); cc == nil || cc.State != "unavailable" {
		t.Fatalf("status %+v", cc)
	}
	// Time passing adds no second event.
	e.Advance(2 * installLookInterval)
	if n := len(e.EventsOf("claude_unavailable")); n != 1 {
		t.Fatalf("%d events", n)
	}
}

func TestAVersionAtTheMinimumIsGivenToTheServicesAndRecordsNoEvent(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.installV = "2.1.339" }, before: func(l layout.Layout) {
		plant(t, l, "2.1.339", content("2.1.339"))
	}})
	if e.exeOf("a") != e.Layout.ClaudeExe("2.1.339") || len(e.EventsOf("claude_unavailable")) != 0 {
		t.Fatalf("exe %q events %+v", e.exeOf("a"), e.EventsOf("claude_unavailable"))
	}
}

// Below the minimum no service starts: every folder is held with the reason
// status shows, a folder added later as well, so the keeper starts none
// again even with a launch spec from before.
func TestAVersionBelowTheMinimumHoldsEveryFolderAlsoOneAddedLater(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.installV = "2.1.338"; w.list = []string{} }, before: func(l layout.Layout) {
		plant(t, l, "2.1.338", content("2.1.338"))
	}})
	held := func(f string) bool {
		for _, h := range e.W.Holds(ipc.Folder(f)) {
			if h.Module == items.Module && h.Reason == holdUnavailable {
				return true
			}
		}
		return false
	}
	for _, f := range []string{core.EntryFolder, "a", "b"} {
		if !held(f) {
			t.Fatalf("%s not held: %+v", f, e.W.Holds(ipc.Folder(f)))
		}
	}
	e.w.c.Publish(facts.SetEnabled("c", true))
	e.Settle()
	if !held("c") {
		t.Fatalf("a folder added later is not held: %+v", e.W.Holds(ipc.Folder("c")))
	}
}

// Below the minimum, a newer version still rolls out: the hold of the
// minimum does not keep a folder from being the canary, and each folder's
// hold ends as it moves to the new version.
func TestAVersionAboveTheMinimumRollsOutAndEndsTheHolds(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.installV = "2.1.338" }, before: func(l layout.Layout) {
		plant(t, l, "2.1.338", content("2.1.338"))
	}})
	e.publish(newV)
	e.updateNow()
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) || len(e.W.Holds(ipc.Folder("a"))) != 0 {
		t.Fatalf("canary a %q holds %+v state %q ro %+v", e.exeOf("a"), e.W.Holds(ipc.Folder("a")), e.versionState(newV), e.m.ro)
	}
	e.Signal("a", "c1", "SessionStart", nil)
	e.Settle()
	for _, f := range []string{core.EntryFolder, "a", "b"} {
		if e.exeOf(f) != e.Layout.ClaudeExe(newV) || len(e.W.Holds(ipc.Folder(f))) != 0 {
			t.Fatalf("%s %q holds %+v", f, e.exeOf(f), e.W.Holds(ipc.Folder(f)))
		}
	}
	if evs := e.EventsOf("claude_unavailable"); len(evs) != 1 || evs[0].State != "closed" {
		t.Fatalf("events %+v", evs)
	}
}

// belowEnv is a host whose only Claude Code is below the minimum.
func belowEnv(t *testing.T, change func(*world)) *env {
	t.Helper()
	return newEnv(t, setup{world: func(w *world) { w.installV = "2.1.338"; change(w) }, before: func(l layout.Layout) {
		plant(t, l, "2.1.338", content("2.1.338"))
	}})
}

// In auto mode the next check brings the services back by itself; in off mode
// nothing is looked for until the user asks for an update, and the mode stays.
func TestBelowTheMinimumTheNextCheckOrAnUpdateAskedForBringsTheServicesBack(t *testing.T) {
	t.Parallel()
	for mode, lines := range map[string]string{"auto": fast, "off": "claude = \"off\"\n" + fast} {
		e := belowEnv(t, func(w *world) { w.update = lines })
		e.publish(newV)
		e.Advance(2 * time.Hour)
		if mode == "off" {
			if e.exeOf("a") != "" || len(e.W.Holds(ipc.Folder("a"))) != 1 || e.versionState(newV) != "none" || e.EventsOf("claude_unavailable")[0].State != "open" {
				t.Fatalf("off mode looked for a version by itself: %q %+v %s", e.exeOf("a"), e.W.Holds(ipc.Folder("a")), e.versionState(newV))
			}
			e.updateNow()
			e.Advance(2 * api.OnlineWait) // the first service passes, the others follow
		}
		if e.exeOf("a") != e.Layout.ClaudeExe(newV) || len(e.W.Holds(ipc.Folder("a"))) != 0 {
			t.Fatalf("%s: a %q holds %+v", mode, e.exeOf("a"), e.W.Holds(ipc.Folder("a")))
		}
		if evs := e.EventsOf("claude_unavailable"); len(evs) != 1 || evs[0].State != "closed" {
			t.Fatalf("%s: events %+v", mode, evs)
		}
	}
}

// A newer version that does not work leaves no version to go back to: the
// services are held again, never started below the minimum, the event says
// what to do, and the next version is taken as the first one was.
func TestANewerVersionThatFailsBringsNoServiceBackBelowTheMinimum(t *testing.T) {
	t.Parallel()
	e := belowEnv(t, func(w *world) { w.bad[newV] = "down" })
	e.publish(newV)
	e.updateNow()
	e.Advance(10 * time.Minute)
	if e.versionState(newV) != "bad" || e.versionState("2.1.338") == "bad" {
		t.Fatalf("states %s %s", e.versionState(newV), e.versionState("2.1.338"))
	}
	for _, f := range []string{core.EntryFolder, "a", "b"} {
		held := slices.ContainsFunc(e.W.Holds(ipc.Folder(f)), func(h core.Hold) bool { return h.Module == items.Module && h.Reason == holdUnavailable })
		if e.exeOf(f) == e.Layout.ClaudeExe("2.1.338") || !held {
			t.Fatalf("%s has %q, holds %+v, rollout %+v", f, e.exeOf(f), e.W.Holds(ipc.Folder(f)), e.m.ro)
		}
	}
	open := 0
	for _, ev := range e.EventsOf("claude_unavailable") {
		if ev.State == "open" {
			open++
		}
	}
	if open != 1 {
		t.Fatalf("events %+v", e.EventsOf("claude_unavailable"))
	}
	if evs := e.EventsOf("version_rolled_back"); len(evs) != 1 ||
		evs[0].What != "Claude Code 2.1.351 failed (not_online), and 2.1.338, used before, is below the minimum, so no service starts." {
		t.Errorf("events %+v", evs)
	}
	e.publish("2.1.352")
	e.updateNow()
	e.Advance(2 * api.OnlineWait)
	for _, f := range []string{core.EntryFolder, "a", "b"} {
		if e.exeOf(f) != e.Layout.ClaudeExe("2.1.352") || len(e.W.Holds(ipc.Folder(f))) != 0 {
			t.Fatalf("%s has %q, holds %+v after the next version", f, e.exeOf(f), e.W.Holds(ipc.Folder(f)))
		}
	}
}

// The verdict that this module's own hold gave a folder says nothing of the
// version that ends the hold.
func TestTheHoldOfTheMinimumIsNoVerdictOnTheVersionThatEndsIt(t *testing.T) {
	t.Parallel()
	e := belowEnv(t, func(w *world) { w.late = true })
	folders := []string{core.EntryFolder, "a", "b"}
	for _, f := range folders {
		e.w.c.Publish(facts.SetOnline(ipc.Folder(f), facts.Verdict{State: "needs_action", Reason: holdUnavailable}))
	}
	e.Settle()
	e.publish(newV)
	e.updateNow()
	e.Advance(4 * api.OnlineWait)
	for _, f := range folders {
		if e.exeOf(f) != e.Layout.ClaudeExe(newV) || len(e.W.Holds(ipc.Folder(f))) != 0 {
			t.Errorf("%s has %q, holds %+v", f, e.exeOf(f), e.W.Holds(ipc.Folder(f)))
		}
	}
	if s, n := e.versionState(newV), len(e.EventsOf("version_rolled_back")); s != items.InUse || n != 0 {
		t.Errorf("the version is %q, %d rollbacks", s, n)
	}
}

// checkedBefore is a host on the version inUse whose last check was a minute
// before the warden's start and found nothing newer.
func checkedBefore(t *testing.T, inUse, lines string) *env {
	t.Helper()
	return newEnv(t, setup{before: func(l layout.Layout) { plant(t, l, inUse, content(inUse)) }, world: func(w *world) {
		w.installV, w.update = inUse, lines
		w.checked = coretest.Start.Add(-time.Minute)
	}})
}

// No service runs meanwhile, so a newer version is looked for at the warden's
// start and every hour, however long the interval is, until one is taken.
func TestBelowTheMinimumTheWardenChecksAtItsStartAndThenEveryHour(t *testing.T) {
	t.Parallel()
	const day = "check_interval = \"24h\"\n"
	e := checkedBefore(t, "2.1.338", day)
	hits := func() int { return e.site.Hits("/latest") }
	want := func(when string, n int) {
		t.Helper()
		if hits() != n {
			t.Fatalf("%s: %d checks, want %d", when, hits(), n)
		}
	}
	want("at the start", 1) // the site names no version yet: the check failed
	e.Advance(time.Hour - time.Second)
	want("just before an hour", 1)
	e.Advance(time.Second)
	want("after an hour", 2)
	e.publish("2.1.338")
	e.Advance(time.Hour)
	want("after a failed check", 3)
	if got := e.m.stateWords(); got != "2.1.338 refused: below 2.1.339, the lowest version that nestbox runs" {
		t.Errorf("the update list says %q", got)
	}
	if got := e.m.summary(); !strings.HasSuffix(got, " (2.1.338 refused: below 2.1.339, the lowest version that nestbox runs).") {
		t.Errorf("the summary says %q", got)
	}
	e.publish(newV)
	e.Advance(time.Hour)
	want("after a check that found nothing newer", 4)
	e.Advance(2 * api.OnlineWait)
	if e.versionState(newV) != items.InUse || len(e.W.Holds(ipc.Folder("a"))) != 0 {
		t.Fatalf("the version is %q, a's holds %+v", e.versionState(newV), e.W.Holds(ipc.Folder("a")))
	}
	e.Advance(23 * time.Hour)
	want("once one is taken", 4)
	e.Advance(time.Hour)
	want("a day after the last one", 5)
}

func TestNothingIsLookedForAtOnceInOffModeOrAtTheMinimum(t *testing.T) {
	t.Parallel()
	const day = "check_interval = \"24h\"\n"
	for what, e := range map[string]*env{"off mode": checkedBefore(t, "2.1.338", day+"claude = \"off\"\n"), "at the minimum": checkedBefore(t, "2.1.339", day)} {
		e.Advance(22 * time.Hour)
		if n := e.site.Hits("/latest"); n != 0 {
			t.Errorf("%s: %d checks", what, n)
		}
	}
}

// A floor of the user's holds there too: nothing below it is taken.
func TestBelowTheMinimumTheUsersOwnFloorHolds(t *testing.T) {
	t.Parallel()
	e := checkedBefore(t, "2.1.338", fast)
	userSettings(t, e.Layout, `{"minimumVersion": "2.1.352"}`)
	e.publish(newV)
	e.Advance(time.Hour)
	if e.versionState(newV) != "none" || e.exeOf("a") != "" {
		t.Fatalf("a version below the user's floor was taken: %q", e.versionState(newV))
	}
	e.publish("2.1.352")
	e.Advance(time.Hour)
	if e.exeOf("a") != e.Layout.ClaudeExe("2.1.352") {
		t.Fatalf("a %q", e.exeOf("a"))
	}
}
