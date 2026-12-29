package keeper

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/keeper/versionfile"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

// fakeWarden is a new warden executable placed where an upgrade expects it,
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

// restore links the warden's file to this test binary again.
func (f fakeWarden) restore(t *testing.T) {
	t.Helper()
	if err := os.Remove(f.exe); err != nil {
		t.Fatal(err)
	}
	f.link(t)
}

func (f fakeWarden) setMode(t *testing.T, m string) {
	t.Helper()
	if err := os.WriteFile(f.mode, []byte(m), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f fakeWarden) starts(t *testing.T) int { t.Helper(); return len(readLaunches(t, f.launches)) }

func knownGood(st statefile.State) statefile.KnownGoodWarden {
	if st.WardenVersions == nil || st.WardenVersions.KnownGood == nil {
		return statefile.KnownGoodWarden{}
	}
	return *st.WardenVersions.KnownGood
}

func trialOf(st statefile.State) *statefile.WardenTrial {
	if st.WardenVersions == nil {
		return nil
	}
	return st.WardenVersions.Trial
}

func badOf(st statefile.State) []string {
	if st.WardenVersions == nil {
		return nil
	}
	return st.WardenVersions.Bad
}

func (h *harness) upgrade(id, exe, version string) ipc.Message {
	h.t.Helper()
	return h.request(ipc.Message{Type: ipc.TypeUpgradeWarden, ID: id, Exe: exe, Version: version})
}

// stableAfter is how long a new warden's start must run before it becomes the
// known-good warden (unscaled).
const stableAfter = knownGoodAfter

// upgradeHealthy upgrades the warden to fw (version ver), which says hello at
// once, lets its start run 10 minutes on the fake clock, and waits until the
// keeper records it as the known-good warden.
func upgradeHealthy(t *testing.T, h *harness, fw fakeWarden, ver string) {
	t.Helper()
	before := fw.starts(t)
	if r := h.upgrade("up", fw.exe, ver); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	waitLaunches(t, fw.launches, before+1)
	h.keeperHello()
	h.sayHello("warden", ver)
	h.waitTrialHello(ver, 1)
	h.clk.Advance(stableAfter)
	waitStateFile(t, h.layout, "the new warden known-good", func(st statefile.State) bool {
		return knownGood(st).Version == ver && trialOf(st) == nil
	})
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

// A new warden that says hello within its 60 s is trusted at once (its
// messages are acted on, it is told what runs) and becomes the known-good
// warden only once its start has run 10 minutes; until then the upgrade
// stays open and health_reply names the previous known-good version. The
// services never stop: no supervisor is told anything.
func TestUpgradeWardenHealthy(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	h := startHarness(t, l)
	h.hello()
	ab := h.startAll("1", shSpec("a", sleepy), shSpec("b", sleepy))
	a, b := ab[0], ab[1]
	old := readState(t, l).Warden
	if old == nil {
		t.Fatal("no warden recorded")
	}
	h.drainEvents()

	if r := h.upgrade("u", fw.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	waitLaunches(t, fw.launches, 1)
	h.keeperHello()
	eventually(t, "the old warden's end", func() bool { return !proc.Alive(sysProcs, old.PID, old.Start) })
	h.waitTrialStart(1)
	h.clk.Advance(30 * time.Second) // the hello comes 30 s into the start
	h.sayHello("warden", "0.2.0")
	// The hello is handled as today: the new warden is told what runs, and
	// its messages are acted on.
	h.waitState("a", ipc.StateRunning)
	h.waitState("b", ipc.StateRunning)
	h.waitTrialHello("0.2.0", 1)
	if r := h.healthKnownGood("h1", harnessVersion); len(r.Services) != 2 {
		t.Fatalf("the new warden's health: %+v", r)
	}
	if r := h.upgrade("u2", fw.exe, "0.2.0"); r.OK || r.Code != ipc.CodeTrialRunning {
		t.Fatalf("upgrade_warden while the trial is open: %+v, want refused", r)
	}
	h.stillWaiting(1, "the 10 minutes from the start")
	h.clk.Advance(stableAfter - 30*time.Second - time.Millisecond)
	h.stillWaiting(1, "1 ms before 10 minutes from the start")
	if st := readState(t, l); trialOf(st) == nil || knownGood(st).Version != harnessVersion {
		t.Fatalf("promoted before 10 minutes from its start: trial %+v, known-good %+v", trialOf(st), knownGood(st))
	}
	h.clk.Advance(time.Millisecond)
	st := waitStateFile(t, l, "the new warden known-good", func(st statefile.State) bool { return trialOf(st) == nil })
	if got, want := knownGood(st), (statefile.KnownGoodWarden{Exe: resolved(t, fw.exe), Version: "0.2.0", Keeper: harnessVersion}); got != want {
		t.Fatalf("known-good %+v, want %+v", got, want)
	}
	if len(badOf(st)) != 0 || len(st.PendingRecords) != 0 {
		t.Fatalf("bad %v, records %+v after a good upgrade", badOf(st), st.PendingRecords)
	}
	h.healthKnownGood("h2", "0.2.0")
	mustAlive(t, "after the upgrade", a, b)
	if n := fw.starts(t); n != 1 {
		t.Fatalf("the new warden started %d times, want 1", n)
	}
}

// The keeper's hello names the known-good warden's version, so a starting
// warden can tell whether it is on trial before it answers: the first
// warden (the keeper's own executable) is told its own version; a new
// warden on trial is told the previous one, however far its trial has gone;
// once it is the known-good warden, its next start is told its own.
func TestHelloNamesKnownGoodWarden(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	h := startHarness(t, l)
	if m := h.hello(); m.KnownGoodWarden != harnessVersion {
		t.Fatalf("the first warden's hello names the known-good warden %q, want %s", m.KnownGoodWarden, harnessVersion)
	}
	if r := h.upgrade("u", fw.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	waitLaunches(t, fw.launches, 1)
	if m := h.keeperHello(); m.KnownGoodWarden != harnessVersion {
		t.Fatalf("the trial warden's hello names %q, want the previous known-good %s", m.KnownGoodWarden, harnessVersion)
	}
	h.sayHello("warden", "0.2.0")
	h.waitTrialHello("0.2.0", 1)
	h.clk.Advance(stableAfter)
	waitStateFile(t, l, "the new warden known-good", func(st statefile.State) bool { return knownGood(st).Version == "0.2.0" && trialOf(st) == nil })
	h.endWarden() // the restart rule starts the known-good warden again
	waitLaunches(t, fw.launches, 2)
	if m := h.keeperHello(); m.KnownGoodWarden != "0.2.0" {
		t.Fatalf("the known-good warden's next hello names %q, want 0.2.0", m.KnownGoodWarden)
	}
}

// A new warden that never says hello is started three times, at once and
// then after the warden restart delays (10 s, 30 s), each with 60 s for its
// hello; then the known-good warden is back, the version is on the keeper's
// bad list, and one nestbox_rolled_back record is delivered, once. The
// services run throughout.
//
//gate:slow runs real wardens and services as processes through several starts
func TestUpgradeWardenThreeStrikes(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	h := startHarness(t, l)
	h.hello()
	ab := h.startAll("1", shSpec("a", sleepy), shSpec("b", sleepy))
	a, b := ab[0], ab[1]
	h.drainEvents()

	if r := h.upgrade("u", fw.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	for i, d := range []time.Duration{0, 10 * time.Second, 30 * time.Second} {
		n := i + 1
		if d > 0 {
			h.waitRecord("warden.trial.fail", attrs("start", itoa(n-1)))
			h.stillWaiting(1, fmt.Sprintf("the delay before start %d", n))
			h.clk.Advance(d - time.Millisecond)
			h.stillWaiting(1, fmt.Sprintf("the delay before start %d, 1 ms early", n))
			if got := fw.starts(t); got != n-1 {
				t.Fatalf("start %d came before its delay ended", n)
			}
			h.clk.Advance(time.Millisecond)
		}
		h.waitTrialStart(n)
		waitLaunches(t, fw.launches, n)
		h.keeperHello() // it connects; the test never answers
		h.stillWaiting(1, fmt.Sprintf("start %d's hello wait", n))
		h.clk.Advance(60*time.Second - time.Millisecond)
		h.stillWaiting(1, fmt.Sprintf("start %d's hello wait, 1 ms early", n))
		h.clk.Advance(time.Millisecond)
	}

	// Rolled back: the known-good warden starts at once.
	h.hello()
	m := h.waitMsg(ipc.TypePendingRecords)
	want := ipc.Record{Kind: ipc.RecordRolledBack, Version: "0.2.0", Detail: "warden 0.2.0 -> " + harnessVersion + ": no hello within 60s in 3 starts"}
	if len(m.Records) != 1 || m.Records[0].Kind != want.Kind || m.Records[0].Version != want.Version || m.Records[0].Detail != want.Detail {
		t.Fatalf("records %+v, want one %+v", m.Records, want)
	}
	h.waitState("a", ipc.StateRunning)
	h.waitState("b", ipc.StateRunning)
	st := readState(t, l)
	if trialOf(st) != nil || !reflect.DeepEqual(badOf(st), []string{"0.2.0"}) {
		t.Fatalf("trial %+v, bad %v; want no trial and bad [0.2.0]", trialOf(st), badOf(st))
	}
	if got, want := knownGood(st), (statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: harnessVersion}); got != want {
		t.Fatalf("known-good %+v, want %+v", got, want)
	}
	if len(st.PendingRecords) != 0 {
		t.Fatalf("records kept after delivery: %+v", st.PendingRecords)
	}
	if n := fw.starts(t); n != 3 {
		t.Fatalf("the new warden started %d times, want 3", n)
	}
	mustAlive(t, "after the rollback", a, b)

	// Delivered once: the known-good warden ends and starts again; its hello
	// brings no record.
	h.endWarden()
	h.hello()
	h.waitState("a", ipc.StateRunning)
	h.waitState("b", ipc.StateRunning)
	for _, m := range h.pending {
		if m.Type == ipc.TypePendingRecords {
			t.Fatalf("records delivered again: %+v", m.Records)
		}
	}
	if n := fw.starts(t); n != 3 {
		t.Fatalf("the rolled-back warden started again (%d starts)", n)
	}
}

// The trial's waits are the keeper's own and scale with TimerScale (here
// 0.5: 60 s for the hello is 30 s, stop_grace 15 s, the restart delays 5 s
// and 15 s, the 10 minutes a start must run 5 minutes). A trial warden that
// ignores SIGTERM is killed after stop_grace; one that exits before its hello
// has used a start too; the third start says hello and is kept.
//
//gate:slow starts the keeper twice over real services and wardens
func TestTrialWaitsScaledKillAndExit(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	fw.setMode(t, "hang")
	h := startHarnessWith(t, l, func(c *Config) { c.TimerScale = 0.5 })
	h.hello()
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
	a := h.waitState("a", ipc.StateRunning)
	if r := h.upgrade("u", fw.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}

	// Start 1 hangs: no hello within the scaled 30 s, SIGTERM ignored, killed
	// after the scaled 15 s.
	waitLaunches(t, fw.launches, 1)
	h.waitTrialStart(1)
	hung := readState(t, l).Warden
	if hung == nil {
		t.Fatal("the trial warden is not recorded")
	}
	h.clk.Advance(30*time.Second - time.Millisecond)
	h.stillWaiting(1, "the scaled hello wait 1 ms early")
	h.clk.Advance(time.Millisecond)
	h.waitRecord("warden.trial.no_hello", attrs("wait", "30s"))
	h.stillWaiting(1, "stop_grace for the trial warden")
	h.clk.Advance(15*time.Second - time.Millisecond)
	h.stillWaiting(1, "the scaled stop_grace 1 ms early")
	pause(50 * time.Millisecond)
	if !proc.Alive(sysProcs, hung.PID, hung.Start) {
		t.Fatal("the hung trial warden is gone before stop_grace (it ignores SIGTERM)")
	}
	fw.setMode(t, "exit")
	h.clk.Advance(time.Millisecond)
	h.waitRecord("warden.trial.fail", attrs("start", "1"))
	if proc.Alive(sysProcs, hung.PID, hung.Start) {
		t.Fatal("the hung trial warden survived stop_grace")
	}

	// Start 2 after the scaled 5 s exits at once: a start used.
	h.stillWaiting(1, "the delay before start 2")
	h.clk.Advance(5*time.Second - time.Millisecond)
	h.stillWaiting(1, "the delay before start 2, 1 ms early")
	h.clk.Advance(time.Millisecond)
	waitLaunches(t, fw.launches, 2)
	h.waitTrialFail(2, "exited_before_hello")

	// Start 3 after the scaled 15 s says hello: kept.
	fw.setMode(t, "")
	h.stillWaiting(1, "the delay before start 3")
	h.clk.Advance(15*time.Second - time.Millisecond)
	h.stillWaiting(1, "the delay before start 3, 1 ms early")
	h.clk.Advance(time.Millisecond)
	waitLaunches(t, fw.launches, 3)
	h.keeperHello()
	h.sayHello("warden", "0.2.0")
	h.waitTrialHello("0.2.0", 3)
	h.stillWaiting(1, "the scaled 10 minutes from the start")
	h.clk.Advance(stableAfter/2 - time.Millisecond)
	h.stillWaiting(1, "the scaled 10 minutes from the start, 1 ms early")
	h.clk.Advance(time.Millisecond)
	st := waitStateFile(t, l, "the new warden known-good", func(st statefile.State) bool { return knownGood(st).Version == "0.2.0" })
	if trialOf(st) != nil || len(badOf(st)) != 0 || len(st.PendingRecords) != 0 {
		t.Fatalf("after a good third start: trial %+v, bad %v, records %+v", trialOf(st), badOf(st), st.PendingRecords)
	}
	mustAlive(t, "after the trial", a)
}

// A keeper that starts again starts the known-good warden, not its own
// executable: the same keeper (a reboot), which leaves the record as it was, and
// a keeper of the known-good warden's version, which records it as its own.
//
//gate:slow starts the keeper twice over real services and wardens
func TestKeeperRestartUsesKnownGood(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	h := startHarness(t, l)
	h.hello()
	upgradeHealthy(t, h, fw, "0.2.0")
	h.stop()
	want := statefile.KnownGoodWarden{Exe: resolved(t, fw.exe), Version: "0.2.0", Keeper: harnessVersion}

	h2 := startHarness(t, l)
	waitLaunches(t, fw.launches, 2)
	h2.hello()
	if got := knownGood(readState(t, l)); got != want {
		t.Fatalf("known-good after a restart %+v, want %+v", got, want)
	}
	h2.stop()

	h3 := startHarnessWith(t, l, func(c *Config) { c.Version = "0.2.0" })
	waitLaunches(t, fw.launches, 3)
	h3.hello()
	want.Keeper = "0.2.0"
	if got := knownGood(readState(t, l)); got != want {
		t.Fatalf("known-good under a keeper of its version %+v, want %+v", got, want)
	}
}

// A keeper of another version (a version installed by hand, or a deliberate
// downgrade) starts its own executable and records it, written by its own
// version, even when its version is on the bad list; a trial the other keeper
// left is dropped.
func TestKeeperOfAnotherVersionStartsItsOwn(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw, fw2 := placeWarden(t, l, "0.2.0"), placeWarden(t, l, "0.2.1")
	writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{}, WardenVersions: &statefile.WardenVersions{
		KnownGood: &statefile.KnownGoodWarden{Exe: resolved(t, fw.exe), Version: "0.2.0", Keeper: harnessVersion},
		Trial:     &statefile.WardenTrial{Exe: resolved(t, fw2.exe), Version: "0.2.1", Attempts: 1},
		Bad:       []string{"0.3.0"},
	}})
	h := startHarnessWith(t, l, func(c *Config) { c.Version = "0.3.0" })
	h.hello()
	st := readState(t, l)
	if got, want := knownGood(st), (statefile.KnownGoodWarden{Exe: ownExe(t), Version: "0.3.0", Keeper: "0.3.0"}); got != want {
		t.Fatalf("known-good %+v, want %+v", got, want)
	}
	if trialOf(st) != nil {
		t.Fatalf("the other keeper's trial kept: %+v", trialOf(st))
	}
	if len(h.findRecords("warden.trial", attrs("version", "0.2.1", "starts", "1"))) != 1 {
		t.Fatalf("no log line for the dropped trial:\n%s", h.logText())
	}
	if fw.starts(t) != 0 || fw2.starts(t) != 0 {
		t.Fatalf("started a recorded warden: %d, %d", fw.starts(t), fw2.starts(t))
	}
}

// A known-good warden whose file is gone or no longer passes the file checks
// is not started: the keeper starts its own executable and records it.
func TestKnownGoodUnusableStartsOwn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		spoil func(exe string) error
	}{
		{"gone", os.Remove},
		{"group-writable", func(exe string) error { return os.Chmod(exe, 0o720) }},
		{"not executable", func(exe string) error { return os.Chmod(exe, 0o600) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l := newLayout(t)
			fw := placeWarden(t, l, "0.2.0")
			writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{}, WardenVersions: &statefile.WardenVersions{
				KnownGood: &statefile.KnownGoodWarden{Exe: resolved(t, fw.exe), Version: "0.2.0", Keeper: harnessVersion},
			}})
			fw.private(t)
			if err := tc.spoil(fw.exe); err != nil {
				t.Fatal(err)
			}
			h := startHarness(t, l)
			h.hello()
			if got, want := knownGood(readState(t, l)), (statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: harnessVersion}); got != want {
				t.Fatalf("known-good %+v, want %+v", got, want)
			}
			if fw.starts(t) != 0 {
				t.Fatal("the unusable known-good warden was started")
			}
		})
	}
}

// The state file only grows: a file written by a newer keeper, with keys this
// one does not know, loads; written again it has schema 2 and every key of
// this format; and a keeper started on it delivers its record and records its
// own executable as the known-good warden.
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
	if st.WardenVersions != nil || len(st.Desired.Disabled) != 1 || len(st.Desired.Specs) != 1 || len(st.Desired.Holds) != 1 || len(st.PendingRecords) != 1 {
		t.Fatalf("newer file loaded as %+v", st)
	}

	p := filepath.Join(t.TempDir(), "keeper.json")
	st.WardenVersions = &statefile.WardenVersions{KnownGood: &statefile.KnownGoodWarden{Exe: "/x/nestbox", Version: "0.2.0", Keeper: "0.2.0"}, Bad: []string{"0.1.9"}}
	st.KeeperTrial = &statefile.KeeperTrial{Exe: "/x/versions/nestbox/0.3.0/nestbox", Version: "0.3.0", From: "0.2.0", Attempts: 1}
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
	for _, k := range []string{"schema", "desired", "services", "pending_records", "warden_versions", "keeper_trial"} {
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
	if got, want := knownGood(readState(t, l)), (statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: harnessVersion}); got != want {
		t.Fatalf("known-good %+v, want %+v", got, want)
	}
}

// Every refusal of the upgrade checks gets an ack error and leaves the old warden running:
// nothing is stopped, nothing started.
func TestUpgradeWardenRefused(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{}, WardenVersions: &statefile.WardenVersions{
		KnownGood: &statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: harnessVersion},
		Bad:       []string{"0.0.9"},
	}})
	good := placeWarden(t, l, "0.2.0")
	at := func(ver string) string { return filepath.Join(l.NestboxDir(ver), "nestbox") }
	var placed []fakeWarden
	place := func(ver string, mode os.FileMode) string {
		fw := placeWarden(t, l, ver)
		fw.private(t)
		if err := os.Chmod(fw.exe, mode); err != nil {
			t.Fatal(err)
		}
		placed = append(placed, fw)
		return fw.exe
	}
	place("0.2/0", 0o700)
	place("0.1.0-test", 0o700)
	place("0.0.9", 0o700)
	place("0.3.2", 0o600)
	place("0.3.3", 0o720)
	place("0.3.4", 0o702)
	if err := os.MkdirAll(at("0.3.1"), 0o700); err != nil { // a directory where the file should be
		t.Fatal(err)
	}
	if err := os.MkdirAll(l.NestboxDir("0.3.5"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(good.exe, at("0.3.5")); err != nil { // resolves into another version's folder
		t.Fatal(err)
	}
	elsewhere := filepath.Join(l.Home, "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	writeExecutable(t, filepath.Join(elsewhere, "nestbox"), []byte("#!/bin/sh\n"), 0o700)
	if err := os.Symlink(elsewhere, l.NestboxDir("0.3.6")); err != nil { // the version folder is a link out
		t.Fatal(err)
	}
	cases := []struct{ name, exe, version, want string }{
		{"empty version", at(""), "", "version"},
		{"a version with a slash", at("0.2/0"), "0.2/0", "version"},
		{"version ..", at(".."), "..", "version"},
		{"version .", at("."), ".", "version"},
		{"an executable elsewhere", filepath.Join(l.Home, "nestbox"), "0.2.0", "not"},
		{"an unclean path", l.NestboxDir("0.2.0") + "/../0.2.0/nestbox", "0.2.0", "not"},
		{"a relative path", "versions/nestbox/0.2.0/nestbox", "0.2.0", "not"},
		{"no file", at("0.3.0"), "0.3.0", "no such file"},
		{"a directory", at("0.3.1"), "0.3.1", "regular file"},
		{"not executable", at("0.3.2"), "0.3.2", "executable"},
		{"group-writable", at("0.3.3"), "0.3.3", "writable"},
		{"others-writable", at("0.3.4"), "0.3.4", "writable"},
		{"a symlink out of its folder", at("0.3.5"), "0.3.5", "outside"},
		{"a version folder linked out", at("0.3.6"), "0.3.6", "outside"},
		{"the known-good version", at(harnessVersion), harnessVersion, "known-good"},
		{"a version on the bad list", at("0.0.9"), "0.0.9", "bad"},
	}
	h := startHarness(t, l)
	h.hello()
	old := readState(t, l).Warden
	if old == nil {
		t.Fatal("no warden recorded")
	}
	for i, tc := range cases {
		r := h.upgrade(fmt.Sprint("u", i), tc.exe, tc.version)
		if r.Type != ipc.TypeAck || r.OK || !strings.Contains(r.Error, tc.want) {
			t.Errorf("%s: %+v, want an ack error with %q", tc.name, r, tc.want)
		}
	}
	if r := h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h"}); r.Type != ipc.TypeHealthReply {
		t.Fatalf("the old warden's link after the refusals: %+v", r)
	}
	if w := readState(t, l).Warden; w == nil || w.PID != old.PID || !proc.Alive(sysProcs, old.PID, old.Start) {
		t.Fatalf("the old warden %+v did not stay (now %+v)", old, w)
	}
	for _, fw := range append(placed, good) {
		if n := fw.starts(t); n != 0 {
			t.Fatalf("%s started %d times", fw.exe, n)
		}
	}
	if log := h.logText(); strings.Contains(log, "upgrading the warden") || strings.Contains(log, "warden on trial") {
		t.Fatalf("an upgrade began:\n%s", log)
	}
}

// The file checks need a file owned by the keeper's uid, and accept a
// symlink that stays inside the version's folder; an upgrade is refused
// while a trial runs or the keeper is shutting down (states a test cannot
// reach through the warden link).
func TestUpgradeChecks(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	if err := versionfile.CheckFile(fw.exe, os.Getuid()); err != nil {
		t.Fatalf("own file refused: %v", err)
	}
	if err := versionfile.CheckFile(fw.exe, os.Getuid()+1); err == nil || !strings.Contains(err.Error(), "owned") {
		t.Fatalf("a file of another uid: %v, want an error naming the owner", err)
	}

	dir := l.NestboxDir("0.2.1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "nestbox-real")
	writeExecutable(t, target, []byte("#!/bin/sh\n"), 0o700)
	if err := os.Symlink("nestbox-real", filepath.Join(dir, "nestbox")); err != nil {
		t.Fatal(err)
	}
	k := &keeper{cfg: Config{Layout: l, Version: harnessVersion}, st: statefile.State{WardenVersions: &statefile.WardenVersions{
		KnownGood: &statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: harnessVersion}}}}
	got, err := k.checkUpgrade(filepath.Join(dir, "nestbox"), "0.2.1")
	if err != nil || got != resolved(t, target) {
		t.Fatalf("a symlink inside its folder: %q, %v; want %q", got, err, resolved(t, target))
	}
	if _, err := k.checkUpgrade(fw.exe, "0.2.0"); err != nil {
		t.Fatalf("a good upgrade refused: %v", err)
	}

	k.st.WardenVersions.Trial = &statefile.WardenTrial{Exe: resolved(t, fw.exe), Version: "0.2.0", Attempts: 1}
	if _, err := k.checkUpgrade(filepath.Join(dir, "nestbox"), "0.2.1"); err == nil || !strings.Contains(err.Error(), "trial") {
		t.Fatalf("during a trial: %v, want a refusal naming the trial", err)
	}
	k.st.WardenVersions.Trial = nil
	k.shuttingDown = true
	if _, err := k.checkUpgrade(filepath.Join(dir, "nestbox"), "0.2.1"); err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("while shutting down: %v, want a refusal", err)
	}
}

// Until its qualifying hello, a warden on trial is refused everything (it
// cannot stop, restart or re-spec a service) and is not told service states (a
// service that ends is noted for the warden that says hello); a hello of
// another version or program is not counted.
//
//gate:slow runs real wardens and services as processes through several starts
func TestTrialWardenUnprovenUntilHello(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	flag := filepath.Join(l.Home, "b-exit")
	h := startHarness(t, l)
	h.hello()
	bScript := "trap 'exit 0' INT; while [ ! -f " + flag + " ] && kill -0 $PPID 2>/dev/null; do sleep 0.05; done; rm -f " + flag + "; exit 1"
	a := h.startAll("1", shSpec("a", sleepy), shSpec("b", bScript))[0]
	h.drainEvents()
	if r := h.upgrade("u", fw.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	waitLaunches(t, fw.launches, 1)
	h.keeperHello()
	h.waitTrialStart(1)

	refused := func(what string) {
		t.Helper()
		for i, m := range []ipc.Message{
			{Type: ipc.TypeSetState}, // no specs: would stop a and b
			{Type: ipc.TypeSetState, Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}, Holds: []ipc.Hold{{Service: ipc.Folder("a"), Module: "online", Reason: "x"}}},
			{Type: ipc.TypeStop, Service: ipc.Folder("a"), Mode: ipc.StopNow},
			{Type: ipc.TypeRestart, Service: ipc.Folder("a"), Mode: ipc.StopNow},
			{Type: ipc.TypeStart, Service: ipc.Folder("a")},
			{Type: ipc.TypeLogDebug, Debug: []ipc.DebugSelector{{Selector: "*"}}},
			{Type: ipc.TypeUpgradeKeeper, Exe: fw.exe, Version: "0.2.0"},
			{Type: ipc.TypeGetOutput, Service: ipc.Folder("a")},
			{Type: ipc.TypeHealth},
			{Type: ipc.TypeUpgradeWarden, Exe: fw.exe, Version: "0.2.0"},
		} {
			m.ID = fmt.Sprint(what, i)
			if r := h.request(m); r.Type != ipc.TypeAck || r.OK {
				t.Fatalf("%s: %s answered %+v, want an ack error", what, m.Type, r)
			}
		}
	}
	refused("before any hello")
	_ = os.WriteFile(flag, nil, 0o600)
	waitStateFile(t, l, "b's end noted", func(st statefile.State) bool {
		return len(st.PendingRecords) == 1 && st.PendingRecords[0].Kind == ipc.RecordServiceExited && strings.HasPrefix(st.PendingRecords[0].Detail, "b ")
	})
	h.sayHello("warden", "0.1.9")
	h.sayHello("keeper", "0.2.0")
	refused("after hellos that do not count")
	if len(h.sink.Find("keeper", "warden.trial.hello", "hello_not_counted", "")) != 2 {
		t.Fatalf("the hellos that do not count are not logged:\n%s", h.logText())
	}
	if tr := trialOf(readState(t, l)); tr == nil || tr.Attempts != 1 {
		t.Fatalf("trial %+v, want still on its first start", tr)
	}

	h.sayHello("warden", "0.2.0")
	m := h.waitMsg(ipc.TypePendingRecords)
	if len(m.Records) != 1 || m.Records[0].Kind != ipc.RecordServiceExited {
		t.Fatalf("records %+v, want b's end", m.Records)
	}
	for _, e := range h.pending {
		if e.Type == ipc.TypeServiceState {
			t.Fatalf("the warden on trial was told a service state before its hello: %+v", *e.Proc)
		}
	}
	h.waitState("a", ipc.StateRunning)
	h.waitState("b", ipc.StateRunning)
	h.waitTrialHello("0.2.0", 1)
	h.healthKnownGood("h", harnessVersion) // acted on now, while the trial is still open
	// And told of a service's end now, not left a record.
	_ = os.WriteFile(flag, nil, 0o600)
	h.waitState("b", ipc.StateExited)
	if recs := readState(t, l).PendingRecords; len(recs) != 0 {
		t.Fatalf("records %+v, want none: the proven warden listens", recs)
	}
	h.clk.Advance(stableAfter)
	waitStateFile(t, l, "the new warden known-good", func(st statefile.State) bool { return knownGood(st).Version == "0.2.0" && trialOf(st) == nil })
	mustAlive(t, "after the trial", a)
}

// A keeper that stops mid-trial (a crash, a reboot) leaves the trial in its
// state; the next keeper continues it with the next start, the count kept:
// before the new warden's hello, and inside its 10 minutes after the hello.
//
//gate:slow starts the keeper twice over real services and wardens
func TestTrialContinuesAfterKeeperRestart(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	h := startHarness(t, l)
	h.hello()
	if r := h.upgrade("u", fw.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	waitLaunches(t, fw.launches, 1)
	h.keeperHello()
	h.waitTrialStart(1)
	h.stop()
	if tr := trialOf(readState(t, l)); tr == nil || tr.Attempts != 1 || tr.Version != "0.2.0" {
		t.Fatalf("trial after the keeper stopped: %+v", tr)
	}

	h2 := startHarness(t, l)
	waitLaunches(t, fw.launches, 2)
	h2.keeperHello()
	if tr := trialOf(readState(t, l)); tr == nil || tr.Attempts != 2 {
		t.Fatalf("trial after the next keeper's start: %+v, want start 2", tr)
	}
	h2.sayHello("warden", "0.2.0")
	h2.waitTrialHello("0.2.0", 2)
	h2.clk.Advance(stableAfter - time.Minute)
	h2.stop() // inside the 10 minutes
	if st := readState(t, l); trialOf(st) == nil || trialOf(st).Attempts != 2 || knownGood(st).Version != harnessVersion {
		t.Fatalf("after a keeper stop inside the window: trial %+v, known-good %+v; want the trial open", trialOf(st), knownGood(st))
	}

	h3 := startHarness(t, l)
	waitLaunches(t, fw.launches, 3)
	h3.keeperHello()
	h3.sayHello("warden", "0.2.0")
	h3.waitTrialHello("0.2.0", 3)
	h3.clk.Advance(stableAfter)
	waitStateFile(t, l, "the new warden known-good", func(st statefile.State) bool { return knownGood(st).Version == "0.2.0" && trialOf(st) == nil })
}

// A keeper that starts with a trial whose three starts are used rolls back at
// once: the known-good warden starts, the version goes on the bad list, and
// the record is delivered at its hello.
func TestTrialOfThreeStartsRollsBackAtKeeperStart(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{}, WardenVersions: &statefile.WardenVersions{
		KnownGood: &statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: harnessVersion},
		Trial:     &statefile.WardenTrial{Exe: resolved(t, fw.exe), Version: "0.2.0", Attempts: 3},
	}})
	h := startHarness(t, l)
	h.hello()
	m := h.waitMsg(ipc.TypePendingRecords)
	if len(m.Records) != 1 || m.Records[0].Kind != ipc.RecordRolledBack || m.Records[0].Version != "0.2.0" {
		t.Fatalf("records %+v, want one rolled back from 0.2.0", m.Records)
	}
	st := readState(t, l)
	if trialOf(st) != nil || !reflect.DeepEqual(badOf(st), []string{"0.2.0"}) {
		t.Fatalf("trial %+v, bad %v", trialOf(st), badOf(st))
	}
	if fw.starts(t) != 0 {
		t.Fatal("a fourth start of the new warden")
	}
}

// A start that cannot be made (the file passes the checks but does not run)
// uses its turn, and the count is in the state file before the start: a
// keeper that died right after would not give the new warden a fourth start.
//
//gate:slow runs real wardens and services as processes through several starts
func TestTrialStartThatCannotBeMadeCounts(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	fw.replace(t, []byte("#!/nonexistent/sh\n"))
	h := startHarness(t, l)
	h.hello()
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
	a := h.waitState("a", ipc.StateRunning)
	if r := h.upgrade("u", fw.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	h.waitTrialFail(1, "not_started")
	if tr := trialOf(readState(t, l)); tr == nil || tr.Attempts != 1 {
		t.Fatalf("trial after a start that could not be made: %+v, want 1 start used", tr)
	}
	// It records its own reason, not a missing hello.
	if tr := trialOf(readState(t, l)); len(tr.Failures) != 1 || !strings.HasPrefix(tr.Failures[0], "could not be started (") {
		t.Fatalf("failures %q, want one start that could not be started", tr.Failures)
	}
	fw.restore(t)
	h.stillWaiting(1, "the delay before start 2")
	h.clk.Advance(10 * time.Second)
	waitLaunches(t, fw.launches, 1)
	h.keeperHello()
	h.sayHello("warden", "0.2.0")
	h.waitTrialHello("0.2.0", 2)
	h.clk.Advance(stableAfter)
	waitStateFile(t, l, "the new warden known-good", func(st statefile.State) bool { return knownGood(st).Version == "0.2.0" && trialOf(st) == nil })
	mustAlive(t, "after the trial", a)
}

// Every warden start that is not a trial start makes chooseWarden's choice, not only
// the keeper's first: a known-good warden whose file is removed or damaged
// while the keeper runs is not started again when that warden ends; the
// keeper's own executable is, recorded as known-good by its version, with a
// log line saying why, and the services are not touched (never no usable
// version).
func TestKnownGoodUnusableAtARestartStartsOwn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		spoil func(exe string) error
	}{
		{"removed", os.Remove},
		{"group-writable", func(exe string) error { return os.Chmod(exe, 0o720) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l := newLayout(t)
			fw := placeWarden(t, l, "0.2.0")
			h := startHarness(t, l)
			h.hello()
			h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
			a := h.waitState("a", ipc.StateRunning)
			upgradeHealthy(t, h, fw, "0.2.0")
			newExe := resolved(t, fw.exe) // before the file may go
			ownStarts := func() int {
				return len(h.findRecords("warden.start", func(r logx.Record) bool { return r.Attr("exe") != newExe }))
			}
			before := ownStarts()
			fw.private(t)
			if err := tc.spoil(fw.exe); err != nil {
				t.Fatal(err)
			}

			h.endWarden() // the known-good warden ends; the restart rule starts it at once
			h.hello()
			if n := fw.starts(t); n != 1 {
				t.Fatalf("the unusable known-good warden started again (%d starts)", n)
			}
			// The start's record follows the start, so it can follow the hello.
			eventually(t, "the record of the own executable's start", func() bool { return ownStarts() > before })
			if got := ownStarts(); got != before+1 {
				t.Fatalf("own executable started %d times since the file was spoiled, want 1; log:\n%s", got-before, h.logText())
			}
			if got, want := knownGood(readState(t, l)), (statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: harnessVersion}); got != want {
				t.Fatalf("known-good %+v, want %+v", got, want)
			}
			if len(h.findRecords("warden.file_refused", attrs("version", "0.2.0"))) != 1 {
				t.Fatalf("no record saying why; log:\n%s", h.logText())
			}
			mustAlive(t, "after the fallback", a)
		})
	}
}

// A rollback's start makes the same choice: a known-good warden damaged during
// the trial is not gone back to; the keeper's own executable is, and the
// record names the version actually gone back to.
//
//gate:slow runs real wardens and services as processes through several starts
func TestRollbackFallsBackToOwnWhenKnownGoodUnusable(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	prev := placeWarden(t, l, "0.1.9")
	writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{}, WardenVersions: &statefile.WardenVersions{
		KnownGood: &statefile.KnownGoodWarden{Exe: resolved(t, prev.exe), Version: "0.1.9", Keeper: harnessVersion},
	}})
	next := placeWarden(t, l, "0.2.0")
	next.replace(t, []byte("#!/nonexistent/sh\n")) // passes the checks, never starts
	h := startHarness(t, l)
	waitLaunches(t, prev.launches, 1)
	h.hello()
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
	a := h.waitState("a", ipc.StateRunning)
	if r := h.upgrade("u", next.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	h.waitTrialFail(1, "not_started")
	prev.private(t)
	if err := os.Chmod(prev.exe, 0o720); err != nil {
		t.Fatal(err)
	}
	h.stillWaiting(1, "the delay before start 2")
	h.clk.Advance(10 * time.Second)
	h.waitTrialFail(2, "not_started")
	h.stillWaiting(1, "the delay before start 3")
	h.clk.Advance(30 * time.Second)
	h.hello()
	m := h.waitMsg(ipc.TypePendingRecords)
	// The detail names the version gone back to and why the starts failed:
	// they could not be made, not "no hello"; and the known-good warden's file
	// is reported refused, naming the failed check.
	if len(m.Records) != 2 || m.Records[0].Kind != ipc.RecordWardenFileRefused || m.Records[0].Version != "0.1.9" ||
		!strings.HasPrefix(m.Records[0].Detail, "writable: ") || m.Records[1].Kind != ipc.RecordRolledBack ||
		!strings.HasPrefix(m.Records[1].Detail, "warden 0.2.0 -> "+harnessVersion+": could not be started (") ||
		!strings.HasSuffix(m.Records[1].Detail, ") in 3 starts") {
		t.Fatalf("records %+v, want the refused file and the rollback naming the keeper's own version as gone back to and why", m.Records)
	}
	st := readState(t, l)
	if got, want := knownGood(st), (statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: harnessVersion}); got != want {
		t.Fatalf("known-good %+v, want %+v", got, want)
	}
	if prev.starts(t) != 1 {
		t.Fatalf("the damaged known-good warden started again (%d starts)", prev.starts(t))
	}
	mustAlive(t, "after the rollback", a)
}

// A new warden that says hello and then ends within the 10 minutes from its
// start has failed that start: three such starts roll back like three without
// a hello, and the record says why. Its messages were acted on after each
// hello; the services run throughout.
//
//gate:slow runs real wardens and services as processes through several starts
func TestTrialHelloThenEndedThreeTimesRollsBack(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	h := startHarness(t, l)
	h.hello()
	ab := h.startAll("1", shSpec("a", sleepy), shSpec("b", sleepy))
	a, b := ab[0], ab[1]
	if r := h.upgrade("u", fw.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	for i, d := range []time.Duration{0, 10 * time.Second, 30 * time.Second} {
		n := i + 1
		if d > 0 {
			h.waitTrialFail(n-1, "ended_early")
			h.stillWaiting(1, fmt.Sprintf("the delay before start %d", n))
			h.clk.Advance(d)
		}
		h.waitTrialStart(n)
		waitLaunches(t, fw.launches, n)
		h.keeperHello()
		h.sayHello("warden", "0.2.0")
		h.waitTrialHello("0.2.0", n)
		h.healthKnownGood(fmt.Sprint("h", n), harnessVersion)
		h.clk.Advance(stableAfter - time.Minute) // still inside the window
		if tr := trialOf(readState(t, l)); tr == nil || tr.Attempts != n {
			t.Fatalf("start %d: trial %+v, want it open", n, tr)
		}
		h.endWarden()
	}
	h.hello() // rolled back: the known-good warden
	m := h.waitMsg(ipc.TypePendingRecords)
	want := "warden 0.2.0 -> " + harnessVersion + ": ended within 10m of its start in 3 starts"
	if len(m.Records) != 1 || m.Records[0].Kind != ipc.RecordRolledBack || m.Records[0].Version != "0.2.0" || m.Records[0].Detail != want {
		t.Fatalf("records %+v, want one rolled back with %q", m.Records, want)
	}
	st := readState(t, l)
	if trialOf(st) != nil || !reflect.DeepEqual(badOf(st), []string{"0.2.0"}) || knownGood(st).Version != harnessVersion {
		t.Fatalf("trial %+v, bad %v, known-good %+v", trialOf(st), badOf(st), knownGood(st))
	}
	mustAlive(t, "after the rollback", a, b)
}

// A new warden that says hello and ends once, then stays up, is the
// known-good warden 10 minutes after the start that stayed up; the failed
// start leaves no record.
//
//gate:slow runs real wardens and services as processes through several starts
func TestTrialHelloExitOnceThenStablePromoted(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	h := startHarness(t, l)
	h.hello()
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
	a := h.waitState("a", ipc.StateRunning)
	if r := h.upgrade("u", fw.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	waitLaunches(t, fw.launches, 1)
	h.keeperHello()
	h.sayHello("warden", "0.2.0")
	h.waitTrialHello("0.2.0", 1)
	h.endWarden()
	h.waitTrialFail(1, "ended_early")
	h.clk.Advance(10 * time.Second)
	waitLaunches(t, fw.launches, 2)
	h.keeperHello()
	h.sayHello("warden", "0.2.0")
	h.waitTrialHello("0.2.0", 2)
	h.healthKnownGood("h1", harnessVersion)
	h.clk.Advance(stableAfter)
	st := waitStateFile(t, l, "the new warden known-good", func(st statefile.State) bool { return knownGood(st).Version == "0.2.0" && trialOf(st) == nil })
	if len(badOf(st)) != 0 || len(st.PendingRecords) != 0 {
		t.Fatalf("bad %v, records %+v after a good second start", badOf(st), st.PendingRecords)
	}
	h.healthKnownGood("h2", "0.2.0")
	mustAlive(t, "after the trial", a)
}

// A warden on trial that told the keeper it is ending (a restart of
// everything) and ends inside the trial window is not a failed start: the
// same version starts again with the same count and no failure.
//
//gate:slow runs real wardens and services as processes through several starts
func TestTrialWardenThatAskedToEndIsNotAFailedStart(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	h := startHarness(t, l)
	h.hello()
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
	h.waitState("a", ipc.StateRunning)
	if r := h.upgrade("u", fw.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	waitLaunches(t, fw.launches, 1)
	h.keeperHello()
	h.sayHello("warden", "0.2.0")
	h.waitTrialHello("0.2.0", 1)
	h.request(ipc.Message{Type: ipc.TypeWardenEnding, ID: "e"}) // heard before the link closes
	h.endWarden()
	waitLaunches(t, fw.launches, 2)
	h.keeperHello()
	h.sayHello("warden", "0.2.0")
	h.waitTrialHello("0.2.0", 1)
	st := readState(t, l)
	if tr := trialOf(st); tr == nil || len(tr.Failures) != 0 || tr.Attempts != 1 {
		t.Fatalf("trial after an asked end: %+v", tr)
	}
}

// A known-good warden whose file passes the checks but cannot run (its
// interpreter is gone, or it is no executable at all) is not retried forever:
// the start's error is about the file, so the keeper starts its own
// executable and records it, with a log line saying why.
func TestKnownGoodThatCannotRunStartsOwn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, content string }{
		{"interpreter gone", "#!/nonexistent/sh\n"},
		{"not an executable", "\x00\x01 this is no program\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l := newLayout(t)
			dir := l.NestboxDir("0.2.0")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			exe := filepath.Join(dir, "nestbox")
			writeExecutable(t, exe, []byte(tc.content), 0o700)
			writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{}, WardenVersions: &statefile.WardenVersions{
				KnownGood: &statefile.KnownGoodWarden{Exe: resolved(t, exe), Version: "0.2.0", Keeper: harnessVersion},
			}})
			h := startHarness(t, l)
			h.hello()
			if got, want := knownGood(readState(t, l)), (statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: harnessVersion}); got != want {
				t.Fatalf("known-good %+v, want %+v", got, want)
			}
			if len(h.findRecords("warden.start", func(r logx.Record) bool {
				return r.Code == "known_good_unusable" && r.Attr("known_good") == resolved(t, exe)
			})) != 1 {
				t.Fatalf("no record saying why:\n%s", h.logText())
			}
		})
	}
}

// An old warden that ignores SIGTERM during an upgrade is killed after
// stop_grace, and only then does the trial's first start come; while it ends,
// a second upgrade_warden through the link is refused (a trial is running).
func TestOldWardenIgnoringTermDuringUpgrade(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw, other := placeWarden(t, l, "0.2.0"), placeWarden(t, l, "0.2.1")
	h := startHarnessWith(t, l, func(c *Config) { c.WardenEnv = append(c.WardenEnv, "NESTBOX_HELPER_IGNORE_TERM=1") })
	h.hello()
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
	a := h.waitState("a", ipc.StateRunning)
	old := readState(t, l).Warden
	if old == nil {
		t.Fatal("no warden recorded")
	}
	if r := h.upgrade("u", fw.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	h.waitRecord("warden.upgrade", func(r logx.Record) bool { return r.Level == logx.Info })
	if r := h.upgrade("u2", other.exe, "0.2.1"); r.OK || r.Code != ipc.CodeTrialRunning {
		t.Fatalf("a second upgrade while the old warden ends: %+v, want refused", r)
	}
	h.stillWaiting(1, "stop_grace for the old warden")
	h.clk.Advance(30*time.Second - time.Millisecond)
	h.stillWaiting(1, "stop_grace 1 ms early")
	if !proc.Alive(sysProcs, old.PID, old.Start) || fw.starts(t) != 0 {
		t.Fatalf("before stop_grace: old warden alive %v, trial starts %d; want alive and none", proc.Alive(sysProcs, old.PID, old.Start), fw.starts(t))
	}
	h.clk.Advance(time.Millisecond)
	h.waitRecord("warden.stop", func(r logx.Record) bool { return r.Code == "stop_grace_passed" })
	waitLaunches(t, fw.launches, 1)
	h.keeperHello()
	if proc.Alive(sysProcs, old.PID, old.Start) {
		t.Fatal("the old warden survived stop_grace")
	}
	if len(h.findRecords("warden.exit", attrs("exit", "signal: killed"))) != 1 {
		t.Fatalf("the old warden was not killed:\n%s", h.logText())
	}
	h.sayHello("warden", "0.2.0")
	h.waitTrialHello("0.2.0", 1)
	if other.starts(t) != 0 {
		t.Fatal("the refused upgrade started its warden")
	}
	mustAlive(t, "after the upgrade", a)
}

// The keeper's start order holds during a continued trial: while the warden on
// trial says no hello, the warden wait passes and the services start from the
// stored desired state; the next start's hello then tells it what runs.
//
//gate:slow runs real wardens and services as processes through several starts
func TestWardenWaitFallbackDuringContinuedTrial(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	file := filepath.Join(l.Home, "launches-a")
	writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{}, Desired: statefile.Desired{Specs: []ipc.LaunchSpec{shSpec("a", launchLog(file, "a"))}},
		WardenVersions: &statefile.WardenVersions{
			KnownGood: &statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: harnessVersion},
			Trial:     &statefile.WardenTrial{Exe: resolved(t, fw.exe), Version: "0.2.0", Attempts: 1},
		}})
	h := startHarness(t, l)
	waitLaunches(t, fw.launches, 1)
	h.keeperHello()
	h.clk.BlockUntil(2) // the hello wait and the warden wait
	h.clk.Advance(wardenHelloTimeout)
	h.waitTrialFail(2, "no_hello")
	if got := readLaunches(t, file); len(got) != 0 {
		t.Fatalf("a started before the warden wait passed: %v", got)
	}
	// The third start's delay (30 s) ends with the warden wait (90 s).
	h.clk.Advance(keeperWardenWait - wardenHelloTimeout)
	waitLaunches(t, file, 1)
	waitLaunches(t, fw.launches, 2)
	h.keeperHello()
	if tr := trialOf(readState(t, l)); tr == nil || tr.Attempts != 3 {
		t.Fatalf("trial %+v, want on start 3", tr)
	}
	h.sayHello("warden", "0.2.0")
	h.waitState("a", ipc.StateRunning)
	h.waitTrialHello("0.2.0", 3)
}

// RollBack's log line names the version actually started. Here the
// known-good warden 0.1.9 passes the file checks at the rollback but cannot
// run (its interpreter is gone), so the go-back start falls back to the
// keeper's own executable: the log line and the record both name that one.
//
//gate:slow runs real wardens and services as processes through several starts
func TestRollbackLogNamesTheWardenStarted(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	prev := placeWarden(t, l, "0.1.9")
	writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{}, WardenVersions: &statefile.WardenVersions{
		KnownGood: &statefile.KnownGoodWarden{Exe: resolved(t, prev.exe), Version: "0.1.9", Keeper: harnessVersion},
	}})
	next := placeWarden(t, l, "0.2.0")
	next.replace(t, []byte("#!/nonexistent/sh\n")) // passes the checks, never starts
	h := startHarness(t, l)
	waitLaunches(t, prev.launches, 1)
	h.hello()
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
	a := h.waitState("a", ipc.StateRunning)
	if r := h.upgrade("u", next.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	h.waitTrialFail(1, "not_started")
	prev.replace(t, []byte("#!/nonexistent/sh\n")) // still passes the checks
	h.stillWaiting(1, "the delay before start 2")
	h.clk.Advance(10 * time.Second)
	h.waitTrialFail(2, "not_started")
	h.stillWaiting(1, "the delay before start 3")
	h.clk.Advance(30 * time.Second)
	h.hello()
	if r := h.waitRecord("warden.rollback", nil); r.Attr("from") != "0.2.0" || r.Attr("to") != harnessVersion {
		t.Fatalf("the rollback's record does not name the version started (%s):\n%s", harnessVersion, h.logText())
	}
	if m := h.waitMsg(ipc.TypePendingRecords); len(m.Records) != 1 || !strings.HasPrefix(m.Records[0].Detail, "warden 0.2.0 -> "+harnessVersion+": ") {
		t.Fatalf("records %+v", m.Records)
	}
	if got := knownGood(readState(t, l)); got != (statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: harnessVersion}) {
		t.Fatalf("known-good %+v", got)
	}
	mustAlive(t, "after the rollback", a)
}

// The file of a warden on trial is checked again before each start: one made
// writable by group or others after the upgrade was accepted is not started,
// and leaves a warden_file_refused record naming the check.
//
//gate:slow runs a real warden on trial through a failed start
func TestATrialWardenFileSpoiledAfterTheUpgradeIsNotStarted(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	// A file of its own (a change of its mode must not reach this test
	// binary) that notes its start and ends before any hello.
	fw.replace(t, []byte("#!/bin/sh\necho start >> "+fw.launches+"\nexit 0\n"))
	h := startHarness(t, l)
	h.hello()
	h.request(ipc.Message{Type: ipc.TypeSetState, ID: "1"}) // ends the wait for a desired state
	if r := h.upgrade("u", fw.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	waitLaunches(t, fw.launches, 1)
	h.waitTrialFail(1, "exited_before_hello")
	if err := os.Chmod(fw.exe, 0o720); err != nil {
		t.Fatal(err)
	}
	h.stillWaiting(1, "the delay before start 2")
	h.clk.Advance(10 * time.Second)
	h.waitRecord("warden.trial.fail", attrs("start", "2"))
	if n := fw.starts(t); n != 1 {
		t.Fatalf("the spoiled file was started: %d starts", n)
	}
	h.waitRecord("warden.file_refused", attrs("version", "0.2.0", "check", ipc.CodeWritable))
	st := readState(t, l)
	found := false
	for _, r := range st.PendingRecords {
		found = found || r.Kind == ipc.RecordWardenFileRefused && r.Version == "0.2.0" && strings.HasPrefix(r.Detail, ipc.CodeWritable)
	}
	if !found {
		t.Fatalf("no warden_file_refused record: %+v", st.PendingRecords)
	}
}

// A retry takes the version off the bad list, and only that version.
func TestARetryForgetsTheVersionOnTheBadList(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	k := &keeper{cfg: Config{Layout: l, Version: harnessVersion}, st: statefile.State{WardenVersions: &statefile.WardenVersions{
		Bad: []string{"0.2.0", "0.3.0"}}}}
	k.forgetBad("0.9.9")
	if got := k.bad(); len(got) != 2 {
		t.Fatalf("another version changed the list: %v", got)
	}
	k.forgetBad("0.2.0")
	if got := k.bad(); len(got) != 1 || got[0] != "0.3.0" {
		t.Fatalf("bad list %v", got)
	}
	if got := badOf(readState(t, l)); len(got) != 1 {
		t.Fatalf("saved bad list %v", got)
	}
}

// With a trial time of zero the new warden is the known-good one at its
// hello; the hello is still waited for.
func TestAWardenTrialOfNoTimeEndsAtTheHello(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	h := startHarness(t, l)
	h.hello()
	zero := ipc.Duration(0)
	if r := h.request(ipc.Message{Type: ipc.TypeUpgradeWarden, ID: "u", Exe: fw.exe, Version: "0.2.0", TrialTime: &zero}); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	waitLaunches(t, fw.launches, 1)
	h.keeperHello()
	if st := readState(t, l); knownGood(st).Version == "0.2.0" || trialOf(st) == nil {
		t.Fatalf("known-good before its hello: %+v", st.WardenVersions)
	}
	h.sayHello("warden", "0.2.0")
	waitStateFile(t, h.layout, "the new warden known-good", func(st statefile.State) bool {
		return knownGood(st).Version == "0.2.0" && trialOf(st) == nil
	})
}

func TestAWardenTrialTellsWhenItEnds(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	h := startHarness(t, l)
	h.hello()
	two := ipc.Duration(2 * time.Minute)
	if r := h.request(ipc.Message{Type: ipc.TypeUpgradeWarden, ID: "u", Exe: fw.exe, Version: "0.2.0", TrialTime: &two}); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	waitLaunches(t, fw.launches, 1)
	h.keeperHello()
	h.sayHello("warden", "0.2.0")
	h.waitTrialHello("0.2.0", 1)
	if r := h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h"}); !r.WardenTrialEnds.Equal(h.clk.Now().Add(2 * time.Minute)) {
		t.Fatalf("ends %s", r.WardenTrialEnds)
	}
	h.clk.Advance(2 * time.Minute)
	waitStateFile(t, h.layout, "the new warden known-good", func(st statefile.State) bool { return knownGood(st).Version == "0.2.0" })
}

// The trial's time is kept with the trial, so the next keeper goes on with it.
//
//gate:slow starts the keeper twice over real wardens
func TestATrialsTimeHoldsAcrossAKeeperRestart(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	fw := placeWarden(t, l, "0.2.0")
	h := startHarness(t, l)
	h.hello()
	two := ipc.Duration(2 * time.Minute)
	if r := h.request(ipc.Message{Type: ipc.TypeUpgradeWarden, ID: "u", Exe: fw.exe, Version: "0.2.0", TrialTime: &two}); !r.OK {
		t.Fatalf("upgrade refused: %s", r.Error)
	}
	waitLaunches(t, fw.launches, 1)
	h.keeperHello()
	h.waitTrialStart(1)
	h.stop()
	h2 := startHarness(t, l)
	waitLaunches(t, fw.launches, 2)
	h2.keeperHello()
	h2.sayHello("warden", "0.2.0")
	h2.waitTrialHello("0.2.0", 2)
	h2.clk.Advance(2 * time.Minute)
	waitStateFile(t, l, "the new warden known-good", func(st statefile.State) bool { return knownGood(st).Version == "0.2.0" })
}
