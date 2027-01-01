package claude

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/services"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/download"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

func TestMain(m *testing.M) {
	fakeclaude.RunIfAsked()
	os.Exit(m.Run())
}

func TestEveryServiceGetsTheInstalledVersion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	for _, f := range []string{core.EntryFolder, "a", "b"} {
		if got := e.exeOf(f); got != e.Layout.ClaudeExe(oldV) {
			t.Fatalf("%s runs %q", f, got)
		}
		if v := e.W.Facts().ClaudeVersion(ipc.Folder(f)); v != oldV {
			t.Fatalf("%s version fact %q", f, v)
		}
	}
	if _, err := os.Stat(e.Layout.ClaudeLink(oldV)); err != nil {
		t.Fatalf("no hard link: %v", err)
	}
}

func TestAVersionInstallVerifiesWhileTheWardenRunsGivesEveryServiceItsExecutable(t *testing.T) {
	e := newEnv(t, setup{world: func(w *world) { w.noInst = true }})
	if exe := e.exeOf("a"); exe != "" {
		t.Fatalf("executable %q before install verified a version", exe)
	}
	err := e.w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT OR REPLACE INTO setup_steps VALUES (?, ?, 0)`, sysservice.ClaudeRow,
			`{"version":"`+oldV+`","sha256":"`+sum(content(oldV))+`","channel":"latest"}`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	e.Advance(time.Minute)
	for _, f := range []string{"a", "b"} {
		if want := e.Layout.ClaudeExe(oldV); e.exeOf(f) != want {
			t.Fatalf("%s: executable %q, want %q", f, e.exeOf(f), want)
		}
	}
}

func TestANewVersionIsTriedFirstWhereASessionIsOpen(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	// One that nestbox opened in the background does not run the service's version.
	e.w.c.Publish(facts.SetSession("a1", &facts.Session{ID: "a1", Folder: "a", Address: "box/a/1", Background: true}))
	e.w.c.Publish(facts.SetSession("b1", &facts.Session{ID: "b1", Folder: "b", Address: "box/b/1"}))
	e.publish(newV)
	e.updateNow()
	if e.exeOf("b") != e.Layout.ClaudeExe(newV) || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("a %q b %q", e.exeOf("a"), e.exeOf("b"))
	}
}

func TestANewVersionRollsOutOneIdleFolderAtATime(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.busy["b"] = true }})
	e.publish(newV)
	e.byItself()
	// The canary is the idle ordinary folder; the busy one and the entry wait.
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) || e.exeOf("b") != e.Layout.ClaudeExe(oldV) ||
		e.exeOf(core.EntryFolder) != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("a %q b %q entry %q", e.exeOf("a"), e.exeOf("b"), e.exeOf(core.EntryFolder))
	}
	if e.W.Facts().ClaudeVersion(ipc.Folder("a")) != newV || e.versionState(newV) != items.Trial {
		t.Fatalf("fact %q state %q", e.W.Facts().ClaudeVersion(ipc.Folder("a")), e.versionState(newV))
	}
	// One of a session that nestbox opened there is of another process.
	of := coretest.HookOf("a", "b1", "SessionStart")
	of.Background = true
	e.Call(of, false, coredecl.OpSignal, coredecl.SignalArgs{Event: "SessionStart"})
	if e.exeOf(core.EntryFolder) != e.Layout.ClaudeExe(oldV) {
		t.Fatal("a session in the background passed the version")
	}
	// A hook signal from the canary's session: it passes; the entry follows.
	e.Signal("a", "c1", "SessionStart", nil)
	if e.exeOf(core.EntryFolder) != e.Layout.ClaudeExe(newV) || e.exeOf("b") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("entry %q b %q", e.exeOf(core.EntryFolder), e.exeOf("b"))
	}
	e.w.setBusy("b", false)
	e.Settle()
	if e.exeOf("b") != e.Layout.ClaudeExe(newV) || e.versionState(newV) != items.InUse ||
		e.versionState(oldV) != items.Verified {
		t.Fatalf("b %q new %q old %q", e.exeOf("b"), e.versionState(newV), e.versionState(oldV))
	}
	if len(e.EventsOf("version_rolled_back")) != 0 {
		t.Fatal("rolled back")
	}
	if got := e.m.stateWords(); got != "up to date" {
		t.Errorf("the update list once the version found is in use: %q", got)
	}
}

func TestAVersionThatCannotConnectRollsBackAndIsNeverRetried(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.bad[newV] = "down" }})
	e.publish(newV)
	e.updateNow()
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("a %q", e.exeOf("a"))
	}
	e.Advance(api.OnlineWait)
	if e.exeOf("a") != e.Layout.ClaudeExe(oldV) || e.exeOf("b") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("a %q b %q", e.exeOf("a"), e.exeOf("b"))
	}
	if n := len(e.EventsOf("version_rolled_back")); n != 1 || e.versionState(newV) != "bad" {
		t.Fatalf("events %d state %q", n, e.versionState(newV))
	}
	if got := e.m.stateWords(); got != newV+" did not run here" {
		t.Errorf("the update list after the rollback: %q", got)
	}
	// Checks by themselves pass it by.
	hits := e.site.Hits("/" + newV + "/manifest.json")
	e.Advance(25 * time.Hour)
	if e.site.Hits("/"+newV+"/manifest.json") != hits || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatal("a bad version was tried again by itself")
	}
	if got := e.m.stateWords(); got != newV+" did not run here" {
		t.Errorf("the update list a day after the rollback: %q", got)
	}
}

// startingSwitch is a switch of nestbox's version whose new version starts.
func startingSwitch() *switchlog.Journal {
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindRolling, From: "0.9.0", To: "1.0.0"}
	j.Begin(switchlog.StageStart, coretest.Start)
	return j
}

// Every service is down for a while then, which says nothing of a Claude Code
// version: it is judged anew after the switch.
func TestASwitchOfNestboxDoesNotJudgeAClaudeCodeVersion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.bad[newV] = "down" }})
	e.publish(newV)
	e.updateNow()
	e.Advance(api.OnlineWait - time.Second)
	j := startingSwitch()
	e.SwitchGoesTo(j)
	e.Advance(2 * api.OnlineWait)
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) || e.versionState(newV) != items.Trial {
		t.Fatalf("during the switch a runs %q, state %q", e.exeOf("a"), e.versionState(newV))
	}
	j.End(switchlog.OutcomeDone, "", "", e.Clock.Now())
	e.SwitchGoesTo(j)
	e.Advance(api.OnlineWait - time.Second)
	if e.versionState(newV) != items.Trial {
		t.Fatalf("state %q before its wait, begun anew, is over", e.versionState(newV))
	}
	e.Advance(time.Second)
	if e.versionState(newV) != "bad" {
		t.Errorf("state %q", e.versionState(newV))
	}
}

func TestDuringASwitchOfNestboxNoServiceTakesANewClaudeCode(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	j := startingSwitch()
	e.SwitchGoesTo(j)
	e.publish(newV)
	e.updateNow()
	e.Advance(time.Minute)
	if e.exeOf("a") != e.Layout.ClaudeExe(oldV) || e.versionState(newV) != items.Verified {
		t.Fatalf("a runs %q, state %q", e.exeOf("a"), e.versionState(newV))
	}
	j.End(switchlog.OutcomeDone, "", "", e.Clock.Now())
	e.SwitchGoesTo(j)
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Errorf("after it a runs %q", e.exeOf("a"))
	}
}

func TestTheUpdateListSaysWhatBecameOfTheVersionFound(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.m.vers["9.9.9"] = &items.Item{State: items.Bad} // an older finding, withdrawn since
	e.m.chk.lastAt, e.m.chk.outcome, e.m.chk.found = e.Clock.Now(), api.OutcomeNewVersion, newV
	for _, c := range []struct {
		v    *items.Item
		want string
	}{
		{nil, "new"}, // the conversion of the data drops one that was being fetched
		{&items.Item{State: items.Downloading}, "new"},
		{&items.Item{State: items.Held, Reason: "no_hook_signal"}, newV + " held: its sessions do not run nestbox's plugin"},
		{&items.Item{State: items.Held, Reason: "login_invalid"}, newV + " held: login invalid"},
		{&items.Item{State: items.Refused, Reason: "bad_signature"}, newV + " refused: its signature is wrong"},
		{&items.Item{State: items.Refused, Reason: "bad_signature", Asked: &items.Asked{}}, "new"}, // it is being fetched once more
		{&items.Item{State: items.Bad, Reason: "unverified"}, newV + " did not run here"},          // as 0.4.1 set it aside
	} {
		delete(e.m.vers, newV)
		if c.v != nil {
			e.m.vers[newV] = c.v
		}
		if c.want == "new" {
			c.want = "new version " + newV
		}
		if got := e.m.stateWords(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.v, got, c.want)
		}
	}
	delete(e.m.vers, newV)
	// Found while another version was being switched to: not fetched, so
	// nothing failed.
	e.m.ro = rollout.New("9.9.9", oldV, e.Clock.Now())
	if got := e.m.stateWords(); got != "switching to 9.9.9: trying it in one folder first" {
		t.Errorf("during a switch: %q", got)
	}
	e.m.chk.outcome, e.m.chk.reason = e.m.take(newV, "", false)
	e.m.ro = rollout.State{}
	if got := e.m.stateWords(); got != "new version "+newV {
		t.Errorf("a version found during a switch: %q", got)
	}
	e.m.chk.found = oldV
	if got := e.m.stateWords(); got != "up to date" {
		t.Errorf("the version in use found: %q", got)
	}
}

func TestUpdateNowTriesABadVersionOnceMoreAndLeavesItBadWhenItFailsAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.bad[newV] = "down" }})
	e.publish(newV)
	e.updateNow()
	e.Advance(api.OnlineWait)
	if e.versionState(newV) != "bad" {
		t.Fatalf("state %q", e.versionState(newV))
	}
	e.updateNow()
	e.Settle()
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("update now did not try it: a %q", e.exeOf("a"))
	}
	e.Advance(api.OnlineWait)
	if e.exeOf("a") != e.Layout.ClaudeExe(oldV) || e.versionState(newV) != "bad" || len(e.EventsOf("version_rolled_back")) < 1 {
		t.Fatalf("a %q state %q", e.exeOf("a"), e.versionState(newV))
	}
}

func TestUpdateNowTriesABadVersionAndItPassesOnceTheCauseIsGone(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.bad[newV] = "down" }})
	e.publish(newV)
	e.updateNow()
	e.Advance(api.OnlineWait)
	delete(e.w.bad, newV)
	e.updateNow()
	e.Settle()
	e.Signal("a", "c1", "SessionStart", nil)
	e.Settle()
	if e.versionState(newV) != items.InUse || e.exeOf("b") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("state %q b %q", e.versionState(newV), e.exeOf("b"))
	}
}

func TestAVersionThatArrivesDamagedIsFetchedOnceMoreAndUsed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.publish(newV)
	path := "/" + newV + "/" + platform + "/claude"
	e.site.SetOnce(path, []byte("damaged on the way"))
	e.updateNow()
	if n := e.site.Hits(path); n != 2 || e.exeOf("a") != e.Layout.ClaudeExe(newV) || len(e.EventsOf("claude_check_failed")) != 0 {
		t.Fatalf("fetched %d times, runs %q, events %v", n, e.exeOf("a"), e.EventsOf("claude_check_failed"))
	}
}

// A channel can name a version before its files are served: no release with
// wrong content, and tried again at the next check.
func TestAVersionWhoseFilesAreNotThereYetIsTakenAtALaterCheck(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.publish(newV)
	path := "/" + newV + "/" + platform + "/claude"
	exe := e.site.Get(path)
	e.site.Set(path, nil)
	e.updateNow()
	if n := e.site.Hits(path); n != 1 || e.versionState(newV) != "none" || len(e.EventsOf("claude_check_failed")) != 0 {
		t.Fatalf("asked for %d times, state %q, events %v", n, e.versionState(newV), e.EventsOf("claude_check_failed"))
	}
	e.site.Set(path, exe)
	e.updateNow()
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("not taken once it was there: %q", e.versionState(newV))
	}
}

func TestAReleaseWithWrongContentIsNotUsed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.publish(newV)
	e.site.Set("/"+newV+"/"+platform+"/claude", []byte("something else"))
	e.updateNow()
	if len(e.EventsOf("claude_check_failed")) != 1 || e.exeOf("a") != e.Layout.ClaudeExe(oldV) ||
		e.versionState(newV) != items.Refused {
		t.Fatalf("events %v state %q", e.EventsOf("claude_check_failed"), e.versionState(newV))
	}
	// The raw error is a field; the sentence says what happened.
	ev := e.EventsOf("claude_check_failed")[0]
	if ev.Fields["error"] == "" || strings.Contains(ev.What, ev.Fields["error"]) || strings.Contains(ev.What, ":") {
		t.Fatalf("what %q fields %v", ev.What, ev.Fields)
	}
}

func TestVerificationRunsTheDownloadedVersionsCommands(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{claude: func(c core.Core, exe string) (claudecliClaude, error) {
		return standIn(t, c, newV)
	}})
	e.publish(newV)
	e.updateNow()
	if e.versionState(newV) != items.Trial {
		t.Fatalf("state %q", e.versionState(newV))
	}
}

func TestAStandInOfAnotherVersionFailsVerification(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{claude: func(c core.Core, exe string) (claudecliClaude, error) {
		return standIn(t, c, "2.1.349")
	}})
	e.publish(newV)
	e.updateNow()
	if e.versionState(newV) != items.Refused || e.m.vers[newV].Reason != download.RefusedUnreadable || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("state %+v", e.m.vers[newV])
	}
}

func TestABusyFolderPastTheDelayGetsOneEventClosedOnceSwitched(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{folders: []string{"a", "b"}, world: func(w *world) { w.busy["b"], w.delay = true, "10m" }})
	e.w.setBusy(core.EntryFolder, true)
	e.publish(newV)
	e.byItself()
	e.Signal("a", "c1", "SessionStart", nil)
	e.Advance(10 * time.Minute)
	if n := len(e.EventsOf("version_switch_delayed")); n != 2 {
		t.Fatalf("events %d", n)
	}
	for _, ev := range e.EventsOf("version_switch_delayed") {
		if want := "If its work can stop, run 'nestbox restart " + ev.Folder + " --now' to switch now."; ev.ToDo != want ||
			strings.Contains(ev.What, "still") {
			t.Fatalf("the delayed switch says %q -> %q, want the to-do %q (a plain restart only waits for idle again)", ev.What, ev.ToDo, want)
		}
	}
	e.Advance(10 * time.Minute)
	if n := len(e.EventsOf("version_switch_delayed")); n != 2 {
		t.Fatalf("told again: %d", n)
	}
	e.w.setBusy("b", false)
	e.Settle()
	open := 0
	for _, ev := range e.Events(false) {
		if ev.Code == "version_switch_delayed" {
			open++
		}
	}
	if open != 1 || e.exeOf("b") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("open %d b %q", open, e.exeOf("b"))
	}
}

func TestStatusShowsVersionsAndThePendingSwitch(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.busy["b"] = true }})
	e.publish(newV)
	e.updateNow()
	doc := e.w.c.Status()
	if doc.Folders["a"]["claude_version"].Value != newV || doc.Folders["b"]["pending_version"].Value != newV {
		t.Fatalf("folders %+v", doc.Folders)
	}
	cc, _ := doc.Host["claude_code"].Value.(*api.ClaudeVersions)
	if cc == nil || cc.Version != oldV || cc.State != "ok" || cc.Switch == nil || cc.Switch.To != newV {
		t.Fatalf("host %+v", doc.Host)
	}
}

func TestACanaryUnderWayContinuesAfterAWardenRestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.publish(newV)
	e.updateNow()
	e.Advance(time.Minute)
	e.Restart()
	e.Keeper.Hello()
	e.Settle()
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("a %q", e.exeOf("a"))
	}
	// Its window starts again: no verdict two minutes on, then it passes
	// with a hook signal and the rest follow to the end.
	e.Advance(2 * time.Minute)
	if e.versionState(newV) != items.Trial {
		t.Fatalf("state %q", e.versionState(newV))
	}
	e.Signal("a", "c1", "SessionStart", nil)
	if e.versionState(newV) != items.InUse {
		t.Fatalf("state %q", e.versionState(newV))
	}
}

func TestARollbackUnderWayEndsAfterAWardenRestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.bad[newV] = "down" }})
	e.publish(newV)
	e.byItself()
	e.w.setBusy("a", true) // the canary's return waits for idle
	e.Advance(api.OnlineWait)
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) || e.versionState(newV) != "bad" {
		t.Fatalf("a %q state %q", e.exeOf("a"), e.versionState(newV))
	}
	e.Restart()
	e.Keeper.Hello()
	e.w.setBusy("a", false)
	e.Settle()
	if e.exeOf("a") != e.Layout.ClaudeExe(oldV) || e.m.ro.Version != "" {
		t.Fatalf("a %q rollout %+v", e.exeOf("a"), e.m.ro)
	}
}

func TestAMissingExecutableWhoseLinkDiffersIsDownloadedAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.site.AddVersion(t, oldV, platform, content(oldV))
	if err := os.Remove(e.Layout.ClaudeLink(oldV)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.Layout.ClaudeLink(oldV), []byte("damaged"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(e.Layout.ClaudeExe(oldV)); err != nil {
		t.Fatal(err)
	}
	e.Advance(executableCheckInterval)
	b, err := os.ReadFile(e.Layout.ClaudeExe(oldV))
	if err != nil || string(b) != string(content(oldV)) {
		t.Fatalf("not restored: %v", err)
	}
	ev := e.EventsOf("claude_repaired")
	if len(ev) != 1 || ev[0].Fields["how"] != "download" {
		t.Fatalf("events %+v", ev)
	}
}

func TestAMissingExecutableIsPutBackFromItsLink(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	if err := os.Remove(e.Layout.ClaudeExe(oldV)); err != nil {
		t.Fatal(err)
	}
	e.Advance(executableCheckInterval)
	if _, err := os.Stat(e.Layout.ClaudeExe(oldV)); err != nil {
		t.Fatal(err)
	}
	if ev := e.EventsOf("claude_repaired"); len(ev) != 1 || ev[0].Fields["how"] != "link" {
		t.Fatalf("events %+v", ev)
	}
}

func TestLostPermissionsAreRestored(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	if err := os.Chmod(e.Layout.ClaudeExe(oldV), 0o600); err != nil {
		t.Fatal(err)
	}
	e.Advance(executableCheckInterval)
	st, err := os.Stat(e.Layout.ClaudeExe(oldV))
	if err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("mode %v %v", st.Mode(), err)
	}
	if ev := e.EventsOf("claude_repaired"); len(ev) != 1 || ev[0].Fields["how"] != "permissions" {
		t.Fatalf("events %+v", ev)
	}
}

const ranV = "2.1.349"

func withRan(w *world) {
	w.rows = append(w.rows, `('`+ranV+`', 'verified', '', '`+sum(content(ranV))+`', 0, 1)`)
}

func breakOld(t *testing.T, l layout.Layout) {
	t.Helper()
	for _, p := range []string{l.ClaudeExe(oldV), l.ClaudeLink(oldV)} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
}

func TestARepairMovesIdleServicesAtOnceAndABusyOneOnceIdle(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(l layout.Layout) { plant(t, l, ranV, content(ranV)) },
		world: func(w *world) { withRan(w); w.busy["a"] = true }})
	breakOld(t, e.Layout) // the site does not have it: the download fails
	e.Advance(executableCheckInterval)
	if e.exeOf("b") != e.Layout.ClaudeExe(ranV) || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("a %q b %q", e.exeOf("a"), e.exeOf("b"))
	}
	e.w.setBusy("a", false)
	e.Settle()
	if e.exeOf("a") != e.Layout.ClaudeExe(ranV) {
		t.Fatalf("a %q", e.exeOf("a"))
	}
	if ev := e.EventsOf("claude_repaired"); len(ev) != 1 || ev[0].Fields["to"] != ranV {
		t.Fatalf("events %+v", ev)
	}
	if v := e.w.c.Facts().ClaudeInUse(); v != ranV {
		t.Errorf("the others are told of %s", v)
	}
	// One version is in use: the broken one is no longer recorded active.
	if e.versionState(ranV) != items.InUse || e.versionState(oldV) != items.Verified {
		t.Fatalf("new %q broken %q", e.versionState(ranV), e.versionState(oldV))
	}
}

func TestNothingUsableHoldsTheServicesAndARepairAfterAWardenRestartReleasesThem(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	breakOld(t, e.Layout)
	e.Advance(executableCheckInterval)
	if evs := e.EventsOf("claude_unavailable"); len(e.W.Holds(ipc.Folder("a"))) != 1 || len(evs) != 1 ||
		!strings.HasPrefix(evs[0].ToDo, "Run 'nestbox update'") {
		t.Fatalf("holds %+v events %+v", e.W.Holds(ipc.Folder("a")), evs)
	}
	if cc, _ := e.w.c.Status().Host["claude_code"].Value.(*api.ClaudeVersions); cc == nil || cc.State != "unavailable" {
		t.Fatalf("status %+v", cc)
	}
	// Retried only every repair interval.
	hits := e.site.Hits("/" + oldV + "/manifest.json")
	e.Advance(10 * executableCheckInterval)
	if e.site.Hits("/"+oldV+"/manifest.json") != hits {
		t.Fatal("retried before the repair interval")
	}
	e.site.AddVersion(t, oldV, platform, content(oldV))
	e.Restart()
	e.Keeper.Hello()
	e.Settle()
	if len(e.W.Holds(ipc.Folder("a"))) != 0 {
		t.Fatalf("holds %+v", e.W.Holds(ipc.Folder("a")))
	}
	open := 0
	for _, ev := range e.Events(false) {
		if ev.Code == "claude_unavailable" {
			open++
		}
	}
	if open != 0 {
		t.Fatal("claude_unavailable still open")
	}
}

func TestAnOSRefusedStartChecksTheContent(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	// Damaged in place: the file checks pass, only the content tells.
	if err := os.WriteFile(e.Layout.ClaudeExe(oldV)+".x", []byte("junk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(e.Layout.ClaudeExe(oldV)+".x", e.Layout.ClaudeExe(oldV)); err != nil {
		t.Fatal(err)
	}
	e.Advance(executableCheckInterval)
	if len(e.EventsOf("claude_repaired")) != 0 {
		t.Fatal("repaired on the file checks alone")
	}
	e.Keeper.Exit("a", -1)
	e.Settle()
	b, _ := os.ReadFile(e.Layout.ClaudeExe(oldV))
	if string(b) != string(content(oldV)) {
		t.Fatalf("content %q", b)
	}
	_ = coretest.Start
}

func TestAHeldFolderIsNeverTheCanaryAndTakesTheVersionAtItsNextStart(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.w.c.Services().Hold(ipc.Folder("a"), "path_missing")
	e.Settle()
	e.Keeper.Exit("a", 1) // its folder is gone: the service ended
	e.Settle()
	e.publish(newV)
	e.updateNow()
	if e.m.ro.Moving != "b" || e.exeOf("b") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("rollout %+v b %q", e.m.ro, e.exeOf("b"))
	}
	e.Signal("b", "c1", "SessionStart", nil)
	e.Settle()
	if !e.m.ro.Over() || e.versionState(newV) != items.InUse {
		t.Fatalf("rollout %+v state %q", e.m.ro, e.versionState(newV))
	}
	// The held folder's service is not running: its spec already names the
	// new version, which it starts with once the hold ends.
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("a %q", e.exeOf("a"))
	}
}

func TestAHeldRunningFolderDoesNotStallTheRolloutAcrossAWardenRestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	// A login hold leaves the running service running; a switch ordered on it
	// would wait for the hold's end.
	e.w.c.Services().Hold(ipc.Folder("a"), "login_invalid")
	e.Settle()
	e.publish(newV)
	e.updateNow()
	e.Restart()
	e.Keeper.Hello()
	e.Settle()
	if e.m.ro.Moving != "b" || e.exeOf("b") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("rollout %+v b %q", e.m.ro, e.exeOf("b"))
	}
	e.Signal("b", "c1", "SessionStart", nil)
	e.Settle()
	if !e.m.ro.Over() || e.versionState(newV) != items.InUse {
		t.Fatalf("rollout %+v state %q", e.m.ro, e.versionState(newV))
	}
	// Its running service keeps its spec until its next start.
	if e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("a %q", e.exeOf("a"))
	}
}

func TestAFolderRemovedWhileItsReturnWaitsEndsTheRollbackAlsoAfterAWardenRestart(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		e := newEnv(t, setup{world: func(w *world) { w.bad[newV] = "down"; w.list = []string{} }})
		e.publish(newV)
		e.byItself()
		e.w.setBusy("a", true) // the canary's return waits for idle
		e.Advance(api.OnlineWait)
		if e.m.ro.Stage != "rollback" {
			t.Fatalf("rollout %+v", e.m.ro)
		}
		if restart {
			e.Restart()
			e.Keeper.Hello()
			e.Settle()
		}
		e.w.remove("a")
		e.Settle()
		if !restart {
			e.Restart()
			e.Keeper.Hello()
			e.Settle()
		}
		if !e.m.ro.Over() {
			t.Fatalf("restart %v: rollout %+v", restart, e.m.ro)
		}
	}
}

func TestALoginHoldDuringTheCanaryWaitDoesNotMarkTheVersionAlsoAfterAWardenRestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.publish(newV)
	e.updateNow()
	e.w.c.Services().Hold(ipc.Folder("a"), "login_invalid")
	e.w.says("a", facts.Verdict{State: "needs_action", Reason: "login_invalid"})
	e.Settle()
	e.Advance(api.OnlineWait)
	e.Restart()
	e.Keeper.Hello()
	e.Settle()
	e.Advance(2 * api.OnlineWait)
	if e.versionState(newV) != items.Trial || len(e.EventsOf("version_rolled_back")) != 0 {
		t.Fatalf("state %q rollout %+v", e.versionState(newV), e.m.ro)
	}
	// The login is valid again: the canary is judged on its own.
	e.w.c.Services().Release(ipc.Folder("a"), "login_invalid")
	e.w.says("a", facts.Verdict{State: "online"})
	e.Signal("a", "c1", "SessionStart", nil)
	if e.versionState(newV) != items.InUse {
		t.Fatalf("state %q rollout %+v", e.versionState(newV), e.m.ro)
	}
}

func TestALimitedCanaryHoldsTheVersionAndTheServicesGoBack(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.limited[newV] = true }})
	e.publish(newV)
	e.updateNow()
	e.Signal("a", "c1", "SessionStart", nil)
	e.Settle()
	if e.versionState(newV) != "held" || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("state %q a %q", e.versionState(newV), e.exeOf("a"))
	}
	if ev := e.EventsOf("version_rolled_back"); len(ev) != 1 || ev[0].Fields["reason"] != "limited" {
		t.Fatalf("events %+v", ev)
	}
}

func TestAnOlderOrTheSameVersionOnTheChannelIsNeverTaken(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	for _, v := range []string{"2.1.349", oldV} {
		e.publish(v)
		e.updateNow()
		if e.site.Hits("/"+v+"/manifest.json") != 0 || !e.m.ro.Over() || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
			t.Fatalf("%s: hits %d rollout %+v", v, e.site.Hits("/"+v+"/manifest.json"), e.m.ro)
		}
	}
}

func TestARepairDownloadWhoseSHA256DiffersFromTheRecordedOneIsNotUsed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	// The site now serves other content under the version in use.
	e.site.AddVersion(t, oldV, platform, []byte("#!/bin/sh\necho other\n"))
	breakOld(t, e.Layout)
	e.Advance(executableCheckInterval)
	if _, err := os.Stat(e.Layout.ClaudeExe(oldV)); err == nil {
		t.Fatal("the other content was put in place")
	}
	if len(e.EventsOf("claude_repaired")) != 0 || len(e.EventsOf("claude_unavailable")) != 1 {
		t.Fatalf("events %+v", e.Events(true))
	}
}

func TestAPluginRestartWaitingPastTheDelayGetsTheSameEventNamingWhatWaits(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{folders: []string{"a", "b"}, world: func(w *world) { w.busy["b"], w.delay = true, "10m" }})
	e.w.c.Services().WhenIdle(ipc.Folder("b"), whenidle.Action{Kind: whenidle.Restart, Reason: "nestbox_update"})
	e.Settle()
	e.Advance(10 * time.Minute)
	e.w.c.Notify(core.NotifySweep, nil)
	e.Settle()
	waits := func() []string {
		var out []string
		for _, ev := range e.Events(false) {
			if ev.Code == "version_switch_delayed" {
				out = append(out, ev.Folder+" "+ev.Fields["waits"])
			}
		}
		return out
	}
	if got := waits(); len(got) != 1 || got[0] != "b nestbox_plugin" {
		t.Fatalf("after the plugin restart waited: %q", got)
	}
	e.w.setBusy(core.EntryFolder, true)
	e.publish(newV)
	e.byItself()
	e.Signal("a", "c1", "SessionStart", nil)
	e.Advance(10 * time.Minute)
	if got := waits(); !slices.Contains(got, "b both") || len(got) != 2 {
		t.Fatalf("with the Claude Code switch waiting too: %q", got)
	}
	e.w.setBusy("b", false)
	e.Settle()
	if got := waits(); slices.Contains(got, "b both") || slices.Contains(got, "b nestbox_plugin") {
		t.Fatalf("after b's restart: %q", got)
	}
}

func TestAStartEndedBySIGKILLChecksTheContent(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	if err := os.WriteFile(e.Layout.ClaudeExe(oldV)+".x", []byte("junk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(e.Layout.ClaudeExe(oldV)+".x", e.Layout.ClaudeExe(oldV)); err != nil {
		t.Fatal(err)
	}
	e.Advance(executableCheckInterval)
	e.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateExited, Signal: "killed"})
	e.Settle()
	b, _ := os.ReadFile(e.Layout.ClaudeExe(oldV))
	if string(b) != string(content(oldV)) {
		t.Fatalf("content %q", b)
	}
}

func TestAnAskedStopBySIGKILLIsNoSignOfDamage(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	if err := os.WriteFile(e.Layout.ClaudeExe(oldV)+".x", []byte("junk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(e.Layout.ClaudeExe(oldV)+".x", e.Layout.ClaudeExe(oldV)); err != nil {
		t.Fatal(err)
	}
	e.Advance(executableCheckInterval)
	e.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateExited, Signal: "killed", Asked: true})
	e.Settle()
	if b, _ := os.ReadFile(e.Layout.ClaudeExe(oldV)); string(b) != "junk" {
		t.Fatalf("repaired after an asked stop: %q", b)
	}
}

func TestWithRestartNowEveryServiceSwitchesInTurnWithoutWaitingForIdle(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) {
		w.update = "restart = \"now\"\n"
		w.busy["a"], w.busy["b"], w.busy[core.EntryFolder] = true, true, true
	}})
	e.publish(newV)
	e.updateNow()
	e.Settle()
	// The canary is the first ordinary folder, busy as it is; the rest wait for its verdict.
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) || e.exeOf("b") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("a %q b %q", e.exeOf("a"), e.exeOf("b"))
	}
	e.Signal("a", "c1", "SessionStart", nil)
	e.Settle()
	if e.exeOf("b") != e.Layout.ClaudeExe(newV) || e.exeOf(core.EntryFolder) != e.Layout.ClaudeExe(newV) ||
		e.versionState(newV) != items.InUse {
		t.Fatalf("entry %q state %q", e.exeOf(core.EntryFolder), e.versionState(newV))
	}
	if len(e.EventsOf("version_switch_delayed")) != 0 {
		t.Fatal("a wait was told")
	}
}

func TestWithRestartIdleABusyFolderStillWaits(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.busy["a"], w.busy["b"], w.busy[core.EntryFolder] = true, true, true }})
	e.publish(newV)
	e.byItself()
	e.Settle()
	if e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("a %q", e.exeOf("a"))
	}
}

// A version that came by itself waits for a busy folder as long as update.idle_limit says.
func TestAVersionWaitsForIdleFoldersAsLongAsItMay(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) {
		w.update = "idle_limit = \"2h\"\n"
		w.busy["a"], w.busy["b"], w.busy[core.EntryFolder] = true, true, true
	}})
	e.publish(newV)
	e.byItself()
	e.Settle()
	e.Advance(2*time.Hour - time.Minute)
	if e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("before two hours: %q", e.exeOf("a"))
	}
	e.Advance(2 * time.Minute)
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) || e.exeOf("b") != e.Layout.ClaudeExe(oldV) {
		t.Errorf("after two hours: a %q, b %q", e.exeOf("a"), e.exeOf("b"))
	}
	e.Signal("a", "c1", "SessionStart", nil)
	e.Settle()
	if e.exeOf("b") != e.Layout.ClaudeExe(newV) {
		t.Errorf("the next one: %q", e.exeOf("b"))
	}
	off := newEnv(t, setup{world: func(w *world) {
		w.update = "idle_limit = \"2h\"\n"
		w.busy["a"], w.busy["b"], w.busy[core.EntryFolder] = true, true, true
	}})
	off.publish(newV)
	off.byItself()
	off.Settle()
	off.w.update = "idle_limit = \"2h\"\nclaude = \"off\"\n"
	off.Restart()
	off.Advance(3 * time.Hour)
	if off.exeOf("a") != off.Layout.ClaudeExe(oldV) {
		t.Errorf("with the updates turned off: %q", off.exeOf("a"))
	}
}

func TestWithRestartNowASwitchWaitsWhileAJobThatNoRestartMayCutIsUnderWay(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) {
		w.update = "restart = \"now\"\n"
		w.busy["a"], w.busy["b"], w.busy[core.EntryFolder] = true, true, true
	}})
	e.w.jobs.Set("backup", true)
	e.publish(newV)
	e.updateNow()
	e.Settle()
	if e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("switched during the job: %q", e.exeOf("a"))
	}
	e.w.jobs.Set("backup", false)
	e.Settle()
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("after the job: %q", e.exeOf("a"))
	}
}

func TestARepairMovesABusyServiceOnlyOnceIdleEvenWithRestartNow(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(l layout.Layout) { plant(t, l, ranV, content(ranV)) },
		world: func(w *world) { withRan(w); w.busy["a"] = true; w.update = "restart = \"now\"\n" }})
	breakOld(t, e.Layout)
	e.Advance(executableCheckInterval)
	if e.exeOf("b") != e.Layout.ClaudeExe(ranV) || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("a %q b %q", e.exeOf("a"), e.exeOf("b"))
	}
	e.w.setBusy("a", false)
	e.Settle()
	if e.exeOf("a") != e.Layout.ClaudeExe(ranV) {
		t.Fatalf("a %q", e.exeOf("a"))
	}
}

func TestThreeSilentRunsInARowOnAVersionHashItsExecutableAndRepairIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.site.AddVersion(t, oldV, platform, content(oldV))
	// A write in place that keeps the size and the mode; the hard link shares it.
	damaged := append([]byte(nil), content(oldV)...)
	damaged[len(damaged)-2] ^= 1
	if err := os.WriteFile(e.Layout.ClaudeExe(oldV), damaged, 0o755); err != nil {
		t.Fatal(err)
	}
	silent := func(pid int) {
		e.w.c.Notify(services.NotifyRunLog, services.RunLog{Folder: "a", PID: pid, Silent: true})
		e.Settle()
	}
	silent(7001)
	silent(7002)
	if ev := e.EventsOf("claude_repaired"); len(ev) != 0 {
		t.Fatalf("repaired after two runs: %+v", ev)
	}
	silent(7003)
	b, err := os.ReadFile(e.Layout.ClaudeExe(oldV))
	if err != nil || string(b) != string(content(oldV)) {
		t.Fatalf("not repaired after three silent runs: %v", err)
	}
	if ev := e.EventsOf("claude_repaired"); len(ev) != 1 {
		t.Fatalf("events %+v", ev)
	}
}

func TestARunWithADebugLogBreaksTheRowOfSilentRuns(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	damaged := append([]byte(nil), content(oldV)...)
	damaged[len(damaged)-2] ^= 1
	if err := os.WriteFile(e.Layout.ClaudeExe(oldV), damaged, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, silent := range []bool{true, true, false, true, true} {
		e.w.c.Notify(services.NotifyRunLog, services.RunLog{Folder: "a", PID: 7001 + i, Silent: silent})
		e.Settle()
	}
	if ev := e.EventsOf("claude_repaired"); len(ev) != 0 {
		t.Fatalf("repaired without three in a row: %+v", ev)
	}
}
