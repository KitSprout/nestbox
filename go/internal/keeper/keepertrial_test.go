package keeper

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

// The keeper's trial of a new keeper. Tests that need the real exec run the
// keeper as a child process (startChildHarness), started through bin/nestbox
// by a system service stand-in; the others run it in-process on the fake clock,
// where a new keeper's start is a keeper of the new version started with the
// trial in its state file, as the exec leaves it.

// placeScript places a script as a new version's binary at
// versions/nestbox/<ver>/nestbox.
func placeScript(t *testing.T, l layout.Layout, ver, script string) string {
	t.Helper()
	dir := l.NestboxDir(ver)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "nestbox")
	writeExecutable(t, p, []byte(script), 0o700)
	return p
}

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

func knownGoodOwn(t *testing.T) *statefile.KnownGoodWarden {
	t.Helper()
	return &statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: harnessVersion}
}

// writeKeeperTrial writes a state file with the harness keeper's own
// executable as the known-good warden and tr as the keeper's trial.
func writeKeeperTrial(t *testing.T, l layout.Layout, tr statefile.KeeperTrial) {
	t.Helper()
	writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{}, WardenVersions: &statefile.WardenVersions{KnownGood: knownGoodOwn(t)}, KeeperTrial: &tr})
}

// trialKeeper starts an in-process keeper as a new keeper runs after its
// exec: version ver, its own executable exe (versions/nestbox/<ver>/nestbox).
func trialKeeper(t *testing.T, l layout.Layout, exe, ver string, scale float64) *harness {
	t.Helper()
	return startHarnessWith(t, l, func(c *Config) { c.Version, c.WardenExe, c.TimerScale = ver, exe, scale })
}

func (h *harness) upgradeKeeper(id, exe, version string) ipc.Message {
	h.t.Helper()
	return h.request(ipc.Message{Type: ipc.TypeUpgradeKeeper, ID: id, Exe: exe, Version: version})
}

// healthTrial asks for health and checks the keeper trial it names (nil:
// none).
func (h *harness) healthTrial(id string, want *ipc.KeeperTrial) ipc.Message {
	h.t.Helper()
	r := h.request(ipc.Message{Type: ipc.TypeHealth, ID: id})
	if r.Type != ipc.TypeHealthReply || !reflect.DeepEqual(noEnds(r.KeeperTrial), want) {
		h.t.Fatalf("health %s: %+v (keeper trial %+v), want a health_reply with keeper trial %+v; log:\n%s", id, r, r.KeeperTrial, want, h.logText())
	}
	return r
}

// noEnds is a reported trial without when it ends, which its own test reads.
func noEnds(t *ipc.KeeperTrial) *ipc.KeeperTrial {
	if t == nil {
		return nil
	}
	c := *t
	c.Ends = time.Time{}
	return &c
}

func info(ver string, attempts, failures int, stable bool) *ipc.KeeperTrial {
	return &ipc.KeeperTrial{Version: ver, Attempts: attempts, Failures: failures, Stable: stable}
}

// With a real exec: the keeper acks upgrade_keeper,
// stops every service and the warden, and replaces itself with the new binary.
// The system service manager sees no exit: the same process runs on as the new
// version, which names its trial in its hello, starts the known-good warden
// (not its own executable) and the services again from the state file (here
// the warden_wait fallback: the test sends no specs). It does not move
// bin/nestbox, and once bin/nestbox points at it (made here by the test) the
// trial is over and the record cleared. Becoming stable after the scaled 10
// minutes is shown on the fake clock (TestTrialStableReported), so this test
// does not wait for it in real time.
//
//gate:slow runs real keeper processes one after another
func TestKeeperTrialExecs(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := linkKeeper(t, l, "0.2.0")
	h, svc := startChildHarness(t, l)
	pid := svc.pid()
	if m := h.hello(); m.Version != harnessVersion || m.KeeperTrial != nil {
		t.Fatalf("the known-good keeper's hello: %+v", m)
	}
	file := filepath.Join(l.Home, "launches-a")
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", launchLog(file, "a"))}})
	a1 := h.waitState("a", ipc.StateRunning)
	waitLaunches(t, file, 1)
	h.drainEvents()

	if r := h.upgradeKeeper("u", nk, "0.2.0"); r.Type != ipc.TypeAck || !r.OK {
		t.Fatalf("upgrade_keeper: %+v", r)
	}
	m := h.hello() // from the new keeper, to the warden it started
	if m.Program != "keeper" || m.Version != "0.2.0" || !reflect.DeepEqual(noEnds(m.KeeperTrial), info("0.2.0", 1, 0, false)) {
		t.Fatalf("the new keeper's hello: %+v (keeper trial %+v)", m, m.KeeperTrial)
	}
	// Its first health at once (its watchdog ends it without one); its 10
	// minutes of health start here.
	h.healthTrial("h1", info("0.2.0", 1, 0, false))
	if !svc.running() || svc.pid() != pid {
		t.Fatalf("the system service manager saw the keeper end (running %v, pid %d, was %d)", svc.running(), svc.pid(), pid)
	}
	if got, want := keeperStarts(t, l), []string{fmt.Sprint(pid, " ", harnessVersion), fmt.Sprint(pid, " 0.2.0")}; !reflect.DeepEqual(got, want) {
		t.Fatalf("keeper starts %q, want %q (the same process, then the new version)", got, want)
	}
	a2 := h.waitState("a", ipc.StateRunning)
	waitLaunches(t, file, 2)
	if a2.PID == a1.PID || alive(a1) {
		t.Fatalf("service a: before the exec %+v, after %+v; want the first stopped and a new run", a1, a2)
	}
	// The warden the new keeper started (the first "warden started" after the
	// exec) is the known-good one, not the new keeper's own file.
	if got := wardenAfterExec(t, h); got != ownExe(t) {
		t.Fatalf("the new keeper started %q, want the known-good warden %s", got, ownExe(t))
	}
	st := readState(t, l)
	tr := st.KeeperTrial
	if tr == nil || tr.Exe != nk || tr.Version != "0.2.0" || tr.From != harnessVersion || tr.Attempts != 1 || tr.Stable || len(tr.Failures) != 0 {
		t.Fatalf("keeper trial %+v", tr)
	}
	if got := knownGood(st); got != *knownGoodOwn(t) {
		t.Fatalf("known-good warden %+v, want %+v", got, *knownGoodOwn(t))
	}
	if got := resolved(t, l.Bin()); got != ownExe(t) {
		t.Fatalf("bin/nestbox resolves to %s, want the known-good keeper %s", got, ownExe(t))
	}

	repoint(t, l.Bin(), nk)
	h.healthTrial("h3", nil)
	st = readState(t, l)
	if st.KeeperTrial != nil {
		t.Fatalf("keeper trial %+v after bin/nestbox points at the new keeper", st.KeeperTrial)
	}
	if got, want := knownGood(st), (statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: "0.2.0"}); got != want {
		t.Fatalf("known-good warden %+v, want %+v (kept under the new keeper)", got, want)
	}
	if err := svc.stop(); err != nil {
		t.Fatalf("the new keeper did not stop cleanly: %v; log:\n%s", err, h.logText())
	}
}

// A new keeper that exits at once. Each time the
// system service manager starts bin/nestbox again, the known-good keeper, which
// counts the attempt: 1, 2, 3. After the third the version is on the bad list,
// the trial record is gone, and one nestbox_rolled_back record is delivered at
// the warden's hello, once; from then on upgrade_keeper and upgrade_warden of
// that version are refused (one bad list for both roles).
//
//gate:slow runs real keeper processes one after another
func TestTrialFailureCountsAndMarksBad(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	// A new keeper that notes its run and exits 7 (the warden script's exit
	// mode).
	fw := placeWarden(t, l, "0.2.0")
	fw.setMode(t, "exit")
	nk, runs := fw.exe, fw.launches
	h, svc := startChildHarness(t, l)
	h.hello()
	for n := 1; n <= 3; n++ {
		if r := h.upgradeKeeper(fmt.Sprint("u", n), nk, "0.2.0"); !r.OK {
			t.Fatalf("attempt %d: upgrade_keeper refused: %s", n, r.Error)
		}
		if err := svc.waitExit(); exitCode(err) != 7 {
			t.Fatalf("attempt %d: the keeper process ended with %v, want the new keeper's exit 7", n, err)
		}
		waitLaunches(t, runs, n)
		svc.start() // the system service manager starts bin/nestbox: the known-good keeper
		m := h.hello()
		if m.Version != harnessVersion {
			t.Fatalf("attempt %d: hello from keeper %s, want the known-good %s", n, m.Version, harnessVersion)
		}
		st := readState(t, l)
		if n < 3 {
			if !reflect.DeepEqual(noEnds(m.KeeperTrial), info("0.2.0", n, n, false)) {
				t.Fatalf("attempt %d: hello's keeper trial %+v", n, m.KeeperTrial)
			}
			if tr := st.KeeperTrial; tr == nil || tr.Attempts != n || len(tr.Failures) != n || tr.Failures[n-1] != "ended before stable" {
				t.Fatalf("attempt %d: keeper trial %+v", n, tr)
			}
			if len(badOf(st)) != 0 {
				t.Fatalf("attempt %d: bad %v", n, badOf(st))
			}
			continue
		}
		if m.KeeperTrial != nil || st.KeeperTrial != nil {
			t.Fatalf("after the third failed attempt: hello's keeper trial %+v, state's %+v; want none", m.KeeperTrial, st.KeeperTrial)
		}
		if !reflect.DeepEqual(badOf(st), []string{"0.2.0"}) {
			t.Fatalf("bad %v, want [0.2.0]", badOf(st))
		}
	}
	rec := h.waitMsg(ipc.TypePendingRecords)
	want := "keeper 0.2.0 -> " + harnessVersion + ": ended before stable in 3 attempts"
	if len(rec.Records) != 1 || rec.Records[0].Kind != ipc.RecordRolledBack || rec.Records[0].Version != "0.2.0" || rec.Records[0].Detail != want {
		t.Fatalf("records %+v, want one rolled back from 0.2.0 with %q", rec.Records, want)
	}
	if r := h.upgradeKeeper("u4", nk, "0.2.0"); r.OK || r.Code != ipc.CodeBadVersion {
		t.Fatalf("upgrade_keeper of the bad version: %+v, want refused", r)
	}
	if r := h.upgrade("w", nk, "0.2.0"); r.OK || r.Code != ipc.CodeBadVersion {
		t.Fatalf("upgrade_warden of the version that failed as keeper: %+v, want refused", r)
	}
	if !svc.running() {
		t.Fatal("a refused upgrade ended the keeper")
	}

	// Delivered once: the warden ends, the keeper starts it again, and its
	// hello brings no record (a frame before the health reply would be in).
	h.drainEvents()
	h.endWarden()
	h.hello()
	h.healthTrial("h", nil)
	select {
	case m := <-h.events:
		if m.Type == ipc.TypePendingRecords {
			t.Fatalf("records delivered again: %+v", m.Records)
		}
	default:
	}
	if n := len(readLaunches(t, runs)); n != 3 {
		t.Fatalf("the new keeper ran %d times, want 3", n)
	}
	if err := svc.stop(); err != nil {
		t.Fatalf("the keeper did not stop cleanly: %v", err)
	}
}

// When the exec itself fails (the new file passes every check but names an
// interpreter that does not exist), the keeper, which has already stopped the
// services and the warden, logs it and exits non-zero; the system service manager
// starts bin/nestbox, and that keeper counts the attempt like any other, with
// the reason the failed keeper noted, and starts the services again.
//
//gate:slow runs real keeper processes one after another
func TestKeeperExecFailureExitsAndCounts(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeScript(t, l, "0.2.0", "#!/nonexistent/sh\n")
	h, svc := startChildHarness(t, l)
	h.hello()
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
	a1 := h.waitState("a", ipc.StateRunning)
	if r := h.upgradeKeeper("u", nk, "0.2.0"); !r.OK {
		t.Fatalf("upgrade_keeper refused: %s", r.Error)
	}
	if err := svc.waitExit(); exitCode(err) != 1 {
		t.Fatalf("the keeper ended with %v, want exit status 1; log:\n%s", err, h.logText())
	}
	h.waitRecord("keeper.exec", func(r logx.Record) bool { return r.Code == "keeper_exec_failed" && r.Attr("version") == "0.2.0" })
	if alive(a1) {
		t.Fatal("service a still runs after the keeper's stop")
	}
	if tr := readState(t, l).KeeperTrial; tr == nil || tr.Attempts != 1 || len(tr.Failures) != 0 || !strings.HasPrefix(tr.Ended, "could not be started (") {
		t.Fatalf("keeper trial as the failed keeper left it: %+v", tr)
	}
	svc.start()
	if m := h.hello(); m.Version != harnessVersion || !reflect.DeepEqual(noEnds(m.KeeperTrial), info("0.2.0", 1, 1, false)) {
		t.Fatalf("the known-good keeper's hello: %+v (keeper trial %+v)", m, m.KeeperTrial)
	}
	tr := readState(t, l).KeeperTrial
	if tr == nil || len(tr.Failures) != 1 || !strings.HasPrefix(tr.Failures[0], "could not be started (") || tr.Ended != "" {
		t.Fatalf("keeper trial after the count: %+v", tr)
	}
	h.waitState("a", ipc.StateRunning)
	if err := svc.stop(); err != nil {
		t.Fatalf("the keeper did not stop cleanly: %v", err)
	}
}

// A real crash during a keeper trial: the keeper on trial is killed (SIGKILL, as by a
// crash or a power cut) before it is stable. The system service manager starts
// bin/nestbox, and the known-good keeper ends what the killed one left (its
// service and its warden, by the leftover rule), counts the attempt and
// starts the service again from the state file.
//
//gate:slow runs real keeper processes one after another
func TestTrialKeeperKilledCounts(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := linkKeeper(t, l, "0.2.0")
	h, svc := startChildHarness(t, l)
	h.hello()
	file := filepath.Join(l.Home, "launches-a")
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", launchLog(file, "a"))}})
	h.waitState("a", ipc.StateRunning)
	waitLaunches(t, file, 1) // its trap is set: the keeper's stop ends it as a service stopped with Ctrl+C
	h.drainEvents()
	if r := h.upgradeKeeper("u", nk, "0.2.0"); !r.OK {
		t.Fatalf("upgrade_keeper refused: %s", r.Error)
	}
	if m := h.hello(); m.Version != "0.2.0" {
		t.Fatalf("hello from keeper %s, want the new keeper", m.Version)
	}
	h.healthTrial("h", info("0.2.0", 1, 0, false)) // so its watchdog leaves it be
	a2 := h.waitState("a", ipc.StateRunning)       // started by the keeper on trial
	waitLaunches(t, file, 2)
	if err := svc.kill(); err != nil {
		t.Fatal(err)
	}
	if err := svc.waitExit(); exitCode(err) != -1 {
		t.Fatalf("the killed keeper ended with %v", err)
	}
	h.drainEvents()
	svc.start()
	if m := h.hello(); m.Version != harnessVersion || !reflect.DeepEqual(noEnds(m.KeeperTrial), info("0.2.0", 1, 1, false)) {
		t.Fatalf("the known-good keeper's hello: %+v (keeper trial %+v)", m, m.KeeperTrial)
	}
	if alive(a2) {
		t.Fatal("the killed keeper's service still runs")
	}
	if a3 := h.waitState("a", ipc.StateRunning); a3.PID == a2.PID {
		t.Fatalf("service a not started again: %+v", a3)
	}
	if tr := readState(t, l).KeeperTrial; tr == nil || !reflect.DeepEqual(tr.Failures, []string{"ended before stable"}) {
		t.Fatalf("keeper trial %+v", tr)
	}
	if err := svc.stop(); err != nil {
		t.Fatalf("the keeper did not stop cleanly: %v", err)
	}
}

// The health bound with the real exit: a new keeper whose warden never asks for health
// exits non-zero at the scaled 5 minutes (here 0.3 s), through os.Exit; the
// system service manager starts bin/nestbox, and the known-good keeper counts the
// attempt and starts the service again from the state file.
//
//gate:slow runs real keeper processes one after another
func TestTrialKeeperWithoutHealthExitsForReal(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := linkKeeper(t, l, "0.2.0")
	// A smaller scale than the other child keepers': this test answers no
	// health on purpose, so a short watchdog cannot make it flaky.
	h, svc := startChildHarnessScaled(t, l, watchdogScale)
	h.hello()
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
	h.waitState("a", ipc.StateRunning)
	if r := h.upgradeKeeper("u", nk, "0.2.0"); !r.OK {
		t.Fatalf("upgrade_keeper refused: %s", r.Error)
	}
	// The new keeper's warden never answers and never asks for health. On a
	// loaded host the watchdog (0.3 s of real time) can end the new keeper
	// before its warden has started, so its hello is not waited for here.
	if err := svc.waitExit(); exitCode(err) != 1 {
		t.Fatalf("the new keeper ended with %v, want exit status 1; log:\n%s", err, h.logText())
	}
	h.waitRecord("keeper.trial.watchdog", func(r logx.Record) bool { return r.Code == "no_health" && r.Attr("attempt") == "1" })
	h.drainEvents()
	svc.start()
	m := h.keeperHello()
	for m.Version == "0.2.0" { // the new keeper's warden, if it started in time
		m = h.keeperHello()
	}
	h.send(ipc.Message{Type: ipc.TypeHello, Versions: []int{ipc.ProtocolVersion}, Program: "warden", Version: "test"})
	if m.Version != harnessVersion || !reflect.DeepEqual(noEnds(m.KeeperTrial), info("0.2.0", 1, 1, false)) {
		t.Fatalf("the known-good keeper's hello: %+v (keeper trial %+v)", m, m.KeeperTrial)
	}
	h.waitState("a", ipc.StateRunning)
	if err := svc.stop(); err != nil {
		t.Fatalf("the keeper did not stop cleanly: %v", err)
	}
}

// Every refusal of upgrade_keeper gets an ack error with nothing stopped and
// nothing executed: the upgrade checks of the version and its file, this keeper's own
// version, a version on the bad list (one list for both roles: here one that
// failed as warden), and a warden trial open.
//
//gate:slow runs real wardens and services as processes through several starts
func TestUpgradeKeeperRefused(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{}, WardenVersions: &statefile.WardenVersions{KnownGood: knownGoodOwn(t), Bad: []string{"0.0.9"}}})
	at := func(ver string) string { return filepath.Join(l.NestboxDir(ver), "nestbox") }
	place := func(ver string, mode os.FileMode) {
		fw := placeWarden(t, l, ver)
		fw.private(t)
		if err := os.Chmod(fw.exe, mode); err != nil {
			t.Fatal(err)
		}
	}
	place("0.2/0", 0o700)
	place(harnessVersion, 0o700)
	place("0.0.9", 0o700)
	place("0.3.3", 0o720)
	place("0.3.4", 0o600)
	warden := placeWarden(t, l, "0.2.5")
	next := placeWarden(t, l, "0.3.0")
	if err := os.MkdirAll(l.NestboxDir("0.3.5"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(next.exe, at("0.3.5")); err != nil { // resolves into another version's folder
		t.Fatal(err)
	}
	cases := []struct{ name, exe, version, want string }{
		{"empty version", at(""), "", "version"},
		{"a version with a slash", at("0.2/0"), "0.2/0", "version"},
		{"version ..", at(".."), "..", "version"},
		{"an executable elsewhere", filepath.Join(l.Home, "nestbox"), "0.3.0", "not"},
		{"an unclean path", l.NestboxDir("0.3.0") + "/../0.3.0/nestbox", "0.3.0", "not"},
		{"no file", at("0.3.1"), "0.3.1", "no such file"},
		{"group-writable", at("0.3.3"), "0.3.3", "writable"},
		{"not executable", at("0.3.4"), "0.3.4", "executable"},
		{"a symlink out of its folder", at("0.3.5"), "0.3.5", "outside"},
		{"this keeper's own version", at(harnessVersion), harnessVersion, "own version"},
		{"a version on the bad list", at("0.0.9"), "0.0.9", "bad list"},
	}
	var execs atomic.Int32
	h := startHarnessWith(t, l, func(c *Config) {
		c.Exec = func(string, []string, []string) error { execs.Add(1); return errors.New("not in this test") }
	})
	h.hello()
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
	a := h.waitState("a", ipc.StateRunning)
	old := readState(t, l).Warden
	if old == nil {
		t.Fatal("no warden recorded")
	}
	for i, tc := range cases {
		r := h.upgradeKeeper(fmt.Sprint("u", i), tc.exe, tc.version)
		if r.Type != ipc.TypeAck || r.OK || !strings.Contains(r.Error, tc.want) {
			t.Errorf("%s: %+v, want an ack error with %q", tc.name, r, tc.want)
		}
	}
	h.healthTrial("h", nil)
	if w := readState(t, l).Warden; w == nil || w.PID != old.PID || !proc.Alive(sysProcs, old.PID, old.Start) {
		t.Fatalf("the warden %+v did not stay (now %+v)", old, w)
	}

	// While a warden trial is open (its warden proven, within its 10 minutes).
	if r := h.upgrade("w", warden.exe, "0.2.5"); !r.OK {
		t.Fatalf("upgrade_warden refused: %s", r.Error)
	}
	waitLaunches(t, warden.launches, 1)
	h.keeperHello()
	h.sayHello("warden", "0.2.5")
	h.waitTrialHello("0.2.5", 1)
	if r := h.upgradeKeeper("wt", next.exe, "0.3.0"); r.OK || !strings.Contains(r.Error, "warden trial") {
		t.Fatalf("upgrade_keeper during a warden trial: %+v, want refused", r)
	}

	if n := execs.Load(); n != 0 {
		t.Fatalf("%d execs after refusals", n)
	}
	st := readState(t, l)
	if st.KeeperTrial != nil {
		t.Fatalf("a refused upgrade left a keeper trial: %+v", st.KeeperTrial)
	}
	mustAlive(t, "after the refusals", a)
	if strings.Contains(h.logText(), "upgrading the keeper") {
		t.Fatalf("a keeper upgrade began:\n%s", h.logText())
	}
	if next.starts(t) != 0 {
		t.Fatal("a refused new keeper was started")
	}
}

// While the keeper trial in the state names this keeper's own version,
// unfinished or stable, the keeper refuses upgrade_keeper of any version and
// upgrade_warden (so trials never chain or mix): its trial is over only when
// bin/nestbox points at it and the record is cleared. Nothing stops, nothing
// is executed, and the record is unchanged.
func TestTrialKeeperRefusesUpgrades(t *testing.T) {
	t.Parallel()
	for _, stable := range []bool{false, true} {
		name := map[bool]string{false: "unfinished", true: "stable"}[stable]
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLayout(t)
			nk, next, warden := placeWarden(t, l, "0.2.0"), placeWarden(t, l, "0.3.0"), placeWarden(t, l, "0.2.5")
			tr := statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 1, Start: time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC), Stable: stable}
			writeKeeperTrial(t, l, tr)
			var execs atomic.Int32
			h := startHarnessWith(t, l, func(c *Config) {
				c.Version, c.WardenExe = "0.2.0", nk.exe
				c.Exec = func(string, []string, []string) error { execs.Add(1); return errors.New("not in this test") }
			})
			h.hello()
			h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
			a := h.waitState("a", ipc.StateRunning)
			old := readState(t, l).Warden
			if old == nil {
				t.Fatal("no warden recorded")
			}
			if r := h.upgradeKeeper("u", next.exe, "0.3.0"); r.OK || r.Code != ipc.CodeKeeperOnTrial {
				t.Fatalf("upgrade_keeper on a %s trial keeper: %+v, want refused", name, r)
			}
			if r := h.upgrade("w", warden.exe, "0.2.5"); r.OK || r.Code != ipc.CodeKeeperOnTrial {
				t.Fatalf("upgrade_warden on a %s trial keeper: %+v, want refused", name, r)
			}
			h.healthTrial("h", info("0.2.0", 1, 0, stable))
			mustAlive(t, "after the refusals", a)
			if w := readState(t, l).Warden; w == nil || w.PID != old.PID || !proc.Alive(sysProcs, old.PID, old.Start) {
				t.Fatalf("the warden %+v did not stay (now %+v)", old, w)
			}
			if got := readState(t, l).KeeperTrial; got == nil || !reflect.DeepEqual(*got, tr) {
				t.Fatalf("keeper trial %+v, want it unchanged %+v", got, tr)
			}
			if execs.Load() != 0 || next.starts(t) != 0 || warden.starts(t) != 0 {
				t.Fatalf("execs %d, starts %d and %d after refusals", execs.Load(), next.starts(t), warden.starts(t))
			}
		})
	}
}

// The checks a test cannot reach through the warden link: upgrade_keeper while
// the keeper is shutting down; and a symlink that stays inside its version's
// folder is accepted.
func TestUpgradeKeeperChecks(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	dir := l.NestboxDir("0.2.1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nestbox-real"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nestbox-real", filepath.Join(dir, "nestbox")); err != nil {
		t.Fatal(err)
	}
	k := &keeper{cfg: Config{Layout: l, Version: harnessVersion}, st: statefile.State{WardenVersions: &statefile.WardenVersions{KnownGood: knownGoodOwn(t)}}}
	if err := k.checkKeeperUpgrade(filepath.Join(dir, "nestbox"), "0.2.1"); err != nil {
		t.Fatalf("a symlink inside its folder: %v", err)
	}
	k.shuttingDown = true
	if err := k.checkKeeperUpgrade(filepath.Join(dir, "nestbox"), "0.2.1"); err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("while shutting down: %v, want a refusal", err)
	}
}

// The keeper upgrade's order, seen at the exec: the ack arrives (before the link closes);
// the trial record is saved (the executable exactly as asked, the version,
// attempt 1, the start time, the version it came from); every service is
// stopped gracefully and the warden ended; the state is saved with no services
// and no warden but the last confirmed specs and the disabled list kept; and
// the exec is of [exe, "keeper"] with the keeper's environment.
func TestUpgradeKeeperStopsEverythingThenExecs(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	type call struct {
		argv0     string
		argv, env []string
		st        statefile.State
		alive     []bool
	}
	calls := make(chan call, 4)
	var mu sync.Mutex
	var watch []statefile.ProcRef
	h := startHarnessWith(t, l, func(c *Config) {
		c.Exec = func(argv0 string, argv, env []string) error {
			st, _ := statefile.Load(l.KeeperFile())
			cl := call{argv0: argv0, argv: argv, env: env, st: st}
			mu.Lock()
			for _, p := range watch {
				cl.alive = append(cl.alive, proc.Alive(sysProcs, p.PID, p.Start))
			}
			mu.Unlock()
			calls <- cl
			return nil
		}
	})
	h.hello()
	specs := []ipc.LaunchSpec{shSpec("a", sleepy), shSpec("b", sleepy), shSpec("c", sleepy)}
	h.setState("1", specs, []string{"c"})
	a := h.waitState("a", ipc.StateRunning)
	h.waitState("b", ipc.StateStarting)
	h.clk.Advance(keeperStartSpacing)
	b := h.waitState("b", ipc.StateRunning)
	w := readState(t, l).Warden
	if w == nil {
		t.Fatal("no warden recorded")
	}
	mu.Lock()
	watch = []statefile.ProcRef{{PID: a.PID, Start: a.Start}, {PID: b.PID, Start: b.Start}, *w}
	mu.Unlock()
	now := h.clk.Now()

	if r := h.upgradeKeeper("u", nk.exe, "0.2.0"); r.Type != ipc.TypeAck || !r.OK {
		t.Fatalf("upgrade_keeper: %+v", r)
	}
	if err := h.runReturned(); err != nil {
		t.Fatalf("Run after the exec: %v", err)
	}
	var cl call
	select {
	case cl = <-calls:
	default:
		t.Fatalf("no exec; log:\n%s", h.logText())
	}
	if len(calls) != 0 {
		t.Fatal("more than one exec")
	}
	if cl.argv0 != nk.exe || !reflect.DeepEqual(cl.argv, []string{nk.exe, "keeper"}) || !reflect.DeepEqual(cl.env, os.Environ()) {
		t.Fatalf("exec %q %q (environment the keeper's: %v)", cl.argv0, cl.argv, reflect.DeepEqual(cl.env, os.Environ()))
	}
	if !reflect.DeepEqual(cl.alive, []bool{false, false, false}) {
		t.Fatalf("at the exec, services a, b and the warden alive: %v; want all ended", cl.alive)
	}
	st := cl.st
	if len(st.Services) != 0 || st.Warden != nil || len(st.Desired.Specs) != 3 || !reflect.DeepEqual(st.Desired.Disabled, []ipc.Service{ipc.Folder("c")}) {
		t.Fatalf("state at the exec: services %v, warden %+v, specs %d, disabled %v", st.Services, st.Warden, len(st.Desired.Specs), st.Desired.Disabled)
	}
	want := statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Start: now, Attempts: 1}
	if st.KeeperTrial == nil || !reflect.DeepEqual(*st.KeeperTrial, want) {
		t.Fatalf("keeper trial at the exec %+v, want %+v", st.KeeperTrial, want)
	}
	up, stop, repl := -1, -1, -1
	for i, r := range h.records() {
		switch {
		case r.Op == "keeper.upgrade" && r.Attr("from") == harnessVersion && r.Attr("version") == "0.2.0":
			up = i
		case r.Op == "keeper.stop" && r.Level == logx.Info:
			stop = i
		case r.Op == "keeper.exec":
			repl = i
		}
	}
	if up < 0 || stop < up || repl < stop {
		t.Fatalf("record order (upgrade %d, stop %d, exec %d):\n%s", up, stop, repl, h.logText())
	}
	if nk.starts(t) != 0 {
		t.Fatal("the new keeper's file was started as a warden")
	}
}

// A keeper whose version is the keeper trial's is of the known-good lineage:
// it starts the recorded known-good warden, not its own executable, and
// leaves the record as it was (it does not upgrade the warden without a
// warden trial). Without the trial record a keeper of that version starts its
// own (TestKeeperOfAnotherVersionStartsItsOwn).
func TestTrialKeeperStartsKnownGoodWarden(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	writeKeeperTrial(t, l, statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 1})
	h := trialKeeper(t, l, nk.exe, "0.2.0", 0)
	m := h.hello() // a relay either way: the known-good warden, or the fake at nk
	if nk.starts(t) != 0 {
		t.Fatal("the keeper on trial started its own executable as the warden")
	}
	// The record follows the warden's start, so it can follow the hello too.
	h.waitRecord("warden.start", attrs("exe", ownExe(t)))
	if len(h.findRecords("warden.start", nil)) != 1 {
		t.Fatalf("the warden was started more than once:\n%s", h.logText())
	}
	if m.Version != "0.2.0" || !reflect.DeepEqual(noEnds(m.KeeperTrial), info("0.2.0", 1, 0, false)) {
		t.Fatalf("hello %+v (keeper trial %+v)", m, m.KeeperTrial)
	}
	st := readState(t, l)
	if got := knownGood(st); got != *knownGoodOwn(t) {
		t.Fatalf("known-good %+v, want it unchanged", got)
	}
	if st.KeeperTrial == nil || st.KeeperTrial.Attempts != 1 || len(st.KeeperTrial.Failures) != 0 {
		t.Fatalf("keeper trial %+v, want it unchanged", st.KeeperTrial)
	}
}

// A keeper trial that is neither this keeper's (its version) nor one this
// keeper began (its from) is dropped and logged; the keeper runs as itself
// and counts nothing.
func TestKeeperTrialOfAThirdVersionDropped(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.3.0")
	writeKeeperTrial(t, l, statefile.KeeperTrial{Exe: nk.exe, Version: "0.3.0", From: "0.2.0", Attempts: 2, Failures: []string{"ended before stable"}})
	h := startHarness(t, l)
	if m := h.hello(); m.KeeperTrial != nil {
		t.Fatalf("hello names the dropped trial: %+v", m.KeeperTrial)
	}
	st := readState(t, l)
	if st.KeeperTrial != nil || len(badOf(st)) != 0 || len(st.PendingRecords) != 0 {
		t.Fatalf("keeper trial %+v, bad %v, records %+v; want all empty", st.KeeperTrial, badOf(st), st.PendingRecords)
	}
	h.waitRecord("keeper.trial", attrs("version", "0.3.0", "from", "0.2.0"))
}

// The keeper on trial is stable once it has answered
// the warden's health for 10 minutes on its clock and TimerScale (here 0.5: 5
// minutes), counted from the first health it answers; the warden is told in
// health_reply (the hello already names the trial). It does not move
// bin/nestbox.
func TestTrialStableReported(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	writeKeeperTrial(t, l, statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 1})
	h := trialKeeper(t, l, nk.exe, "0.2.0", 0.5)
	if m := h.hello(); !reflect.DeepEqual(noEnds(m.KeeperTrial), info("0.2.0", 1, 0, false)) {
		t.Fatalf("hello's keeper trial %+v", m.KeeperTrial)
	}
	// Before the first health: not counted. (Less than the watchdog's scaled
	// 2.5 minutes, which would end a keeper on trial that answered none.)
	h.clk.Advance(2 * time.Minute)
	open := info("0.2.0", 1, 0, false)
	h.healthTrial("h1", open)
	h.clk.Advance(stableAfter/2 - time.Millisecond)
	h.healthTrial("h2", open)
	if tr := readState(t, l).KeeperTrial; tr == nil || tr.Stable {
		t.Fatalf("keeper trial 1 ms before the scaled 10 minutes: %+v", tr)
	}
	h.clk.Advance(time.Millisecond)
	h.healthTrial("h3", info("0.2.0", 1, 0, true))
	if tr := readState(t, l).KeeperTrial; tr == nil || !tr.Stable {
		t.Fatalf("keeper trial after the scaled 10 minutes: %+v", tr)
	}
	h.waitRecord("keeper.trial.healthy", attrs("after", "5m0s"))
	h.healthTrial("h4", info("0.2.0", 1, 0, true))
	if _, err := os.Lstat(l.Bin()); !os.IsNotExist(err) {
		t.Fatalf("the keeper made bin/nestbox: %v", err)
	}
}

// A stable trial is never counted as a failure, even when the keeper on trial
// ends before bin/nestbox moves: the known-good keeper that starts next keeps
// the record as stable, puts nothing on the bad list and leaves no record;
// when the warden asks again, the count starts afresh.
func TestStableKeeperTrialNotCounted(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	writeKeeperTrial(t, l, statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 2, Failures: []string{"ended before stable"}})
	h := trialKeeper(t, l, nk.exe, "0.2.0", 0)
	h.hello()
	h.healthTrial("h1", info("0.2.0", 2, 1, false))
	h.clk.Advance(stableAfter)
	h.healthTrial("h2", info("0.2.0", 2, 1, true))
	h.stop()

	var execs atomic.Int32
	h2 := startHarnessWith(t, l, func(c *Config) {
		c.Exec = func(string, []string, []string) error { execs.Add(1); return nil }
	})
	if m := h2.hello(); !reflect.DeepEqual(noEnds(m.KeeperTrial), info("0.2.0", 2, 1, true)) {
		t.Fatalf("the known-good keeper's hello: keeper trial %+v", m.KeeperTrial)
	}
	st := readState(t, l)
	if tr := st.KeeperTrial; tr == nil || !tr.Stable || len(tr.Failures) != 1 || len(badOf(st)) != 0 || len(st.PendingRecords) != 0 {
		t.Fatalf("keeper trial %+v, bad %v, records %+v", tr, badOf(st), st.PendingRecords)
	}
	h2.waitRecord("keeper.trial", func(r logx.Record) bool { return r.Attr("version") == "0.2.0" && r.Attr("attempt") == "2" })
	if r := h2.upgradeKeeper("u", nk.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade_keeper after a stable trial: %s", r.Error)
	}
	if err := h2.runReturned(); err != nil || execs.Load() != 1 {
		t.Fatalf("Run %v, execs %d", err, execs.Load())
	}
	if tr := readState(t, l).KeeperTrial; tr == nil || tr.Attempts != 1 || len(tr.Failures) != 0 || tr.Stable {
		t.Fatalf("keeper trial asked again after a stable one: %+v, want a fresh count", tr)
	}
}

// Once bin/nestbox resolves to the keeper on trial (an update moves it after
// the trial is stable), the trial is over and the record cleared, at the
// next health request or at the keeper's start. The known-good warden the
// trial keeper started stays the known-good one, now under this keeper's
// version, so a later warden start does not switch to this keeper's own
// executable without a warden trial.
func TestKeeperTrialClearedWhenBinPointsAtIt(t *testing.T) {
	t.Parallel()
	restamped := func(t *testing.T) statefile.KnownGoodWarden {
		return statefile.KnownGoodWarden{Exe: ownExe(t), Version: harnessVersion, Keeper: "0.2.0"}
	}
	t.Run("at a health request", func(t *testing.T) {
		t.Parallel()
		l := newLayout(t)
		nk := placeWarden(t, l, "0.2.0")
		writeKeeperTrial(t, l, statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 1})
		h := trialKeeper(t, l, nk.exe, "0.2.0", 0)
		h.hello()
		h.healthTrial("h1", info("0.2.0", 1, 0, false))
		h.clk.Advance(stableAfter)
		h.healthTrial("h2", info("0.2.0", 1, 0, true))
		repoint(t, l.Bin(), nk.exe)
		h.healthTrial("h3", nil)
		st := readState(t, l)
		if st.KeeperTrial != nil || knownGood(st) != restamped(t) {
			t.Fatalf("keeper trial %+v, known-good %+v; want none and %+v", st.KeeperTrial, knownGood(st), restamped(t))
		}
		h.waitRecord("keeper.trial.over", attrs("version", "0.2.0"))
		h.endWarden() // the warden ends; the keeper starts it again
		h.hello()
		if nk.starts(t) != 0 {
			t.Fatal("after its trial the keeper started its own executable as the warden")
		}
	})
	t.Run("at the keeper's start", func(t *testing.T) {
		t.Parallel()
		l := newLayout(t)
		nk := placeWarden(t, l, "0.2.0")
		writeKeeperTrial(t, l, statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 1, Stable: true})
		repoint(t, l.Bin(), nk.exe)
		h := trialKeeper(t, l, nk.exe, "0.2.0", 0)
		if m := h.hello(); m.KeeperTrial != nil {
			t.Fatalf("hello names the trial: %+v", m.KeeperTrial)
		}
		st := readState(t, l)
		if st.KeeperTrial != nil || knownGood(st) != restamped(t) {
			t.Fatalf("keeper trial %+v, known-good %+v; want none and %+v", st.KeeperTrial, knownGood(st), restamped(t))
		}
		if nk.starts(t) != 0 {
			t.Fatal("the keeper started its own executable as the warden")
		}
	})
}

// A keeper on trial that ends before it is stable (a crash, a reboot, the
// warden's stuck-keeper rule) is counted by the known-good keeper that
// bin/nestbox starts next: one failed attempt, "ended before stable", the
// trial kept for the warden to ask again (the keeper does not retry by
// itself). A later start of that keeper does not count it again, and the
// count carries into the next attempt of the same version.
//
//gate:slow starts the keeper twice over real services and wardens
func TestKeeperRebootInsideTrialCounts(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	writeKeeperTrial(t, l, statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 1})
	h := trialKeeper(t, l, nk.exe, "0.2.0", 0)
	h.hello()
	h.healthTrial("h", info("0.2.0", 1, 0, false))
	h.clk.Advance(stableAfter - time.Minute)
	h.stop() // inside the 10 minutes

	h2 := startHarness(t, l)
	if m := h2.hello(); !reflect.DeepEqual(noEnds(m.KeeperTrial), info("0.2.0", 1, 1, false)) {
		t.Fatalf("the known-good keeper's hello: keeper trial %+v", m.KeeperTrial)
	}
	st := readState(t, l)
	if tr := st.KeeperTrial; tr == nil || !reflect.DeepEqual(tr.Failures, []string{"ended before stable"}) || len(badOf(st)) != 0 || len(st.PendingRecords) != 0 {
		t.Fatalf("keeper trial %+v, bad %v, records %+v", tr, badOf(st), st.PendingRecords)
	}
	h2.waitRecord("keeper.trial.fail", attrs("version", "0.2.0", "why", "ended before stable"))
	if nk.starts(t) != 0 {
		t.Fatal("the known-good keeper started the new keeper's executable")
	}
	h2.stop()

	var execs atomic.Int32
	h3 := startHarnessWith(t, l, func(c *Config) {
		c.Exec = func(string, []string, []string) error { execs.Add(1); return nil }
	})
	if m := h3.hello(); !reflect.DeepEqual(noEnds(m.KeeperTrial), info("0.2.0", 1, 1, false)) {
		t.Fatalf("a later start's hello: keeper trial %+v, want it counted once", m.KeeperTrial)
	}
	if r := h3.upgradeKeeper("u", nk.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade_keeper asked again: %s", r.Error)
	}
	if err := h3.runReturned(); err != nil || execs.Load() != 1 {
		t.Fatalf("Run %v, execs %d", err, execs.Load())
	}
	if tr := readState(t, l).KeeperTrial; tr == nil || tr.Attempts != 2 || len(tr.Failures) != 1 {
		t.Fatalf("keeper trial at the second attempt: %+v, want 2 attempts, 1 failed", tr)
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
	h.stop()
	if _, err := os.Stat(mark); err != nil {
		t.Fatalf("the warden got no SIGTERM at the keeper's stop: %v; log:\n%s", err, h.logText())
	}
}

// A stop asked for (the system service manager's SIGTERM) while the keeper stops
// everything for an accepted upgrade_keeper wins: nothing is executed (a new
// keeper the system service manager is about to kill would leave its services
// behind), and the trial record is put back as it was before the request,
// so the attempt that never ran is not counted. Here a service holds its exit
// until the test has asked the keeper to stop.
func TestStopDuringKeeperUpgradeWins(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	before := statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 1, Failures: []string{"ended before stable"}}
	writeKeeperTrial(t, l, before)
	flag := filepath.Join(l.Home, "a-may-end")
	var execs atomic.Int32
	h := startHarnessWith(t, l, func(c *Config) {
		c.Exec = func(string, []string, []string) error { execs.Add(1); return nil }
	})
	h.hello()
	up := filepath.Join(l.Home, "a-is-up") // once its trap is set: without it the interrupt ends it at once
	slow := "trap 'while [ ! -f " + flag + " ] && kill -0 $PPID 2>/dev/null; do sleep 0.02; done; exit 0' INT; echo up > " + up + "; while kill -0 $PPID 2>/dev/null; do sleep 0.05; done"
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", slow)}})
	h.waitState("a", ipc.StateRunning)
	waitLaunches(t, up, 1)
	if r := h.upgradeKeeper("u", nk.exe, "0.2.0"); !r.OK {
		t.Fatalf("upgrade_keeper refused: %s", r.Error)
	}
	h.cancel() // SIGTERM, while service a has not ended
	if err := os.WriteFile(flag, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.runReturned(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := execs.Load(); n != 0 {
		t.Fatalf("%d execs after a stop was asked for", n)
	}
	st := readState(t, l)
	if st.KeeperTrial == nil || !reflect.DeepEqual(*st.KeeperTrial, before) {
		t.Fatalf("keeper trial %+v, want it put back as %+v", st.KeeperTrial, before)
	}
	if len(st.Services) != 0 || st.Warden != nil {
		t.Fatalf("state after the stop: services %v, warden %+v", st.Services, st.Warden)
	}
	h.waitRecord("keeper.upgrade", func(r logx.Record) bool { return r.Attr("version") == "" })
}

// healthBound is how long a keeper on trial may go without answering a health
// request before it ends itself (five minutes, unscaled).
const healthBound = keeperTrialHealthWithin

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

// exitHook is a Config.Exit for in-process tests: it notes each exit code.
func exitHook(c *Config) chan int {
	codes := make(chan int, 4)
	c.Exit = func(code int) { codes <- code }
	return codes
}

// A keeper on trial that has answered no health request within 5 minutes of
// its start (on its clock, scaled: here 0.5, 2.5 minutes) logs why and exits
// non-zero, so the system service manager starts bin/nestbox, and the known-good
// keeper counts the attempt. Here its warden never says hello. It does not
// exit a millisecond earlier, and it leaves the state file alone.
func TestTrialKeeperWithoutHealthExits(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	tr := statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 1}
	writeKeeperTrial(t, l, tr)
	var codes chan int
	h := startHarnessWith(t, l, func(c *Config) {
		c.Version, c.WardenExe, c.TimerScale = "0.2.0", nk.exe, 0.5
		codes = exitHook(c)
	})
	h.keeperHello() // the warden never answers, and never asks for health
	h.waitWaiters(2, "warden_wait and the watchdog")
	h.clk.Advance(healthBound/2 - time.Millisecond)
	h.stillWaiting(1, "the watchdog 1 ms early")
	select {
	case code := <-codes:
		t.Fatalf("exited (%d) before the scaled 5 minutes", code)
	default:
	}
	h.clk.Advance(time.Millisecond)
	select {
	case code := <-codes:
		if code == 0 {
			t.Fatal("exited with 0, want non-zero")
		}
	case <-within(patience):
		t.Fatalf("no exit after the scaled 5 minutes without health; log:\n%s", h.logText())
	}
	h.waitRecord("keeper.trial.watchdog", func(r logx.Record) bool { return r.Code == "no_health" && r.Attr("within") == "2m30s" })
	if got := readState(t, l).KeeperTrial; got == nil || !reflect.DeepEqual(*got, tr) {
		t.Fatalf("keeper trial %+v after the exit, want it as it was %+v", got, tr)
	}
	h.stop() // the process is gone (here the in-process keeper is stopped)

	h2 := startHarness(t, l) // bin/nestbox: the known-good keeper
	if m := h2.hello(); !reflect.DeepEqual(noEnds(m.KeeperTrial), info("0.2.0", 1, 1, false)) {
		t.Fatalf("the known-good keeper's hello: keeper trial %+v, want the attempt counted", m.KeeperTrial)
	}
	if got := readState(t, l).KeeperTrial; got == nil || !reflect.DeepEqual(got.Failures, []string{"ended before stable"}) {
		t.Fatalf("keeper trial %+v", got)
	}
}

// A keeper on trial that has answered a health request is not ended by the
// watchdog; it is left to the stable rule and the warden's stuck-keeper rule.
func TestTrialKeeperThatAnsweredHealthNotEnded(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	writeKeeperTrial(t, l, statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 1})
	var codes chan int
	h := startHarnessWith(t, l, func(c *Config) {
		c.Version, c.WardenExe, c.TimerScale = "0.2.0", nk.exe, 0.5
		codes = exitHook(c)
	})
	h.hello()
	h.healthTrial("h", info("0.2.0", 1, 0, false))
	h.waitWaiters(2, "warden_wait and the watchdog")
	h.clk.Advance(healthBound / 2)
	h.waitRecord("keeper.trial.watchdog", func(r logx.Record) bool { return r.Level == logx.Info && r.Attr("within") == "2m30s" })
	select {
	case code := <-codes:
		t.Fatalf("a keeper on trial that answered health exited (%d)", code)
	default:
	}
	h.healthTrial("h2", info("0.2.0", 1, 0, false))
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

// The watchdog runs apart from the keeper's loop, so it ends a keeper on
// trial whose loop hangs (here in the middle of a health request it has not
// answered).
func TestTrialWatchdogFiresWhileLoopBlocked(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	writeKeeperTrial(t, l, statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 1})
	sc := &stallClock{blocked: make(chan struct{}), release: make(chan struct{})}
	var codes chan int
	h := startHarnessWith(t, l, func(c *Config) {
		sc.Fake = c.Clock.(*clocktest.Fake)
		c.Clock = sc
		c.Version, c.WardenExe, c.TimerScale = "0.2.0", nk.exe, 0.5
		codes = exitHook(c)
	})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(sc.release) }) }
	t.Cleanup(release) // before the harness stops the keeper
	h.keeperHello()
	h.waitWaiters(2, "warden_wait and the watchdog")
	sc.stalled.Store(true)
	h.send(ipc.Message{Type: ipc.TypeHealth, ID: "h"})
	select {
	case <-sc.blocked:
	case <-within(patience):
		t.Fatal("the loop never asked the clock while handling health")
	}
	h.clk.Advance(healthBound / 2)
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

// A keeper whose own executable is the trial's but whose version is not the
// trial's (the binary's compiled version differs from the version it was
// asked to try) does not run on as some other keeper: it notes the mismatch,
// starts nothing and returns an error (the keeper role exits non-zero), and
// the known-good keeper that bin/nestbox starts next counts the attempt.
func TestTrialKeeperVersionMismatchExits(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	writeKeeperTrial(t, l, statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 1})
	h := trialKeeper(t, l, nk.exe, "0.2.1", 0) // the file at 0.2.0's path says it is 0.2.1
	h.waitRecord("keeper.trial", func(r logx.Record) bool { return r.Code == "version_mismatch" })
	if err := h.runReturned(); err == nil {
		t.Fatal("Run returned no error after the version mismatch")
	}
	if len(h.findRecords("warden.start", nil)) != 0 || nk.starts(t) != 0 {
		t.Fatalf("a warden was started:\n%s", h.logText())
	}
	if tr := readState(t, l).KeeperTrial; tr == nil || tr.Attempts != 1 || len(tr.Failures) != 0 || !strings.HasPrefix(tr.Ended, "version mismatch") {
		t.Fatalf("keeper trial as the mismatched keeper left it: %+v", tr)
	}
	h.stop()
	h2 := startHarness(t, l) // bin/nestbox: the known-good keeper
	if m := h2.hello(); !reflect.DeepEqual(noEnds(m.KeeperTrial), info("0.2.0", 1, 1, false)) {
		t.Fatalf("the known-good keeper's hello: keeper trial %+v", m.KeeperTrial)
	}
	if tr := readState(t, l).KeeperTrial; tr == nil || len(tr.Failures) != 1 || !strings.HasPrefix(tr.Failures[0], "version mismatch") {
		t.Fatalf("keeper trial after the count: %+v", tr)
	}
}

// The trial record is saved before the ack; when it cannot be saved, the
// request gets an ack error and nothing stops: no exec, the service and the
// warden run on, and no trial is left in memory either.
func TestUpgradeKeeperRecordNotSavedRefused(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	var execs atomic.Int32
	h := startHarnessWith(t, l, func(c *Config) {
		c.Exec = func(string, []string, []string) error { execs.Add(1); return errors.New("not in this test") }
	})
	h.hello()
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}})
	a := h.waitState("a", ipc.StateRunning)
	old := readState(t, l).Warden
	if old == nil {
		t.Fatal("no warden recorded")
	}
	// The state file's place is taken by a folder that is not empty, so the
	// file cannot be replaced, whoever runs the test.
	stateFile := l.KeeperFile()
	if err := os.Remove(stateFile); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stateFile, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := h.upgradeKeeper("u", nk.exe, "0.2.0")
	if err := os.RemoveAll(stateFile); err != nil {
		t.Fatal(err)
	}
	h.request(ipc.Message{Type: ipc.TypeSetState, ID: "s", Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}}) // saved again
	if r.OK || r.Code != ipc.CodeStateNotSaved {
		t.Fatalf("upgrade_keeper whose record cannot be saved: %+v, want an ack error", r)
	}
	h.healthTrial("h", nil)
	if execs.Load() != 0 {
		t.Fatal("executed a new keeper whose trial is not recorded")
	}
	mustAlive(t, "after the refusal", a)
	if w := readState(t, l).Warden; w == nil || w.PID != old.PID || !proc.Alive(sysProcs, old.PID, old.Start) {
		t.Fatalf("the warden %+v did not stay (now %+v)", old, w)
	}
	if st := readState(t, l); st.KeeperTrial != nil {
		t.Fatalf("keeper trial %+v in the file", st.KeeperTrial)
	}
}

// wardenAfterExec is the executable of the first warden started after the
// keeper replaced itself.
func wardenAfterExec(t *testing.T, h *harness) string {
	t.Helper()
	var exe string
	eventually(t, "a warden started after the exec", func() bool {
		seen := false
		for _, r := range h.records() {
			if r.Op == "keeper.exec" {
				seen = true
			} else if seen && r.Op == "warden.start" {
				exe = r.Attr("exe")
				return true
			}
		}
		return false
	})
	return exe
}

// watchdogScale is the timer scale of the child keepers of the test whose new
// keeper answers no health: its watchdog's five minutes are 0.3 s.
const watchdogScale = 0.001

// upgrade_keeper with retry takes the version off the bad list before the
// checks, as upgrade_warden does: the user asked for it once more. Without
// retry the same request is refused.
func TestUpgradeKeeperRetryForgetsTheBadVersion(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{}, WardenVersions: &statefile.WardenVersions{KnownGood: knownGoodOwn(t), Bad: []string{"0.3.0"}}})
	next := placeWarden(t, l, "0.3.0")
	h := startHarnessWith(t, l, func(c *Config) {
		c.Exec = func(string, []string, []string) error { return errors.New("not in this test") }
	})
	h.hello()
	if r := h.upgradeKeeper("u1", next.exe, "0.3.0"); r.OK || r.Code != ipc.CodeBadVersion {
		t.Fatalf("without retry: %+v, want refused on the bad list", r)
	}
	r := h.request(ipc.Message{Type: ipc.TypeUpgradeKeeper, ID: "u2", Exe: next.exe, Version: "0.3.0", Retry: true})
	if r.Type != ipc.TypeAck || !r.OK {
		t.Fatalf("with retry: %+v, want accepted", r)
	}
	if st := readState(t, l); st.KeeperTrial == nil || st.KeeperTrial.Version != "0.3.0" || slices.Contains(badOf(st), "0.3.0") {
		t.Fatalf("after the retry: trial %+v, bad %v", st.KeeperTrial, badOf(st))
	}
}

// A trial time of zero waits for nothing but the first answered health; a
// record without one keeps the ten minutes.
func TestAKeeperTrialOfNoTimeIsStableAtItsFirstHealth(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	zero := ipc.Duration(0)
	writeKeeperTrial(t, l, statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 1, TrialTime: &zero})
	h := trialKeeper(t, l, nk.exe, "0.2.0", 0)
	if m := h.hello(); m.KeeperTrial == nil || m.KeeperTrial.Stable {
		t.Fatalf("hello's keeper trial %+v", m.KeeperTrial)
	}
	h.healthTrial("h1", info("0.2.0", 1, 0, true))
}

func TestAKeeperTrialTellsWhenItEnds(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	three := ipc.Duration(3 * time.Minute)
	writeKeeperTrial(t, l, statefile.KeeperTrial{Exe: nk.exe, Version: "0.2.0", From: harnessVersion, Attempts: 1, TrialTime: &three})
	h := trialKeeper(t, l, nk.exe, "0.2.0", 0)
	h.hello()
	r := h.healthTrial("h1", info("0.2.0", 1, 0, false))
	if want := h.clk.Now().Add(3 * time.Minute); !r.KeeperTrial.Ends.Equal(want) {
		t.Fatalf("ends %s, want %s", r.KeeperTrial.Ends, want)
	}
	h.clk.Advance(3 * time.Minute)
	h.healthTrial("h2", info("0.2.0", 1, 0, true))
}

func TestUpgradeKeeperKeepsTheTrialsTimeItWasGiven(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	nk := placeWarden(t, l, "0.2.0")
	h := startHarnessWith(t, l, func(c *Config) { c.Exec = func(string, []string, []string) error { return nil } })
	h.hello()
	zero := ipc.Duration(0)
	if r := h.request(ipc.Message{Type: ipc.TypeUpgradeKeeper, ID: "u", Exe: nk.exe, Version: "0.2.0", TrialTime: &zero}); !r.OK {
		t.Fatalf("upgrade_keeper: %+v", r)
	}
	if tr := readState(t, l).KeeperTrial; tr == nil || tr.TrialTime == nil || *tr.TrialTime != 0 {
		t.Fatalf("the trial's record %+v", tr)
	}
}

// An ordinary update, from 0.5.0 to 0.5.1, and back: first the warden, then the
// keeper. The known-good warden stays that of the keeper that may still be
// gone back to until the new keeper's trial is over; from then on it is the
// new keeper's, so the version before starts its own warden again.
func TestTheKnownGoodWardenFollowsTheKeeperThatRuns(t *testing.T) {
	t.Parallel()
	const before, after = "0.5.0", "0.5.1"
	l := newLayout(t)
	exe := map[string]string{before: linkKeeper(t, l, before), after: linkKeeper(t, l, after)}
	repoint(t, l.Bin(), exe[before])
	start := func(ver string) *harness {
		t.Helper()
		return startHarnessWith(t, l, func(c *Config) {
			c.Version, c.WardenExe = ver, exe[ver]
			c.Exec = func(string, []string, []string) error { return nil }
		})
	}
	started := func(h *harness, ver string) {
		t.Helper()
		if r := h.waitRecord("warden.start", nil); r.Attr("exe") != resolved(t, exe[ver]) { // written after the hello
			t.Fatalf("not the warden of %s was started; log:\n%s", ver, h.logText())
		}
	}
	recorded := func(ver, keeper string) {
		t.Helper()
		if got, want := knownGood(readState(t, l)), (statefile.KnownGoodWarden{Exe: resolved(t, exe[ver]), Version: ver, Keeper: keeper}); got != want {
			t.Fatalf("the known-good warden is %+v, want %+v", got, want)
		}
	}

	h := start(before)
	h.hello()
	if r := h.request(ipc.Message{Type: ipc.TypeUpgradeWarden, ID: "w", Exe: exe[after], Version: after, TrialTime: new(ipc.Duration)}); !r.OK {
		t.Fatalf("upgrade_warden: %s", r.Error)
	}
	h.waitTrialStart(1)
	h.keeperHello()
	h.sayHello("warden", after)
	h.waitRecord("warden.known_good", nil)
	recorded(after, before)
	for _, id := range []string{"k1", "k2"} {
		if r := h.request(ipc.Message{Type: ipc.TypeUpgradeKeeper, ID: id, Exe: exe[after], Version: after, TrialTime: new(ipc.Duration)}); !r.OK {
			t.Fatalf("upgrade_keeper: %s", r.Error)
		}
		if err := h.runReturned(); err != nil {
			t.Fatal(err)
		}
		h.stop()
		h = start(after) // on trial
		h.keeperHello()
		started(h, after)
		recorded(after, before)
		if id == "k1" { // it ends in its trial: the keeper before goes on with the warden it knows
			h.stop()
			h = start(before)
			h.keeperHello()
			started(h, after)
			recorded(after, before)
		}
	}
	h.sayHello("warden", after)
	h.healthTrial("h1", info(after, 2, 1, true))
	repoint(t, l.Bin(), exe[after])
	h.healthTrial("h2", nil)
	recorded(after, after)
	h.stop()

	// Back, by the rule of the version before (ofLineage has not changed).
	repoint(t, l.Bin(), exe[before])
	h = start(before)
	h.keeperHello()
	started(h, before)
	recorded(before, before)
}

// A record that an earlier version's keeper left for this version's warden is
// put right by a keeper that starts without a trial.
func TestAKeeperWithoutATrialTakesOverTheRecordOfItsWarden(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	exe := linkKeeper(t, l, "0.5.1")
	writeState(t, l, statefile.State{WardenVersions: &statefile.WardenVersions{KnownGood: &statefile.KnownGoodWarden{Exe: resolved(t, exe), Version: "0.5.1", Keeper: "0.5.0"}}})
	h := trialKeeper(t, l, exe, "0.5.1", 1)
	h.hello()
	if got := knownGood(readState(t, l)); got != (statefile.KnownGoodWarden{Exe: resolved(t, exe), Version: "0.5.1", Keeper: "0.5.1"}) {
		t.Errorf("the known-good warden is %+v", got)
	}
}
