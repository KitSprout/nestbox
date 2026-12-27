package claudever

import (
	"nestbox/internal/core/facts"
	"os"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
)

// freshV is a verified version that never ran on this host.
const freshV = "2.1.332"

func withFresh(w *world) {
	w.rows = append(w.rows, `('`+freshV+`', 'verified', '', '`+sum(content(freshV))+`', 0, 0)`)
}

func TestAnUnverifiedVersionIsNeverStartedEvenWhenAServiceCrashes(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{claude: func(c core.Core, exe string) (claudecliClaude, error) {
		return standIn(t, c, "2.1.329") // the downloaded version does not verify
	}})
	e.publish(newV)
	e.updateNow()
	if e.versionState(newV) != "bad" {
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
		p, _ := e.W.Facts().Service(f)
		if p.State != ipc.StateRunning || e.exeOf(f) != e.Layout.ClaudeExe(oldV) || e.W.Facts().ClaudeVersion(f) != oldV {
			t.Fatalf("%s: state %q exe %q version %q", f, p.State, e.exeOf(f), e.W.Facts().ClaudeVersion(f))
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
	if e.versionState(freshV) != "verified" {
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
			if e.exeOf("a") != e.Layout.ClaudeExe(freshV) || e.versionState(freshV) != "active" ||
				len(e.W.Holds("a")) != 0 {
				t.Fatalf("auto: a %q state %q holds %+v", e.exeOf("a"), e.versionState(freshV), e.W.Holds("a"))
			}
			continue
		}
		if e.exeOf("a") == e.Layout.ClaudeExe(freshV) || len(e.W.Holds("a")) != 1 ||
			len(e.EventsOf("claude_unavailable")) != 1 {
			t.Fatalf("off: a %q holds %+v events %+v", e.exeOf("a"), e.W.Holds("a"), e.EventsOf("claude_unavailable"))
		}
	}
}

func TestTheBriefOfflineSwitchIsADeclaredLimit(t *testing.T) {
	d := decl.New(Name)
	(&Module{}).Declare(d)
	if !slices.ContainsFunc(d.Limits(), func(l decl.Limit) bool { return l.Name == "folder_offline_while_switching" }) {
		t.Fatalf("limits %+v", d.Limits())
	}
}

func TestAVersionBelowTheMinimumGivesNoServiceAnExecutableAndRecordsOneEvent(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.installV = "2.1.320" }, before: func(l layout.Layout) {
		plant(t, l, "2.1.320", content("2.1.320"))
	}})
	for _, f := range []string{core.EntryFolder, "a", "b"} {
		if exe := e.exeOf(f); exe != "" {
			t.Fatalf("%s is given %q", f, exe)
		}
	}
	evs := e.EventsOf("claude_unavailable")
	if len(evs) != 1 || evs[0].State != "open" || !strings.Contains(evs[0].What, "2.1.320") ||
		!strings.Contains(evs[0].What, "2.1.321") || evs[0].ToDo != "Run 'nestbox update run' to take a newer version." {
		t.Fatalf("events %+v (install changes nothing here; update run takes a newer version)", evs)
	}
	if cc, _ := e.w.c.Status().Host["claude_code"].Value.(map[string]string); cc["state"] != "unavailable" {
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
	e := newEnv(t, setup{world: func(w *world) { w.installV = "2.1.321" }, before: func(l layout.Layout) {
		plant(t, l, "2.1.321", content("2.1.321"))
	}})
	if e.exeOf("a") != e.Layout.ClaudeExe("2.1.321") || len(e.EventsOf("claude_unavailable")) != 0 {
		t.Fatalf("exe %q events %+v", e.exeOf("a"), e.EventsOf("claude_unavailable"))
	}
}

// Below the minimum no service starts: every folder is held with the reason
// status shows, a folder added later as well, so the keeper starts none
// again even with a launch spec from before.
func TestAVersionBelowTheMinimumHoldsEveryFolderAlsoOneAddedLater(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.installV = "2.1.320"; w.list = []string{} }, before: func(l layout.Layout) {
		plant(t, l, "2.1.320", content("2.1.320"))
	}})
	held := func(f string) bool {
		for _, h := range e.W.Holds(f) {
			if h.Module == Name && h.Reason == holdUnavailable {
				return true
			}
		}
		return false
	}
	for _, f := range []string{core.EntryFolder, "a", "b"} {
		if !held(f) {
			t.Fatalf("%s not held: %+v", f, e.W.Holds(f))
		}
	}
	e.w.c.Publish(facts.SetEnabled("c", true))
	e.Settle()
	if !held("c") {
		t.Fatalf("a folder added later is not held: %+v", e.W.Holds("c"))
	}
}

// Below the minimum, a newer version still rolls out: the hold of the
// minimum does not keep a folder from being the canary, and each folder's
// hold ends as it moves to the new version.
func TestAVersionAboveTheMinimumRollsOutAndEndsTheHolds(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.installV = "2.1.320" }, before: func(l layout.Layout) {
		plant(t, l, "2.1.320", content("2.1.320"))
	}})
	e.publish(newV)
	e.updateNow()
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) || len(e.W.Holds("a")) != 0 {
		t.Fatalf("canary a %q holds %+v state %q ro %+v", e.exeOf("a"), e.W.Holds("a"), e.versionState(newV), e.m.ro)
	}
	e.Signal("a", "c1", "SessionStart", nil)
	e.Settle()
	for _, f := range []string{core.EntryFolder, "a", "b"} {
		if e.exeOf(f) != e.Layout.ClaudeExe(newV) || len(e.W.Holds(f)) != 0 {
			t.Fatalf("%s %q holds %+v", f, e.exeOf(f), e.W.Holds(f))
		}
	}
	if evs := e.EventsOf("claude_unavailable"); len(evs) != 1 || evs[0].State != "resolved" {
		t.Fatalf("events %+v", evs)
	}
}
