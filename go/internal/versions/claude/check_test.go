package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/download"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
	"nestbox/internal/versions/items"
)

// userSettings writes Claude Code's user settings file.
func userSettings(t *testing.T, l layout.Layout, json string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(l.UserSettings()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.UserSettings(), []byte(json), 0o600); err != nil {
		t.Fatal(err)
	}
}

// setUpdate replaces the settings in force with these lines of the
// host file's [update] table.
func (e *env) setUpdate(lines string) {
	e.T.Helper()
	reg, err := settings.NewRegistry(keySwitchDelayed, keyMode, coredecl.KeyCheckInterval, coredecl.KeyCheckFailedAfter)
	if err != nil {
		e.T.Fatal(err)
	}
	text := string(settings.NewFile(settings.HostFile)) + "[update]\n" + lines
	set, rep := reg.Parse(map[settings.File][]byte{settings.HostFile: []byte(text)})
	if set == nil {
		e.T.Fatalf("settings: %v", rep.Problems)
	}
	e.w.c.SettingsFiles().Replace(set)
	e.Settle()
}

func (e *env) claudeUpdate() map[string]any {
	v := e.m.Versions()
	st := map[string]any{"mode": v.Mode, "channel": e.m.channel, "last_outcome": v.Outcome, "last_reason": v.Reason, "last_found": e.m.standing().Version,
		"last_check_at": v.LastCheckAt, "last_success_at": items.Stamp(e.m.chk.lastSuccess), "check_warning": e.m.checkWarning(), "waiting": "", "rollout": ""}
	if v.Switch != nil {
		st["waiting"], st["rollout"] = v.Switch.To, v.Switch.Stage
	}
	return st
}

// fast is a short check interval and failure limit, so a test advances
// the clock through few executable checks.
const fast = "check_interval = \"1h\"\ncheck_failed_after = \"3h\"\n"

func TestTheAutoModeChecksEveryIntervalWithoutBeingAsked(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.update = fast }})
	e.publish(newV)
	if e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("switched before a check: %q", e.exeOf("a"))
	}
	e.Advance(time.Hour)
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("a %q after the periodic check", e.exeOf("a"))
	}
	u := e.claudeUpdate()
	if u["mode"] != "auto" || u["channel"] != "latest" || u["last_outcome"] != api.OutcomeSwitching || u["last_check_at"] == "" {
		t.Fatalf("claude_update %+v", u)
	}
}

func TestTheOffModeChecksNothingUntilUpdateNow(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.update = fast + "claude = \"off\"\n" }})
	e.publish(newV)
	e.Advance(3 * time.Hour)
	if e.site.Hits("/latest") != 0 || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("off mode checked: hits %d a %q", e.site.Hits("/latest"), e.exeOf("a"))
	}
	e.updateNow()
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("update now in off mode: a %q", e.exeOf("a"))
	}
}

func TestSwitchingToOffStopsThePeriodicCheck(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.update = fast }})
	hits := e.site.Hits("/latest")
	e.setUpdate(fast + "claude = \"off\"\n")
	e.publish(newV)
	e.Advance(3 * time.Hour)
	if e.site.Hits("/latest") != hits {
		t.Fatalf("checked in off mode: %d hits", e.site.Hits("/latest")-hits)
	}
	e.setUpdate(fast)
	e.Advance(time.Hour)
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("back to auto: a %q", e.exeOf("a"))
	}
}

func TestTheChannelFollowsAutoUpdatesChannelAndNothingBelowTheFloorIsTaken(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	// No autoUpdatesChannel: latest.
	e.publish("2.1.351")
	e.site.AddVersion(t, "2.1.352", platform, content("2.1.352"))
	e.site.SetChannel("stable", "2.1.352")
	e.site.AddVersion(t, "2.1.355", platform, content("2.1.355"))
	e.site.SetChannel("latest", "2.1.355")
	userSettings(t, e.Layout, `{"autoUpdatesChannel": "stable", "minimumVersion": "2.1.353"}`)
	latest := e.site.Hits("/latest")
	e.updateNow()
	if e.claudeUpdate()["channel"] != "stable" || e.claudeUpdate()["last_outcome"] != api.OutcomeRefused {
		t.Fatalf("claude_update %+v", e.claudeUpdate())
	}
	if e.site.Hits("/2.1.352/manifest.json") != 0 || e.site.Hits("/latest") != latest {
		t.Fatal("a version below minimumVersion, or the other channel, was fetched")
	}
	userSettings(t, e.Layout, `{"autoUpdatesChannel": "stable"}`)
	e.updateNow()
	if e.exeOf("a") != e.Layout.ClaudeExe("2.1.352") {
		t.Fatalf("stable not followed: a %q", e.exeOf("a"))
	}
}

func TestFailingChecksPastTheLimitOpenOneEventThatASuccessCloses(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.update = fast }})
	// The site names no version on the channel: every check fails.
	e.Advance(2 * time.Hour)
	if e.claudeUpdate()["check_warning"] != false {
		t.Fatalf("warning before the limit: %+v", e.claudeUpdate())
	}
	for i := 0; i < 2; i++ {
		e.Advance(time.Hour)
	}
	open := func() int {
		n := 0
		for _, ev := range e.Events(false) {
			if ev.Code == "claude_check_failed" && ev.Key == "box" {
				n++
			}
		}
		return n
	}
	if open() != 1 || e.claudeUpdate()["check_warning"] != true || e.claudeUpdate()["last_outcome"] != api.OutcomeCheckFailed {
		t.Fatalf("open %d claude_update %+v", open(), e.claudeUpdate())
	}
	e.site.SetChannel("latest", oldV)
	e.Advance(time.Hour)
	if open() != 0 || e.claudeUpdate()["check_warning"] != false {
		t.Fatalf("after a success: open %d claude_update %+v", open(), e.claudeUpdate())
	}
}

func TestAHeldVersionIsRetriedOnlyAfterNestboxChanged(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.limited[newV] = true; w.update = fast }})
	e.publish(newV)
	e.updateNow()
	e.Settle()
	if e.versionState(newV) != "held" {
		t.Fatalf("state %q", e.versionState(newV))
	}
	e.Advance(time.Hour)
	if e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatal("a held version was retried by the same nestbox")
	}
	// Recorded as held by an older nestbox: the periodic check retries it.
	if err := e.w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE versions_items SET held_by = '0.9.0' WHERE version = ?`, newV)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.Restart()
	e.Keeper.Hello()
	e.Advance(time.Hour)
	if e.versionState(newV) != "held" || e.site.Hits("/"+newV+"/manifest.json") < 2 {
		t.Fatalf("not retried: state %q hits %d", e.versionState(newV), e.site.Hits("/"+newV+"/manifest.json"))
	}
}

func TestACanaryWhoseSessionSendsNoHookSignalHoldsTheVersion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	var seen []core.CapabilitySeen
	e.w.c.On(core.OnNotify(core.NotifyCapabilitySeen, core.Report, func(data any) { seen = append(seen, data.(core.CapabilitySeen)) }))
	e.publish(newV)
	e.updateNow()
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("a %q", e.exeOf("a"))
	}
	e.w.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: "a",
		Running: []string{"c1"}, Unsignalled: []string{"c1"}})
	e.Settle()
	e.Advance(api.OnlineWait)
	if !slices.Equal(seen, []core.CapabilitySeen{{Version: newV, Capability: "service_plugin"}}) {
		t.Errorf("told %+v", seen)
	}
	if e.versionState(newV) != "held" || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("state %q a %q", e.versionState(newV), e.exeOf("a"))
	}
}

func TestTheSweepDeletesOnlyVersionsNothingRunsOrStartsFrom(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(l layout.Layout) {
		for _, v := range []string{"2.1.345", "2.1.348", "2.1.349"} {
			plant(t, l, v, content(v))
		}
	}, world: func(w *world) {
		w.rows = []string{`('2.1.349', 'verified', '', '', 0, 1)`, `('2.1.345', 'bad', 'not_online', '', 0, 0)`,
			`('2.1.348', 'verified', '', '', 0, 1)`}
	}})
	// 2.1.349 is the previous usable version.
	e.m.previous = "2.1.349"
	e.m.saveState()
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	for v, want := range map[string]bool{oldV: true, "2.1.349": true, "2.1.348": false, "2.1.345": false} {
		_, err := os.Stat(e.Layout.ClaudeExe(v))
		if (err == nil) != want {
			t.Errorf("%s present %v, want %v", v, err == nil, want)
		}
	}
	if e.versionState("2.1.345") != "bad" || e.versionState("2.1.348") != "none" {
		t.Fatalf("rows: bad %q verified %q", e.versionState("2.1.345"), e.versionState("2.1.348"))
	}
}

// The copy of the data made before a conversion goes back with the Claude Code
// it was used with.
func TestTheSweepLeavesTheVersionThatABackupSetNames(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(l layout.Layout) {
		for _, v := range []string{"2.1.345", "2.1.348"} {
			plant(t, l, v, content(v))
		}
		set := l.BackupSet("set-20270302T141007Z-0.4.1")
		if err := os.MkdirAll(set, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := switchlog.WriteList(set, &switchlog.List{ID: filepath.Base(set), Versions: switchlog.Versions{Nestbox: "0.4.1", ClaudeCode: "2.1.345"}}); err != nil {
			t.Fatal(err)
		}
	}})
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	for v, want := range map[string]bool{"2.1.345": true, "2.1.348": false} {
		if _, err := os.Stat(e.Layout.ClaudeExe(v)); (err == nil) != want {
			t.Errorf("%s present %v, want %v", v, err == nil, want)
		}
	}
}

func TestTheSweepDeletesNothingWhileTheJournalCannotBeRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(l layout.Layout) {
		plant(t, l, "2.1.348", content("2.1.348"))
		if err := os.MkdirAll(filepath.Dir(l.SwitchJournal()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(l.SwitchJournal(), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}})
	there := func() bool {
		e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
		e.Settle()
		_, err := os.Stat(e.Layout.ClaudeExe("2.1.348"))
		return err == nil
	}
	if !there() {
		t.Error("a version that the journal may name was deleted")
	}
	if err := os.Remove(e.Layout.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	if there() { // the lock of the versions was let go
		t.Error("the next sweep deleted nothing")
	}
}

// A folder whose name has not the form of a version is somebody else's.
func TestTheSweepLeavesAFolderThatIsNoVersion(t *testing.T) {
	t.Parallel()
	var folder string
	others := []string{"my-notes", "2.1", "2.1.348-old", "2.1.348 copy", "my-notes.partial"}
	e := newEnv(t, setup{before: func(l layout.Layout) {
		folder = l.ClaudeVersions()
		plant(t, l, "2.1.348", content("2.1.348"))
		for _, name := range others {
			if err := os.MkdirAll(filepath.Join(folder, name), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}})
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	for _, name := range others {
		if _, err := os.Stat(filepath.Join(folder, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(e.Layout.ClaudeExe("2.1.348")); err == nil {
		t.Error("2.1.348 was not deleted")
	}
}

func TestTheSweepLeavesTheInstallLockFileAloneAndNamesOnlyVersionsItDeleted(t *testing.T) {
	t.Parallel()
	var lock string
	e := newEnv(t, setup{before: func(l layout.Layout) {
		plant(t, l, "2.1.348", content("2.1.348"))
		lock = filepath.Join(l.ClaudeVersions(), ".lock")
		if err := os.WriteFile(lock, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}, world: func(w *world) {
		w.rows = []string{`('2.1.348', 'verified', '', '', 0, 1)`}
	}})
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	if _, err := os.Stat(lock); err != nil {
		t.Errorf("the lock file: %v", err)
	}
	if _, err := os.Stat(e.Layout.ClaudeExe("2.1.348")); err == nil {
		t.Errorf("2.1.348 was not deleted")
	}
	for _, r := range e.Logs.Records() {
		if r.Msg == "unused Claude Code versions deleted" && strings.Contains(fmt.Sprint(r.Attrs), ".lock") {
			t.Errorf("the log names the lock file as a version: %v", r.Attrs)
		}
	}
}

func TestTheSweepKeepsAVersionARunningServiceStillUses(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.busy["b"] = true }})
	e.publish(newV)
	e.updateNow()
	e.Signal("a", "c1", "SessionStart", nil)
	// b still runs the old version; the new one is tried on a and the entry.
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	for _, v := range []string{oldV, newV} {
		if _, err := os.Stat(e.Layout.ClaudeExe(v)); err != nil {
			t.Fatalf("%s deleted while in use: %v", v, err)
		}
	}
}

func TestAnUnreadableUserSettingsFileFallsBackToLatestAndTheCheckGoesOn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.publish(newV)
	userSettings(t, e.Layout, `{"autoUpdatesChannel": "stable",`)
	e.updateNow()
	if e.claudeUpdate()["last_outcome"] == api.OutcomeCheckFailed || e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("claude_update %+v, a %q", e.claudeUpdate(), e.exeOf("a"))
	}
}

func TestTheSweepLeavesAFolderAloneWhenADownloadStartsAfterItsKeepListWasTaken(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(l layout.Layout) { plant(t, l, "2.1.348", content("2.1.348")) }})
	// The download begins after the sweep took its keep list and before its
	// worker lists the folder.
	e.m.sweepListed = func() { e.m.taking.Store(true) }
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	if _, err := os.Stat(e.Layout.ClaudeExe("2.1.348")); err != nil {
		t.Fatalf("the sweep removed a folder while a download ran: %v", err)
	}
}

// otherInstall starts, as install does in its own process, an install of v
// into the warden's versions folder whose download waits until the returned
// release is called; done gives its outcome. It returns once the install
// holds the install lock and its partial folder exists.
func otherInstall(t *testing.T, e *env, v string) (release func(), done <-chan error) {
	t.Helper()
	e.site.AddVersion(t, v, platform, content(v))
	other, err := download.New(e.site.Config(t, e.Layout, platform, clock.Real(), e.w.c.Log()))
	if err != nil {
		t.Fatal(err)
	}
	man, err := other.Manifest(context.Background(), v)
	if err != nil {
		t.Fatal(err)
	}
	release = e.site.Hold("/" + v + "/" + platform + "/claude")
	t.Cleanup(release)
	ch := make(chan error, 1)
	go func() {
		_, err := other.Install(context.Background(), man)
		ch <- err
	}()
	partial := filepath.Dir(e.Layout.ClaudeExe(v)) + ".partial"
	rc := clock.Real()
	for deadline := rc.Now().Add(10 * time.Second); ; _ = clock.Sleep(context.Background(), rc, 5*time.Millisecond) {
		if _, err := os.Stat(partial); err == nil {
			break
		}
		if rc.Now().After(deadline) {
			t.Fatal("the other install never began its download")
		}
	}
	return release, ch
}

func TestTheSweepLeavesAPartialFolderAnotherInstallIsDownloadingInto(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	release, done := otherInstall(t, e, "2.1.365")
	partial := filepath.Dir(e.Layout.ClaudeExe("2.1.365")) + ".partial"
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	if _, err := os.Stat(partial); err != nil {
		t.Fatalf("the sweep removed the folder another install was downloading into: %v", err)
	}
	release()
	if err := clocktest.Receive(t, "the end of the other install", done); err != nil {
		t.Fatalf("the other install: %v", err)
	}
	// With no install under way, a partial folder an install left behind
	// goes at the next sweep.
	if err := os.Mkdir(partial, 0o700); err != nil {
		t.Fatal(err)
	}
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	if _, err := os.Stat(partial); err == nil {
		t.Fatal("a partial folder left behind was kept")
	}
}

// A rerun of install downloads a version newer than the one in use and
// records it; install goes on using it (its login and entry steps) while the
// warden runs the version in use. The sweep keeps the version install has
// just recorded, and lets it go an hour later.
func TestTheSweepKeepsTheVersionARerunOfInstallHasJustRecorded(t *testing.T) {
	t.Parallel()
	const installed = "2.1.365"
	e := newEnv(t, setup{before: func(l layout.Layout) { plant(t, l, installed, content(installed)) }})
	err := e.w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT OR REPLACE INTO setup_steps VALUES (?, ?, ?)`, sysservice.ClaudeRow,
			`{"version":"`+installed+`","sha256":"`+sum(content(installed))+`","channel":"latest"}`, e.w.c.Now().Unix())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	if _, err := os.Stat(e.Layout.ClaudeExe(installed)); err != nil {
		t.Fatalf("the sweep deleted the version install has just recorded: %v", err)
	}
	e.Advance(installKept + time.Minute)
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	if _, err := os.Stat(e.Layout.ClaudeExe(installed)); err == nil {
		t.Fatal("the version install recorded long ago is still kept, though nothing runs it")
	}
}

// The sweep takes the install lock before it reads what to keep, so an
// install that records its version under the lock is either seen or still
// holds the lock.
func TestTheSweepTakesTheInstallLockBeforeItReadsWhatToKeep(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(l layout.Layout) { plant(t, l, "2.1.348", content("2.1.348")) }})
	release, err := download.Lock(e.Layout)
	if err != nil {
		t.Fatal(err)
	}
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	release()
	if _, err := os.Stat(e.Layout.ClaudeExe("2.1.348")); err != nil {
		t.Fatal("the sweep deleted a version while an install held the lock")
	}
}

func TestTheSweepLeavesTheVersionsAloneUntilTheVersionInstallVerifiedIsInUse(t *testing.T) {
	t.Parallel()
	// Install has put its version in place and not yet recorded it.
	e := newEnv(t, setup{world: func(w *world) { w.noInst = true }})
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	if _, err := os.Stat(e.Layout.ClaudeExe(oldV)); err != nil {
		t.Fatalf("the sweep removed the version install had just put in place: %v", err)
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
	if e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("a %q", e.exeOf("a"))
	}
}

func TestAHostThatSleepsChecksByTheCalendar(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{laptop: true, world: func(w *world) { w.update = fast }})
	e.publish(newV)
	e.Clock.Sleep(time.Hour)
	e.Advance(time.Minute)
	if u := e.claudeUpdate(); u["last_outcome"] != api.OutcomeSwitching {
		t.Fatalf("a minute after a sleep of the check interval: %+v", u)
	}
}

func TestChecksThatFailOnAHostThatSleepsWarnByTheCalendar(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{laptop: true, world: func(w *world) { w.update = fast }})
	// The site names no version on the channel: every check fails.
	for range 4 {
		e.Clock.Sleep(time.Hour)
		e.Advance(time.Minute)
	}
	if u := e.claudeUpdate(); u["check_warning"] != true || len(e.EventsOf("claude_check_failed")) != 1 {
		t.Fatalf("after four hours of failing checks, most of them asleep: %+v", u)
	}
}

func TestACheckThatFallsDueInASleepWhileAnotherRunsWaitsForIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{laptop: true, world: func(w *world) { w.update = fast }})
	e.publish(newV)
	e.m.taking.Store(true) // a download of update now, as the lid is closed
	e.Clock.Sleep(3 * time.Hour)
	e.Advance(5 * time.Minute) // a loop kept busy fails the harness
	if u := e.claudeUpdate(); u["last_outcome"] == api.OutcomeSwitching {
		t.Fatalf("a check ran beside another: %+v", u)
	}
	e.m.taking.Store(false)
	e.Advance(time.Minute)
	if u := e.claudeUpdate(); u["last_outcome"] != api.OutcomeSwitching {
		t.Fatalf("a minute after the other ended: %+v", u)
	}
}

func TestACheckThatFailedIsTriedAgainAfterAnHour(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{laptop: true, world: func(w *world) { w.update = "check_interval = \"24h\"\n" }})
	// The host wakes and its network is not back yet: the site is not reached.
	e.Clock.Sleep(24 * time.Hour)
	e.Advance(time.Minute)
	if u := e.claudeUpdate(); u["last_outcome"] != api.OutcomeCheckFailed {
		t.Fatalf("the check after the sleep: %+v", u)
	}
	e.publish(newV)
	e.Advance(time.Hour)
	if u := e.claudeUpdate(); u["last_outcome"] != api.OutcomeSwitching {
		t.Fatalf("an hour after a check that failed: %+v", u)
	}
}

// A laptop awake eight hours a day.
func TestASwitchThatWaitsIsToldByTheCalendar(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{laptop: true, folders: []string{"a", "b"}, world: func(w *world) { w.busy["b"], w.delay = true, "48h" }})
	e.w.setBusy(core.EntryFolder, true)
	e.publish(newV)
	e.byItself()
	e.Signal("a", "c1", "SessionStart", nil)
	e.Advance(8 * time.Hour)
	e.Clock.Sleep(16 * time.Hour)
	e.Advance(8 * time.Hour)
	if n := len(e.EventsOf("version_switch_delayed")); n != 0 {
		t.Fatalf("%d told after a day and a half", n)
	}
	e.Clock.Sleep(16 * time.Hour)
	e.Advance(time.Hour)
	if n := len(e.EventsOf("version_switch_delayed")); n != 2 {
		t.Fatalf("%d told after two days, want the entry and b", n)
	}
}

// A service whose version is not known, as one that was being replaced when this warden
// came, keeps every version; once the new one runs the others go.
func TestNothingIsSweptWhileAServiceOfAnUnknownVersionStillEnds(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(l layout.Layout) { plant(t, l, "2.1.348", content("2.1.348")) }})
	there := func() bool {
		e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.Clock.Now()})
		e.Settle()
		_, err := os.Stat(e.Layout.ClaudeExe("2.1.348"))
		return err == nil
	}
	e.Keeper.Lingers = true
	e.publish(newV)
	e.updateNow()
	e.Restart()
	if !there() {
		t.Fatal("swept before the keeper said what runs")
	}
	e.Keeper.Hello()
	e.Settle()
	if !there() {
		t.Fatal("swept while a still ends")
	}
	e.Keeper.EndStopped()
	e.Settle()
	if there() {
		t.Error("not swept once every version is known")
	}
}

// A look finds and records what a check does, in either mode, and fetches nothing; what it
// found is taken by the next periodic check at the time that had, not sooner.
func TestALookFetchesNothingAndRecordsWhatACheckDoes(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"auto", "off"} {
		e := newEnv(t, setup{world: func(w *world) { w.update = fast + "claude = \"" + mode + "\"\n" }})
		look := func() *api.ClaudeVersions {
			t.Helper()
			done := false
			e.m.Look(func() { done = true })
			e.Settle()
			if !done {
				t.Fatal("not told of the end")
			}
			return e.m.Versions()
		}
		e.publish(oldV)
		if v := look(); v.Outcome != "up_to_date" || v.Available != "" || v.LastCheckAt == "" || v.CheckFailedSince != "" || v.Mode != mode || v.Version != oldV || v.State != "ok" {
			t.Errorf("%s: %+v", mode, v)
		}
		e.publish(newV)
		e.Advance(30 * time.Minute)
		if v := look(); v.Outcome != "new_version" || v.Available != newV || v.Switch != nil {
			t.Errorf("%s: %+v", mode, v)
		}
		if n := e.site.Hits(manifestPath) + e.site.Hits(exePath); n != 0 || e.versionState(newV) != items.Available {
			t.Errorf("%s: %d files were asked for, the version is %s", mode, n, e.versionState(newV))
		}
		e.site.Set("/latest", nil)
		if v := look(); v.Outcome != "check_failed" || v.Reason != "fetch_failed" || v.CheckFailedSince == "" {
			t.Errorf("%s: %+v", mode, v)
		}
		e.publish(newV)
		e.Advance(30 * time.Minute)
		if took := !e.m.ro.Over(); took != (mode == "auto") {
			t.Errorf("%s: an hour after the first check: %+v", mode, e.m.ro)
		}
	}
}

// What nestbox version says of a rollout: the stage, when its trial ends, and the folders
// that must be idle first; once it failed, how it went and who asked.
func TestTheFormOfASwitchOfClaudeCodeUnderWayAndAfter(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.busy["a"], w.busy["b"], w.bad[newV] = true, true, "down" }})
	e.w.setBusy(core.EntryFolder, true)
	e.publish(newV)
	e.byItself()
	v := e.m.Versions()
	if s := v.Switch; v.Outcome != "switching" || s == nil || s.To != newV || s.Stage != "canary" || s.WaitingFor != "idle" || len(s.Folders) != 3 || s.Since == "" || s.EndsAt != "" {
		t.Fatalf("while it waits: %+v, %+v", v, v.Switch)
	}
	e.w.setBusy("a", false)
	e.Settle()
	if s := e.m.Versions().Switch; s == nil || s.EndsAt == "" || s.WaitingFor != "" {
		t.Fatalf("on trial: %+v", s)
	}
	e.updateNow()
	e.Advance(2 * api.OnlineWait)
	for _, f := range []string{"a", "b"} {
		e.w.setBusy(f, false)
	}
	e.Advance(2 * api.OnlineWait)
	v = e.m.Versions()
	if l := v.LastSwitch; v.Outcome != "bad" || v.Available != newV || v.Switch != nil || l == nil || l.From != oldV || l.To != newV || l.Outcome != "returned" || l.Code != "not_online" ||
		l.AskedBy == nil || l.AskedBy.Type != "terminal" || l.At == "" {
		t.Errorf("after it: %+v, %+v", v, v.LastSwitch)
	}
}

// While a new nestbox brings the services over, which can take days, a new Claude Code
// still comes; in the stages that stop and start everything it waits.
func TestANewClaudeCodeComesWhileNestboxBringsTheServicesOver(t *testing.T) {
	t.Parallel()
	at := func(stage string) *switchlog.Journal {
		j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerAutomatic, Kind: switchlog.KindRolling, From: "0.9.0", To: "1.0.0", Driver: &switchlog.Driver{PID: 1}}
		j.Begin(stage, coretest.Start)
		return j
	}
	for stage, goesOn := range map[string]bool{switchlog.StageWarden: false, switchlog.StageServices: true, switchlog.StageKeeper: false} {
		e := newEnv(t, setup{world: func(w *world) { w.update = fast }})
		e.SwitchGoesTo(at(stage))
		e.publish(newV)
		e.Advance(time.Hour)
		if came := e.exeOf("a") == e.Layout.ClaudeExe(newV); came != goesOn {
			t.Errorf("%s: a runs %q", stage, e.exeOf("a"))
		}
		j := at(stage)
		j.End(switchlog.OutcomeDone, "", "", e.Clock.Now())
		e.SwitchGoesTo(j)
		e.Advance(time.Minute)
		if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
			t.Errorf("%s: after the switch a runs %q", stage, e.exeOf("a"))
		}
	}
}

// What a session showed of its hooks holds for its run, also where the wait begins again
// meanwhile since the network was away.
func TestHooksThatDoNotRunAreNotForgottenWhenTheNetworkComesBack(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.publish(newV)
	e.updateNow()
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.says(f, facts.Verdict{State: "down", Reason: "unreachable"})
	}
	e.Settle()
	e.w.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: "a", Running: []string{"c1"}, Unsignalled: []string{"c1"}})
	e.Advance(time.Minute)
	e.w.setBusy("b", true) // another look at the rollout
	e.Settle()
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.says(f, facts.Verdict{State: "online"})
	}
	e.Settle()
	if e.versionState(newV) != "held" {
		t.Errorf("the version is %s; rollout %+v", e.versionState(newV), e.m.ro)
	}
}

// stateWords is how Claude Code's updates stand in a few words.
func (m *Part) stateWords() string { return m.standing().Text() }
