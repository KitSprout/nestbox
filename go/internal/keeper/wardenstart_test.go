package keeper

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/keeper/versionfile"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

// fakeWarden is a new warden executable placed where a version stands,
// <data>/versions/nestbox/<ver>/nestbox: a hard link to this test binary
// (keptLinks), which notes each start and does what the mode file says
// (placedWarden in main_test.go), so the test plays that warden through the
// relay and decides when, or whether, it says hello.
type fakeWarden struct {
	exe, launches, mode string
}

func placeWarden(t *testing.T, l layout.Layout, ver string) fakeWarden {
	t.Helper()
	dir := l.NestboxDir(ver)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fw := fakeWarden{exe: filepath.Join(dir, "nestbox"), launches: filepath.Join(dir, "launches"), mode: filepath.Join(dir, "mode")}
	fw.link(t)
	return fw
}

// link makes the warden's file a hard link to this test binary.
func (f fakeWarden) link(t *testing.T) {
	t.Helper()
	if err := linkTestBinary(f.exe); err != nil {
		t.Fatal(err)
	}
}

// replace makes the warden's file a file of its own with content, so a change
// of it does not reach this test binary. The new file is renamed over the
// link: the path never goes missing while a start of this test binary may be
// checked by it (keptLinks).
func (f fakeWarden) replace(t *testing.T, content []byte) {
	t.Helper()
	tmp := f.exe + ".new"
	writeExecutable(t, tmp, content, 0o700)
	if err := os.Rename(tmp, f.exe); err != nil {
		t.Fatal(err)
	}
}

// private makes the warden's file a small file of its own, to spoil; it is
// never started.
func (f fakeWarden) private(t *testing.T) { t.Helper(); f.replace(t, []byte("#!/bin/sh\nexit 0\n")) }

func (f fakeWarden) setMode(t *testing.T, m string) {
	t.Helper()
	if err := os.WriteFile(f.mode, []byte(m), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f fakeWarden) starts(t *testing.T) int { t.Helper(); return len(readLaunches(t, f.launches)) }

// repoint points the symlink link at target in one step, as an update moves
// bin/nestbox.
func repoint(t *testing.T, link, target string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	tmp := link + ".new"
	if err := os.Symlink(target, tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, link); err != nil {
		t.Fatal(err)
	}
}

// healthKnownGood asks for health and checks the known-good version it names.
func (h *harness) healthKnownGood(id, want string) ipc.Message {
	h.t.Helper()
	r := h.request(ipc.Message{Type: ipc.TypeHealth, ID: id})
	if r.Type != ipc.TypeHealthReply || r.KnownGoodWarden != want {
		h.t.Fatalf("health: %+v, want a health_reply naming the known-good warden %s", r, want)
	}
	return r
}

// waitWaiters waits until n timers of the fake clock are waiting (without
// clock.BlockUntil's panic, which would abort the test binary).
func (h *harness) waitWaiters(n int, what string) {
	h.t.Helper()
	for deadline := realClock.Now().Add(patience); realClock.Now().Before(deadline); pause(5 * time.Millisecond) {
		if h.clk.Waiters() == n {
			return
		}
	}
	h.t.Fatalf("%s: %d timers waiting, want %d; log:\n%s", what, h.clk.Waiters(), n, h.logText())
}

// passWait lets the keeper's next wait pass, which is to be one of d, once it is set. What a
// test sees of the keeper before, a record or the start of a warden, comes before that: a
// clock that is moved on it alone can be too early, and the wait then never ends.
func (h *harness) passWait(d time.Duration) {
	h.t.Helper()
	due := h.clk.Now().Add(d)
	eventually(h.t, "a wait of "+d.String(), func() bool { next, ok := h.clk.Next(); return ok && next.Equal(due) })
	h.clk.AdvanceTo(due)
}

// exitHook is a Config.Exit for in-process tests: it notes each exit code.
func exitHook(c *Config) chan int {
	codes := make(chan int, 4)
	c.Exit = func(code int) { codes <- code }
	return codes
}

// The known-good warden is the version that bin/nestbox names, whichever keeper runs:
// a warden that starts again is of that one, and every warden is told its version.
//
//gate:slow starts the keeper twice over real services and wardens
func TestTheKnownGoodWardenIsWhatTheLinkNames(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.5.7")
	h := startHarness(t, l)
	if m := h.hello(); m.KnownGoodWarden != harnessVersion {
		t.Fatalf("without the link the hello names %q, want %s", m.KnownGoodWarden, harnessVersion)
	}
	repoint(t, l.Bin(), fw.exe)
	h.healthKnownGood("h1", "0.5.7")
	h.endWarden()
	waitLaunches(t, fw.launches, 1)
	if m := h.keeperHello(); m.KnownGoodWarden != "0.5.7" || m.Version != harnessVersion {
		t.Fatalf("the next hello: %+v", m)
	}
	h.stop()
	repoint(t, l.Bin(), ownExe(t))
	h = startHarness(t, l)
	if m := h.hello(); m.KnownGoodWarden != harnessVersion || fw.starts(t) != 1 {
		t.Fatalf("once the link names this keeper: %+v, the other started %d times", m, fw.starts(t))
	}
}

// Where the link names something that no keeper of this form placed, the keeper's own
// executable is the warden.
func TestALinkElsewhereNamesNoWarden(t *testing.T) {
	t.Parallel()
	for name, target := range map[string]func(l layout.Layout) string{
		"a program beside the versions":   func(l layout.Layout) string { return filepath.Join(l.Home, "nestbox") },
		"a version of the earlier form":   func(l layout.Layout) string { return l.NestboxExe("0.4.1") },
		"a program in a version's folder": func(l layout.Layout) string { return filepath.Join(l.NestboxDir("0.5.7"), "other") },
	} {
		l := newLayout(t)
		k, _ := quietKeeper(l)
		k.cfg.WardenExe = ownExe(t)
		exe := target(l)
		if err := os.MkdirAll(filepath.Dir(exe), 0o700); err != nil {
			t.Fatal(err)
		}
		writeExecutable(t, exe, []byte("#!/bin/sh\n"), 0o700)
		repoint(t, l.Bin(), exe)
		if got, v := k.knownGood(); got != ownExe(t) || v != k.cfg.Version {
			t.Errorf("%s: %s of version %s", name, got, v)
		}
	}
}

// The new version's keeper starts its own executable whether or not the link could be
// moved yet, however it came to the switch.
func TestTheKeeperOfASwitchKeepsItsOwnWarden(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*switchlog.Journal){
		"it goes on with the start": handedOver,
		"it had succeeded":          func(j *switchlog.Journal) { j.Stage, j.Driver = switchlog.StageDone, goneDriver() },
		"it is given up": func(j *switchlog.Journal) {
			byInstall(j)
			j.Kind, j.Stage, j.Driver = switchlog.KindRolling, switchlog.StageStart, goneDriver()
			j.Trial = &switchlog.Trial{Attempts: trialFailLimit, Failures: make([]switchlog.Failure, trialFailLimit)}
		},
	} {
		l := switchHost(t)
		repoint(t, l.Bin(), placeWarden(t, l, "0.5.7").exe)
		if err := putFile(filepath.Join(l.Bin()+".switch", "in the way"), ""); err != nil {
			t.Fatal(err)
		}
		k, _ := quietKeeper(l)
		k.cfg.Version, k.cfg.WardenExe = switchTo, l.NestboxExe(switchTo)
		k.cfg.Exec = func(string, []string, []string) error { return nil }
		if _, v := k.knownGood(); v != "0.5.7" {
			t.Fatalf("%s: before it the known-good warden is %s", name, v)
		}
		writeJournal(t, l, aSwitch(change))
		k.open(nil)
		k.settleSwitch()
		k.stopHealthWatch()
		if exe, v := k.knownGood(); v != switchTo || exe != resolved(t, l.NestboxExe(switchTo)) {
			t.Errorf("%s: the known-good warden is %s, %s", name, v, exe)
		}
	}
}

// A known-good warden whose file no longer passes the checks, or cannot run, is not
// started: the keeper starts its own executable, says why, once however often a warden
// starts, and leaves the services alone.
//
//gate:slow runs real wardens and services as processes through several starts
func TestAKnownGoodWardenThatCannotBeUsed(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		spoil   func(fw fakeWarden) error
		refused bool // by its check; else it could not be started
	}{
		"gone":             {func(fw fakeWarden) error { return os.Remove(fw.exe) }, true},
		"group-writable":   {func(fw fakeWarden) error { return os.Chmod(fw.exe, 0o720) }, true},
		"not executable":   {func(fw fakeWarden) error { return os.Chmod(fw.exe, 0o600) }, true},
		"interpreter gone": {func(fw fakeWarden) error { return os.WriteFile(fw.exe, []byte("#!/nonexistent/sh\n"), 0o700) }, false},
		"not a program":    {func(fw fakeWarden) error { return os.WriteFile(fw.exe, []byte("\x00\x01 this is no program\n"), 0o700) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLayout(t)
			fw := placeWarden(t, l, "0.5.7")
			h := startHarness(t, l)
			h.hello()
			a := h.startAll("1", shSpec("a", sleepy))[0]
			repoint(t, l.Bin(), fw.exe)
			fw.private(t)
			if err := tc.spoil(fw); err != nil {
				t.Fatal(err)
			}
			h.endWarden() // it starts again at once
			if m := h.hello(); m.KnownGoodWarden != harnessVersion {
				t.Errorf("its own warden is told that %s is the known-good one", m.KnownGoodWarden)
			}
			if tc.refused {
				if m := h.waitMsg(ipc.TypePendingRecords); m.Records[0].Kind != ipc.RecordWardenFileRefused || m.Records[0].Version != "0.5.7" {
					t.Errorf("the records: %+v", m.Records)
				}
			} else {
				h.waitRecord("warden.start", func(r logx.Record) bool {
					return r.Code == "known_good_unusable" && r.Attr("known_good_version") == "0.5.7"
				})
			}
			h.endWarden()
			h.waitRecord("warden.restart", nil)
			h.passWait(h.retry(1))
			h.hello()
			if n := len(h.findRecords("warden.file_refused", nil)); tc.refused && n != 1 {
				t.Errorf("told %d times", n)
			}
			if fw.starts(t) != 0 {
				t.Error("it was started")
			}
			// Put right it is started again, and a later fault is told anew.
			_ = os.Remove(fw.exe)
			fw.link(t)
			h.endWarden()
			h.waitRecords("warden.restart", 2)
			h.passWait(h.retry(2))
			if m := h.hello(); m.KnownGoodWarden != "0.5.7" || fw.starts(t) != 1 {
				t.Errorf("once it was put right: %s, started %d times", m.KnownGoodWarden, fw.starts(t))
			}
			mustAlive(t, "beside its own warden", a)
		})
	}
}

// The file of a version: its owner alone may write it, and it is the version's own.
func TestTheChecksOfAVersionsFile(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.5.7")
	if err := versionfile.CheckFile(fw.exe, os.Getuid()); err != nil {
		t.Fatalf("own file refused: %v", err)
	}
	if err := versionfile.CheckFile(fw.exe, os.Getuid()+1); err == nil || !strings.Contains(err.Error(), "owned") {
		t.Fatalf("a file of another uid: %v, want an error naming the owner", err)
	}
	dir := l.NestboxDir("0.5.8")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target, exe := filepath.Join(dir, "nestbox-real"), filepath.Join(dir, "nestbox")
	writeExecutable(t, target, []byte("#!/bin/sh\n"), 0o700)
	if err := os.Symlink("nestbox-real", exe); err != nil {
		t.Fatal(err)
	}
	if got, err := versionfile.Check(l, exe, "0.5.8"); err != nil || got != resolved(t, target) {
		t.Fatalf("a link inside its folder: %q, %v; want %q", got, err, resolved(t, target))
	}
	repoint(t, exe, fw.exe)
	if _, err := versionfile.Check(l, exe, "0.5.8"); logx.CodeOf(err) != ipc.CodeOutsideVersion {
		t.Fatalf("a link into another version's folder: %v", err)
	}
	for _, x := range []struct{ exe, version string }{{fw.exe, "0.5.8"}, {fw.exe, "../0.5.7"}, {"nestbox", "0.5.7"}, {fw.exe, ""}} {
		if err := versionfile.CheckPath(l, x.exe, x.version); logx.CodeOf(err) != ipc.CodeNotVersionPath {
			t.Errorf("%+v: %v", x, err)
		}
	}
}

// An old warden that does not end when it is asked to is killed after the stop grace, and
// only then does the new version's start.
func TestAnOldWardenThatDoesNotEndForASwitch(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	r := startRolling(t, l, func(c *Config) { c.WardenEnv = append(c.WardenEnv, "NESTBOX_HELPER_IGNORE_TERM=1") })
	old := readState(t, l).Warden
	if old == nil {
		t.Fatal("no warden recorded")
	}
	r.mustSwitch(aSwitch(byItself))
	r.waitWaiters(1, "the stop grace")
	r.clk.Advance(ipc.StopGrace - time.Millisecond)
	if !proc.Alive(sysProcs, old.PID, old.Start) || len(r.findRecords("switch.warden", nil)) != 0 {
		t.Fatal("before the stop grace the old warden has ended, or the new one has started")
	}
	r.clk.Advance(time.Millisecond)
	r.waitRecord("warden.stop", func(r logx.Record) bool { return r.Code == "stop_grace_passed" })
	r.newWarden(1)
	r.waitRecord("warden.exit", attrs("exit", "signal: killed"))
	if proc.Alive(sysProcs, old.PID, old.Start) {
		t.Fatal("the old warden survived the stop grace")
	}
	mustAlive(t, "after it", r.up...)
}

// The state file only grows: a file written by a newer keeper, with keys this one does
// not know, loads, and a keeper that has run on it leaves them as they were for the
// newer one to find again.
func TestStateFileGrowsOnly(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	newer := `{
  "schema": 2,
  "desired": {"specs": [{"kind": "folder", "name": "a", "exe": "/bin/sh", "args": ["-c", "x"], "cwd": "/", "env": null, "tty": false,
    "restart": {"delays": ["0s"], "stable_after": "10m0s"}, "stop_grace": "30s", "start_delay": "0s", "spec_id": "x",
    "a_later_field": 1}], "disabled": [{"kind": "folder", "name": "b"}], "holds": [{"kind": "folder", "name": "a", "module": "online", "reason": "r"}], "a_later_list": []},
  "services": [],
  "pending_records": [{"at": "2026-11-18T08:00:00Z", "kind": "service_exited", "detail": "a exit 1"}],
  "a_later_key": {"x": 1}
}
`
	if err := os.WriteFile(l.KeeperFile(), []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := statefile.Load(l.KeeperFile())
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Desired.Disabled) != 1 || len(st.Desired.Specs) != 1 || len(st.Desired.Holds) != 1 || len(st.PendingRecords) != 1 {
		t.Fatalf("newer file loaded as %+v", st)
	}

	p := filepath.Join(t.TempDir(), "keeper.json")
	if err := statefile.Save(p, st); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"schema", "desired", "services", "pending_records", "processes", "a_later_key"} {
		if _, ok := keys[k]; !ok {
			t.Errorf("written file lacks %q:\n%s", k, b)
		}
	}
	if string(keys["schema"]) != "2" {
		t.Errorf("schema %s, want 2", keys["schema"])
	}

	h := startHarness(t, l)
	h.hello()
	if m := h.waitMsg(ipc.TypePendingRecords); len(m.Records) != 1 || m.Records[0].Kind != ipc.RecordServiceExited {
		t.Fatalf("the stored record: %+v", m.Records)
	}
	h.stop()
	if b, err = os.ReadFile(l.KeeperFile()); err != nil {
		t.Fatal(err)
	}
	var again struct {
		Later struct{ X int } `json:"a_later_key"`
	}
	if err := json.Unmarshal(b, &again); err != nil || again.Later.X != 1 {
		t.Fatalf("after a run of this keeper the later key is %+v, %v:\n%s", again, err, b)
	}
}

// The keeper's stop (the system service manager's SIGTERM, and the stop before an
// exec) ends the warden with SIGTERM to its pid, not only by closing its
// link: a warden that does not read the link ends within the grace, not
// killed after it.
func TestKeeperStopSendsWardenTerm(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	mark := filepath.Join(l.Home, "warden-term")
	// The relay notes the SIGTERM it gets in the mark file; it handles
	// SIGTERM before it connects, so its hello means it is ready.
	h := startHarnessWith(t, l, func(c *Config) { c.WardenEnv = append(c.WardenEnv, "NESTBOX_HELPER_TERM_MARK="+mark) })
	h.hello()
	h.stopAfter(mark) // which a warden without the SIGTERM never writes
}

// startingKeeper is a new version's keeper in its start check, whose waits are half as
// long, and the codes it exits with.
func startingKeeper(t *testing.T, tweak func(*Config)) (*harness, chan int) {
	t.Helper()
	l := switchHost(t)
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) {
		byItself(j)
		j.Stage, j.Driver, j.Trial.Attempts = switchlog.StageKeeper, ownDriver(), 1
	}))
	var codes chan int
	h, _ := nextKeeper(t, l, func(c *Config) {
		c.TimerScale = 0.5
		codes = exitHook(c)
		tweak(c)
	})
	h.keeperHello()
	h.sayHello("warden", switchTo)
	h.waitSwitchState(switchlog.StageStart, false)
	return h, codes
}

// A new version's keeper that has answered health is not ended by the watch on it.
func TestANewKeeperThatAnsweredHealthIsNotEnded(t *testing.T) {
	t.Parallel()
	h, codes := startingKeeper(t, func(*Config) {})
	h.healthKnownGood("h", readJournal(t, h.layout).From)
	h.clk.Advance(newKeeperHealthWithin / 2)
	h.waitRecord("keeper.health_watch", func(r logx.Record) bool { return r.Level == logx.Info && r.Attr("within") == "2m30s" })
	select {
	case code := <-codes:
		t.Fatalf("it exited (%d)", code)
	default:
	}
}

// stallClock is the fake clock, except that Now blocks while stalled: the
// keeper's loop asks it for the time while it handles a health request, so a
// stalled clock hangs the loop there, as a deadlock would.
type stallClock struct {
	*clocktest.Fake
	stalled atomic.Bool
	blocked chan struct{} // closed when a Now call first blocks
	release chan struct{} // closed to let it go on
	once    sync.Once
}

func (c *stallClock) Now() time.Time {
	if c.stalled.Load() {
		c.once.Do(func() { close(c.blocked) })
		<-c.release
	}
	return c.Fake.Now()
}

// The watch runs apart from the keeper's loop, so it ends a keeper whose loop hangs, here
// in the middle of a health request that it has not answered.
func TestTheHealthWatchEndsAKeeperWhoseLoopHangs(t *testing.T) {
	t.Parallel()
	sc := &stallClock{blocked: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(sc.release) }) }
	h, codes := startingKeeper(t, func(c *Config) {
		sc.Fake = c.Clock.(*clocktest.Fake)
		c.Clock = sc
	})
	t.Cleanup(release) // before the harness stops the keeper
	sc.stalled.Store(true)
	h.send(ipc.Message{Type: ipc.TypeHealth, ID: "h"})
	select {
	case <-sc.blocked:
	case <-within(patience):
		t.Fatal("the loop never asked the clock while handling health")
	}
	h.clk.Advance(newKeeperHealthWithin / 2)
	select {
	case code := <-codes:
		if code == 0 {
			t.Fatal("exited with 0, want non-zero")
		}
	case <-within(patience):
		t.Fatalf("no exit while the loop hangs; log:\n%s", h.logText())
	}
	sc.stalled.Store(false)
	release()
}
