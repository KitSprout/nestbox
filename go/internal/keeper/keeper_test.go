package keeper

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

// A service that keeps failing, of whatever kind, is restarted after the delays of
// its restart policy, each measured on the keeper's clock.
//
//gate:slow runs a real service through eight starts
func TestRestartDelays(t *testing.T) {
	t.Parallel()
	for _, of := range []ipc.Service{ipc.Folder("a"), ipc.Extension("a")} {
		t.Run(of.Kind, func(t *testing.T) {
			t.Parallel()
			h := startHarness(t, newLayout(t))
			h.hello()
			spec := shSpec("", "exit 1")
			spec.Service = of
			h.setState("1", []ipc.LaunchSpec{spec.WithID()}, nil)
			t0 := h.clk.Now()
			want := []time.Duration{0, 0, 10 * time.Second, 30 * time.Second, 60 * time.Second, 120 * time.Second, 300 * time.Second, 300 * time.Second}
			elapsed := time.Duration(0)
			for i, d := range want {
				if d > 0 {
					h.waitStateOf(of, ipc.StateBackoff)
					h.clk.Advance(d)
					elapsed += d
				}
				got := h.waitStateOf(of, ipc.StateRunning)
				if !got.Since.Equal(t0.Add(elapsed)) {
					t.Fatalf("start %d at %v, want %v", i, got.Since.Sub(t0), elapsed)
				}
			}
		})
	}
}

func TestStableRunResetsBackoff(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	flag := l.Home + "/exit-now"
	h := startHarness(t, l)
	h.hello()
	// Runs until the flag file appears, then exits.
	h.setState("1", []ipc.LaunchSpec{shSpec("a", "trap 'exit 0' INT; while [ ! -f "+flag+" ] && kill -0 $PPID 2>/dev/null; do sleep 0.02; done; rm -f "+flag+"; exit 1")}, nil)
	first := h.waitState("a", ipc.StateRunning)
	// A quick exit first: the second start is immediate (delay 0), the third
	// would wait 10 s.
	_ = os.WriteFile(flag, nil, 0o600)
	h.waitState("a", ipc.StateExited)
	h.waitState("a", ipc.StateRunning)
	// Now run for the stable time before exiting: the backoff starts over at 0.
	h.clk.Advance(10 * time.Minute)
	_ = os.WriteFile(flag, nil, 0o600)
	again := h.waitState("a", ipc.StateRunning)
	if !again.Since.Equal(first.Since.Add(10 * time.Minute)) {
		t.Fatalf("restart after a stable run at %v, want immediately at %v", again.Since, first.Since.Add(10*time.Minute))
	}
}

// A hold is part of the desired state: a held folder is not restarted, the
// hold is kept in the state file, and the end of the hold starts it.
func TestHoldInDesiredState(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	flag := l.Home + "/exit-now"
	h := startHarness(t, l)
	h.hello()
	a := shSpec("a", "trap 'exit 0' INT; while [ ! -f "+flag+" ] && kill -0 $PPID 2>/dev/null; do sleep 0.02; done; rm -f "+flag+"; exit 1")
	h.setState("1", []ipc.LaunchSpec{a}, nil)
	h.waitState("a", ipc.StateRunning)
	hold := ipc.Hold{Service: ipc.Folder("a"), Module: "online", Reason: "remote_control_off"}
	if r := h.request(ipc.Message{Type: ipc.TypeSetState, ID: "2", Specs: []ipc.LaunchSpec{a}, Holds: []ipc.Hold{hold}}); !r.OK {
		t.Fatalf("set_state with a hold refused: %s", r.Error)
	}
	if st := readState(t, l); len(st.Desired.Holds) != 1 || st.Desired.Holds[0] != hold {
		t.Fatalf("holds in the state file %+v, want %+v", st.Desired.Holds, hold)
	}
	_ = os.WriteFile(flag, nil, 0o600)
	h.waitState("a", ipc.StateHeld)
	h.clk.Advance(time.Hour)
	h.stillWaiting(0, "a held folder has no restart timer")
	if r := h.request(ipc.Message{Type: ipc.TypeSetState, ID: "3", Specs: []ipc.LaunchSpec{a}}); !r.OK {
		t.Fatalf("set_state without the hold refused: %s", r.Error)
	}
	h.waitState("a", ipc.StateRunning)
	if st := readState(t, l); len(st.Desired.Holds) != 0 {
		t.Fatalf("holds in the state file %+v after their end", st.Desired.Holds)
	}
}

// Holds survive a keeper restart in its state file: a keeper with no warden
// answer starts from the stored desired state and leaves a held folder alone.
//
//gate:slow starts the keeper twice over real services and wardens
func TestHoldSurvivesKeeperRestart(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	h.setState("1", []ipc.LaunchSpec{shSpec("a", sleepy), shSpec("b", sleepy)}, nil, ipc.Hold{Service: ipc.Folder("a"), Module: "login", Reason: "login_invalid"})
	h.waitState("a", ipc.StateHeld)
	h.waitState("b", ipc.StateRunning)
	h.stop()

	h2 := startHarness(t, l)
	h2.hello()
	h2.clk.BlockUntil(1) // the wait for the warden's desired state
	h2.clk.Advance(keeperWardenWait)
	h2.waitState("a", ipc.StateHeld)
	h2.waitState("b", ipc.StateRunning)
	h2.noState("a", ipc.StateRunning, 100*time.Millisecond)
}

// A disabled folder stays disabled when the keeper restarts and starts from
// its stored desired state.
//
//gate:slow starts the keeper twice over real services
func TestDisabledSurvivesRestart(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	h.setState("1", []ipc.LaunchSpec{shSpec("a", sleepy), shSpec("b", sleepy)}, []string{"a"})
	h.waitState("b", ipc.StateRunning)
	h.stop()

	// A new keeper with no warden answer starts from the state file after
	// the warden wait: b runs, a stays disabled.
	h2 := startHarness(t, l)
	h2.hello()
	h2.clk.BlockUntil(1)
	h2.clk.Advance(keeperWardenWait)
	h2.waitState("b", ipc.StateRunning)
	h2.noState("a", ipc.StateRunning, 100*time.Millisecond)
}

func TestOneProcessPerFolder(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	ready := l.Home + "/ready"
	h := startHarness(t, l)
	h.hello()
	// The script reports readiness after its trap is in place, so the restart's
	// SIGINT cannot reach a shell that has not ignored it yet.
	h.setState("1", []ipc.LaunchSpec{shSpec("a", "trap '' INT; echo r >> "+ready+"; while kill -0 $PPID 2>/dev/null; do sleep 0.05; done")}, nil)
	old := h.waitState("a", ipc.StateRunning)
	waitLaunches(t, ready, 1)
	if i, err := sysProcs.Get(old.PID); err != nil || i.Run == "" || old.Run != i.Run || !old.Start.Equal(i.Start) {
		t.Fatalf("the service is told with the start %s %q; the system says %+v, %v", old.Start, old.Run, i, err)
	}
	h.send(ipc.Message{Type: ipc.TypeRestart, ID: "2", Service: ipc.Folder("a"), Mode: ipc.StopGraceful})
	h.clk.BlockUntil(1) // the stop grace timer
	pause(50 * time.Millisecond)
	if !alive(old) {
		t.Fatal("old service gone before the stop grace although it ignores SIGINT")
	}
	h.clk.Advance(ipc.StopGrace)
	next := h.waitState("a", ipc.StateRunning)
	if alive(old) {
		t.Fatal("new service started while the old one was still alive")
	}
	if next.PID == old.PID {
		t.Fatal("same pid reported for the new service")
	}
	// It ignores SIGINT too: end it at once so the keeper stops quickly.
	if r := h.request(ipc.Message{Type: ipc.TypeStop, ID: "3", Service: ipc.Folder("a"), Mode: ipc.StopNow}); !r.OK {
		t.Fatalf("stop now refused: %s", r.Error)
	}
	h.waitState("a", ipc.StateStopped)
}

// detached starts `sleep 30` in a process group of its own, adopted by
// launchd or init once its shell exits, and returns its process facts; the
// test's end kills it if it is still that process. A child of this test would
// stay a zombie until the test reaped it, which counts as alive.
func detached(t *testing.T) proc.Info {
	t.Helper()
	sh := exec.Command("sh", "-c", "sleep 30 >/dev/null 2>&1 & echo $!")
	sh.SysProcAttr = proc.NewGroup(nil)
	out, err := sh.Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	info, err := sysProcs.Get(pid)
	if err != nil {
		_ = syscall.Kill(pid, syscall.SIGKILL) // just started: certainly ours
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if proc.Alive(sysProcs, info.PID, info.Start) {
			_ = syscall.Kill(info.PID, syscall.SIGKILL)
		}
	})
	if info.PGID <= 1 || info.PGID == syscall.Getpgrp() {
		t.Fatalf("process group %d is not its own", info.PGID)
	}
	return info
}

func TestKillsLeftoversOnlyWhenStartMatches(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	info := detached(t)
	// Same pid, different start time: a pid the system gave to another program.
	writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{ipc.Folder("a"): {PID: info.PID, PGID: info.PGID, Start: info.Start.Add(-time.Hour)}}})
	h := startHarness(t, l)
	h.hello() // the keeper ends leftovers before it starts the warden
	if !proc.Alive(sysProcs, info.PID, info.Start) {
		t.Fatal("killed a process whose start time did not match")
	}
	h.stop()

	// Matching start time: it is our leftover, killed with its group.
	writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{ipc.Folder("a"): {PID: info.PID, PGID: info.PGID, Start: info.Start}}})
	h2 := startHarness(t, l)
	h2.hello()
	if proc.Alive(sysProcs, info.PID, info.Start) {
		t.Fatal("leftover service survived")
	}
	if len(h2.findRecords("keeper.leftover", attrs("what", "service", "pgid", itoa(info.PGID)))) != 1 {
		t.Fatalf("no record of the leftover ended with its group; log:\n%s", h2.logText())
	}
}

// A leftover whose recorded process group is not the group it is in now is
// ended alone: the recorded group (here another program's) is not
// signalled.
func TestLeftoverGroupMustMatchLiveGroup(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	left, other := detached(t), detached(t)
	writeState(t, l, statefile.State{Services: map[ipc.Service]statefile.ProcRef{ipc.Folder("a"): {PID: left.PID, PGID: other.PGID, Start: left.Start}}})
	h := startHarness(t, l)
	h.hello() // the keeper ends leftovers before it starts the warden
	eventually(t, "the leftover's end", func() bool { return !proc.Alive(sysProcs, left.PID, left.Start) })
	if !proc.Alive(sysProcs, other.PID, other.Start) {
		t.Fatal("the process in the recorded group, which the leftover is not in, was killed")
	}
}

// leftoverTarget signals a recorded group only when the live process is in it
// and it is not the keeper's own; otherwise only the pid.
func TestLeftoverTarget(t *testing.T) {
	const own = 500
	for _, tc := range []struct {
		name      string
		rec, live int // recorded and live process groups of pid 700
		pid       int
		group     bool
	}{
		{"its own group, as recorded", 700, 700, 700, true},
		{"a group it shares, as recorded", 650, 650, 650, true},
		{"live group differs", 650, 700, 700, false},
		{"the keeper's own group", own, own, 700, false},
		{"no group recorded", 0, 700, 700, false},
		{"group 1", 1, 1, 700, false},
	} {
		pid, group := leftoverTarget(statefile.ProcRef{PID: 700, PGID: tc.rec}, proc.Info{PID: 700, PGID: tc.live}, own)
		if pid != tc.pid || group != tc.group {
			t.Errorf("%s: (%d, %v), want (%d, %v)", tc.name, pid, group, tc.pid, tc.group)
		}
	}
}

// A state file can say anything: a recorded pid of 1 or less is never a
// leftover to end (kill(0) is the keeper's own group, kill(-1) every process
// of the user, pid 1 launchd or init). Tested on the decision itself.
func TestLeftoverCandidateNeverAPidOfOneOrLess(t *testing.T) {
	for _, pid := range []int{-1, 0, 1} {
		if leftoverCandidate(statefile.ProcRef{PID: pid, PGID: pid}) {
			t.Errorf("pid %d counts as a leftover to end", pid)
		}
	}
	if !leftoverCandidate(statefile.ProcRef{PID: os.Getpid()}) {
		t.Error("an ordinary pid does not count")
	}
}

func TestCorruptStateFile(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	_ = os.WriteFile(l.KeeperFile(), []byte("{not json"), 0o600)
	h := startHarness(t, l)
	h.hello() // the warden still starts
	if len(h.sink.Find("keeper", "keeper.state", "state_unreadable", "")) != 1 {
		t.Errorf("no record of the unreadable state file:\n%s", h.logText())
	}
	h.setState("1", []ipc.LaunchSpec{shSpec("a", sleepy)}, nil)
	h.waitState("a", ipc.StateRunning)
}

// A restarted keeper whose warden sends no desired state starts the services
// of its stored desired state when the warden wait ends.
//
//gate:slow starts the keeper twice over real services
func TestWardenWaitFallback(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	up := filepath.Join(l.Home, "b-is-up") // once its trap is set: a shell can pass over a SIGINT before
	h.startAll("1", shSpec("a", sleepy), shSpec("b", launchLog(up, "up")))
	waitLaunches(t, up, 1)
	h.stop()

	h2 := startHarness(t, l)
	h2.hello()
	h2.clk.BlockUntil(1) // the wait for the warden's desired state
	h2.clk.Advance(keeperWardenWait - time.Millisecond)
	h2.stillWaiting(1, "1 ms before the warden wait ends")
	h2.clk.Advance(time.Millisecond)
	a := h2.waitState("a", ipc.StateRunning)
	h2.waitState("b", ipc.StateStarting)
	h2.clk.Advance(keeperStartSpacing)
	h2.waitState("b", ipc.StateRunning)
	waitLaunches(t, up, 2)
	// The warden then sends a spec that differs only for b: a keeps running.
	h2.drainEvents()
	b2 := shSpec("b", sleepy+" #2")
	h2.setState("2", []ipc.LaunchSpec{shSpec("a", sleepy), b2}, nil)
	nb := h2.waitState("b", ipc.StateRunning)
	if nb.SpecID != b2.SpecID {
		t.Fatalf("b runs spec %s, want %s", nb.SpecID, b2.SpecID)
	}
	if !alive(a) {
		t.Fatal("unchanged folder a was restarted")
	}
}

// Services that start together start keeperStartSpacing apart, or after their
// spec's start delay when that is longer.
func TestStartSpacing(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	c := shSpec("c", sleepy)
	c.StartDelay = ipc.Duration(10 * time.Second)
	c = c.WithID()
	t0 := h.clk.Now()
	h.setState("1", []ipc.LaunchSpec{shSpec("a", sleepy), shSpec("b", sleepy), c}, nil)
	if a := h.waitState("a", ipc.StateRunning); !a.Since.Equal(t0) {
		t.Fatalf("a started at %v, want at once", a.Since.Sub(t0))
	}
	h.waitState("b", ipc.StateStarting)
	h.waitState("c", ipc.StateStarting)
	h.clk.Advance(keeperStartSpacing - time.Millisecond)
	h.stillWaiting(2, "b's spacing 1 ms early")
	h.clk.Advance(time.Millisecond)
	if b := h.waitState("b", ipc.StateRunning); !b.Since.Equal(t0.Add(keeperStartSpacing)) {
		t.Fatalf("b started at %v, want %v", b.Since.Sub(t0), keeperStartSpacing)
	}
	h.clk.Advance(10*time.Second - keeperStartSpacing)
	if c := h.waitState("c", ipc.StateRunning); !c.Since.Equal(t0.Add(10 * time.Second)) {
		t.Fatalf("c started at %v, want its start delay of 10s", c.Since.Sub(t0))
	}
	// A folder added later, alone, starts at once.
	t1 := h.clk.Now()
	h.setState("2", []ipc.LaunchSpec{shSpec("a", sleepy), shSpec("b", sleepy), c, shSpec("d", sleepy)}, nil)
	if d := h.waitState("d", ipc.StateRunning); !d.Since.Equal(t1) {
		t.Fatalf("d started at %v, want at once", d.Since.Sub(t1))
	}
}

func TestGroupKilledOnCrash(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	pidFile := l.Home + "/child.pid"
	// The service starts a child in its group, then dies; the child must not
	// outlive it (force-ended services leave their sessions).
	h.setState("1", []ipc.LaunchSpec{shSpec("a", "sleep 30 & echo $! > "+pidFile+"; while [ ! -f "+pidFile+".go ] && kill -0 $PPID 2>/dev/null; do sleep 0.02; done; kill -9 $$")}, nil)
	h.waitState("a", ipc.StateRunning)
	var child int
	eventually(t, "the child's pid", func() bool {
		b, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		child, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return child > 0
	})
	info, err := sysProcs.Get(child)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(pidFile+".go", nil, 0o600)
	h.waitState("a", ipc.StateExited)
	if proc.Alive(sysProcs, child, info.Start) {
		t.Fatal("session-like child survived its service's crash")
	}
	h.waitState("a", ipc.StateRunning) // restarted after the crash
}

func TestRingOutput(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	h.setState("1", []ipc.LaunchSpec{shSpec("a", "echo out-line; echo err-line >&2; "+sleepy)}, nil)
	h.waitState("a", ipc.StateRunning)
	var r ipc.Message
	eventually(t, "the service's output", func() bool {
		r = h.request(ipc.Message{Type: ipc.TypeGetOutput, ID: "o", Service: ipc.Folder("a")})
		return strings.Contains(string(r.Stdout), "out-line") && strings.Contains(string(r.Stderr), "err-line")
	})
	if r := h.request(ipc.Message{Type: ipc.TypeGetOutput, ID: "x", Service: ipc.Folder("nope")}); r.Type != ipc.TypeAck || r.OK {
		t.Fatalf("output of an unknown folder: %+v, want an ack with an error", r)
	}
}

// A spec that asks for a terminal starts the service on a pseudo-terminal; its
// output arrives on the standard output stream.
func TestServiceOnTerminal(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	a := shSpec("a", "if [ -t 0 ] && [ -t 1 ]; then echo on-a-terminal; else echo no-terminal; fi; "+sleepy)
	a.TTY = true
	a = a.WithID()
	h.setState("1", []ipc.LaunchSpec{a}, nil)
	p := h.waitState("a", ipc.StateRunning)
	var r ipc.Message
	eventually(t, "the service's terminal output", func() bool {
		r = h.request(ipc.Message{Type: ipc.TypeGetOutput, ID: "o", Service: ipc.Folder("a")})
		return strings.Contains(string(r.Stdout), "terminal")
	})
	if !strings.Contains(string(r.Stdout), "on-a-terminal") {
		t.Fatalf("output %q, want the service on a terminal", r.Stdout)
	}
	if info, err := sysProcs.Get(p.PID); err != nil || info.PGID != p.PID {
		t.Fatalf("the service on a terminal: %+v, %v; want its own process group", info, err)
	}
}

// A warden that ends is started again at once, and the services do not notice:
// the same process keeps running, with no new start.
func TestWardenRestarted(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	a := h.startAll("1", shSpec("a", sleepy))[0]
	h.drainEvents()
	h.endWarden() // the warden exits
	// First restart is immediate (delay 0).
	h.hello()
	// The new warden is told the service's state: the same process, since the
	// same time.
	if got := h.waitState("a", ipc.StateRunning); got.PID != a.PID || !got.Since.Equal(a.Since) {
		t.Fatalf("after the warden's restart a is %+v, want %+v", got, a)
	}
	mustAlive(t, "after the warden's restart", a)
}

// The keeper's hello to a new warden names the specs it holds and its
// services' states, and a desired
// state that repeats them (a warden that cannot build a folder's spec yet)
// leaves the service as it is: the same process, no stop and no start.
func TestHelloNamesTheHeldSpecsAndRepeatingThemRestartsNothing(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	spec := shSpec("a", sleepy)
	a := h.startAll("1", spec)[0]
	h.drainEvents()
	h.endWarden()
	kh := h.hello()
	if len(kh.Specs) != 1 || kh.Specs[0].Name != "a" || kh.Specs[0].SpecID != spec.SpecID {
		t.Fatalf("the keeper's hello names the specs %+v, want a's %s", kh.Specs, spec.SpecID)
	}
	if len(kh.Services) != 1 || kh.Services[0].PID != a.PID || kh.Services[0].State != ipc.StateRunning {
		t.Fatalf("the keeper's hello names the services %+v, want a running with pid %d", kh.Services, a.PID)
	}
	h.waitState("a", ipc.StateRunning)
	if r := h.request(ipc.Message{Type: ipc.TypeSetState, ID: "2", Specs: kh.Specs}); !r.OK {
		t.Fatalf("set_state refused: %s", r.Error)
	}
	h.noState("a", ipc.StateExited, 200*time.Millisecond)
	h.noState("a", ipc.StateStopped, 0)
	mustAlive(t, "after the repeated spec", a)
	if r := h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h"}); len(r.Services) != 1 || r.Services[0].PID != a.PID {
		t.Fatalf("health %+v, want a with pid %d", r.Services, a.PID)
	}
}

func TestHealthReply(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	h.setState("1", []ipc.LaunchSpec{shSpec("a", sleepy)}, nil)
	h.waitState("a", ipc.StateRunning)
	r := h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h", CID: "c1"})
	if r.Version != harnessVersion || len(r.Services) != 1 || r.Services[0].State != ipc.StateRunning || r.CID != "c1" {
		t.Fatalf("health reply %+v", r)
	}
}

// Every warden message but hello, health and get_output is answered by an ack
// with its id and correlation id; a type the keeper does not know is answered
// with an error and not acted on.
func TestAcksCarryIDAndCorrelation(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	r := h.request(ipc.Message{Type: ipc.TypeSetState, ID: "s1", CID: "cid-1"})
	if r.Type != ipc.TypeAck || !r.OK || r.ID != "s1" || r.CID != "cid-1" {
		t.Fatalf("ack %+v", r)
	}
	r = h.request(ipc.Message{Type: ipc.TypeStop, ID: "s2", CID: "cid-2", Service: ipc.Folder("nope")})
	if r.Type != ipc.TypeAck || r.OK || r.Code != ipc.CodeUnknownService || r.CID != "cid-2" {
		t.Fatalf("ack for an unknown service %+v", r)
	}
	r = h.request(ipc.Message{Type: "set_moon_phase", ID: "s3"})
	if r.Type != ipc.TypeAck || r.OK || r.Code != ipc.CodeUnknownMessage {
		t.Fatalf("ack for an unknown type %+v", r)
	}
}

// log_debug sets the debug selectors in effect with their ends; a selector of
// the wrong shape is refused.
func TestLogDebugSetsSelectors(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	now := h.clk.Now()
	if h.levels.Debug(now, "keeper", "") {
		t.Fatal("debug on before log_debug")
	}
	until := now.Add(time.Hour)
	r := h.request(ipc.Message{Type: ipc.TypeLogDebug, ID: "d1", Debug: []ipc.DebugSelector{{Selector: "keeper", Until: until}, {Selector: "folder:notes"}}})
	if !r.OK {
		t.Fatalf("log_debug refused: %s", r.Error)
	}
	if !h.levels.Debug(now, "keeper", "") || h.levels.Debug(until, "keeper", "") || !h.levels.Debug(until.Add(time.Hour), "online", "notes") {
		t.Fatal("the selectors are not in effect as sent")
	}
	if r := h.request(ipc.Message{Type: ipc.TypeLogDebug, ID: "d2", Debug: []ipc.DebugSelector{{Selector: "Not A Selector"}}}); r.OK {
		t.Fatal("a malformed selector was accepted")
	}
	if r := h.request(ipc.Message{Type: ipc.TypeLogDebug, ID: "d3"}); !r.OK || h.levels.Debug(now, "keeper", "") {
		t.Fatalf("an empty log_debug did not turn debug off: %+v", r)
	}
}

// A log_debug that carries the log size sets the size the keeper's own log
// file is rotated at; one without it leaves the size alone.
func TestLogDebugSetsTheLogFileSize(t *testing.T) {
	t.Parallel()
	var got []int64
	var mu sync.Mutex
	h := startHarnessWith(t, newLayout(t), func(c *Config) {
		c.SetLogFileBytes = func(n int64) { mu.Lock(); got = append(got, n); mu.Unlock() }
	})
	h.hello()
	size := int64(5 << 20)
	if r := h.request(ipc.Message{Type: ipc.TypeLogDebug, ID: "s1", LogFileBytes: &size}); !r.OK {
		t.Fatalf("refused: %s", r.Error)
	}
	if r := h.request(ipc.Message{Type: ipc.TypeLogDebug, ID: "s2"}); !r.OK {
		t.Fatalf("refused: %s", r.Error)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0] != size {
		t.Fatalf("sizes set %v, want [%d]", got, size)
	}
}

func TestSpecRemovedStopsService(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	h.setState("1", []ipc.LaunchSpec{shSpec("a", sleepy)}, nil)
	a := h.waitState("a", ipc.StateRunning)
	h.setState("2", nil, nil)
	h.waitState("a", ipc.StateStopped)
	if alive(a) {
		t.Fatal("service of a folder no longer listed still runs")
	}
}

// A service the warden has just stopped and whose specs are then re-sent with a
// new spec starts once, with the new spec, never with the old one first.
//
//gate:slow runs real wardens and services as processes through several starts
func TestResentStateAfterStopLaunchesOnlyNewSpec(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	file := l.Home + "/launches"
	h := startHarness(t, l)
	h.hello()
	h.setState("1", []ipc.LaunchSpec{shSpec("a", launchLog(file, "v1"))}, nil)
	h.waitState("a", ipc.StateRunning)
	waitLaunches(t, file, 1)
	if r := h.request(ipc.Message{Type: ipc.TypeStop, ID: "2", Service: ipc.Folder("a"), Mode: ipc.StopGraceful}); !r.OK {
		t.Fatalf("stop refused: %s", r.Error)
	}
	h.waitState("a", ipc.StateStopped)
	h.setState("3", []ipc.LaunchSpec{shSpec("a", launchLog(file, "v2"))}, nil)
	h.waitState("a", ipc.StateRunning)
	waitLaunches(t, file, 2)
	if n := h.countStates("a", ipc.StateRunning, 200*time.Millisecond); n != 0 {
		t.Fatalf("%d more launches after the re-sent state, want none (the old spec must not start again)", n)
	}
	if got := strings.Join(readLaunches(t, file), ","); got != "v1,v2" {
		t.Fatalf("launches %q, want v1,v2", got)
	}
}

// A folder enabled again after a disable starts; one re-sent while still
// disabled starts nothing.
func TestDisabledChangeStartsOnlyOnEnable(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	file := l.Home + "/launches"
	h := startHarness(t, l)
	h.hello()
	v1, v2 := shSpec("a", launchLog(file, "v1")), shSpec("a", launchLog(file, "v2"))
	h.setState("1", []ipc.LaunchSpec{v1}, []string{"a"})
	h.setState("2", []ipc.LaunchSpec{v1}, []string{"a"})
	if r := h.request(ipc.Message{Type: ipc.TypeSetState, ID: "3", Specs: []ipc.LaunchSpec{v2}, Disabled: []ipc.Service{ipc.Folder("a")}}); !r.OK {
		t.Fatal(r.Error)
	}
	h.noState("a", ipc.StateRunning, 100*time.Millisecond)
	if got := readLaunches(t, file); len(got) != 0 {
		t.Fatalf("disabled folder launched: %v", got)
	}
	h.setState("4", []ipc.LaunchSpec{v2}, nil)
	h.waitState("a", ipc.StateRunning)
	waitLaunches(t, file, 1)
	if got := strings.Join(readLaunches(t, file), ","); got != "v2" {
		t.Fatalf("launches %q, want v2", got)
	}
}

// The end of a hold of a folder that was not held starts nothing: a desired
// state without holds re-sent after a stop leaves the service stopped.
func TestNoHoldEndWithoutHoldStartsNothing(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	file := l.Home + "/launches"
	h := startHarness(t, l)
	h.hello()
	a := shSpec("a", launchLog(file, "v1"))
	h.setState("1", []ipc.LaunchSpec{a}, nil)
	h.waitState("a", ipc.StateRunning)
	waitLaunches(t, file, 1)
	h.request(ipc.Message{Type: ipc.TypeStop, ID: "2", Service: ipc.Folder("a"), Mode: ipc.StopGraceful})
	h.waitState("a", ipc.StateStopped)
	if r := h.request(ipc.Message{Type: ipc.TypeSetState, ID: "3", Specs: []ipc.LaunchSpec{a}}); !r.OK {
		t.Fatalf("set_state refused: %s", r.Error)
	}
	h.noState("a", ipc.StateRunning, 100*time.Millisecond)
	if got := strings.Join(readLaunches(t, file), ","); got != "v1" {
		t.Fatalf("launches %q, want only v1", got)
	}
}

// A hold keeps a folder from starting and does not stop a service that runs:
// the held service goes on until it ends by itself, and is then reported held
// and not started again.
func TestAHoldStopsNoRunningServiceAndKeepsAFolderFromStarting(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	flag := l.Home + "/exit-now"
	h := startHarness(t, l)
	h.hello()
	a := shSpec("a", "trap 'exit 0' INT; while [ ! -f "+flag+" ] && kill -0 $PPID 2>/dev/null; do sleep 0.02; done; exit 1")
	run := h.startAll("1", a)[0]
	hold := ipc.Hold{Service: ipc.Folder("a"), Module: "online", Reason: "login_invalid"}
	b := shSpec("b", sleepy)
	if r := h.request(ipc.Message{Type: ipc.TypeSetState, ID: "2", Specs: []ipc.LaunchSpec{a, b}, Holds: []ipc.Hold{hold,
		{Service: ipc.Folder("b"), Module: "online", Reason: "login_invalid"}}}); !r.OK {
		t.Fatalf("set_state refused: %s", r.Error)
	}
	h.waitState("b", ipc.StateHeld)
	h.noState("a", ipc.StateStopped, 200*time.Millisecond)
	h.noState("a", ipc.StateExited, 0)
	h.noState("b", ipc.StateRunning, 0)
	mustAlive(t, "a held service", run)
	_ = os.WriteFile(flag, nil, 0o600)
	h.waitState("a", ipc.StateExited)
	h.waitState("a", ipc.StateHeld)
	h.noState("a", ipc.StateRunning, 100*time.Millisecond)
}

// A restart of a held folder whose service runs stops it, starts nothing and
// reports the folder held.
func TestARestartOfAHeldRunningServiceLeavesItHeld(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	a := shSpec("a", sleepy)
	run := h.startAll("1", a)[0]
	if r := h.request(ipc.Message{Type: ipc.TypeSetState, ID: "2", Specs: []ipc.LaunchSpec{a},
		Holds: []ipc.Hold{{Service: ipc.Folder("a"), Module: "online", Reason: "login_invalid"}}}); !r.OK {
		t.Fatalf("set_state refused: %s", r.Error)
	}
	if r := h.request(ipc.Message{Type: ipc.TypeRestart, ID: "3", Service: ipc.Folder("a")}); !r.OK {
		t.Fatalf("restart refused: %s", r.Error)
	}
	h.waitState("a", ipc.StateExited)
	h.waitState("a", ipc.StateHeld)
	h.noState("a", ipc.StateRunning, 100*time.Millisecond)
	if alive(run) {
		t.Fatal("the restarted service still runs")
	}
}

// One set_state that enables a disabled folder and changes its spec starts the
// service once, with the new spec.
func TestEnableWithChangedSpecLaunchesOnlyNewSpec(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	file := l.Home + "/launches"
	h := startHarness(t, l)
	h.hello()
	h.request(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{shSpec("a", launchLog(file, "v1"))}, Disabled: []ipc.Service{ipc.Folder("a")}})
	h.setState("2", []ipc.LaunchSpec{shSpec("a", launchLog(file, "v2"))}, nil)
	h.waitState("a", ipc.StateRunning)
	waitLaunches(t, file, 1)
	if n := h.countStates("a", ipc.StateRunning, 100*time.Millisecond); n != 0 {
		t.Fatalf("%d more launches, want exactly 1", n)
	}
	if got := strings.Join(readLaunches(t, file), ","); got != "v2" {
		t.Fatalf("launches %q, want only v2", got)
	}
}

// A folder disabled and enabled again while its service is still stopping
// starts once the service has exited.
func TestEnableDuringDisableStopStartsAfterExit(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	file := l.Home + "/launches"
	gate := l.Home + "/may-exit"
	h := startHarness(t, l)
	h.hello()
	// On SIGINT it waits for the gate file before it exits, so the enable
	// arrives while the stop is under way.
	sp := shSpec("a", "trap 'while [ ! -f "+gate+" ] && kill -0 $PPID 2>/dev/null; do sleep 0.02; done; exit 0' INT; echo v >> "+file+"; while kill -0 $PPID 2>/dev/null; do sleep 0.05; done")
	h.setState("1", []ipc.LaunchSpec{sp}, nil)
	first := h.waitState("a", ipc.StateRunning)
	waitLaunches(t, file, 1)
	h.setState("2", []ipc.LaunchSpec{sp}, []string{"a"})
	if r := h.request(ipc.Message{Type: ipc.TypeSetState, ID: "3", Specs: []ipc.LaunchSpec{sp}}); !r.OK {
		t.Fatal(r.Error)
	}
	_ = os.WriteFile(gate, nil, 0o600)
	next := h.waitState("a", ipc.StateRunning)
	if next.PID == first.PID {
		t.Fatal("same service reported again")
	}
}

// The output reply tells where each recent run of a service begins, so the
// warden reads the run that ended, not an earlier one.
func TestOutputRuns(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	h.setState("1", []ipc.LaunchSpec{shSpec("a", "echo out-$$; echo err-$$ >&2; exit 3")}, nil)
	first := h.waitState("a", ipc.StateRunning)
	second := h.waitState("a", ipc.StateRunning) // the first restart has no delay
	h.waitState("a", ipc.StateBackoff)           // the second waits 10 s
	r := h.request(ipc.Message{Type: ipc.TypeGetOutput, ID: "o", Service: ipc.Folder("a")})
	if len(r.Runs) != 2 {
		t.Fatalf("runs %+v, want 2", r.Runs)
	}
	seg := func(b []byte, i int, at func(ipc.OutputRun) int) string {
		end := len(b)
		if i+1 < len(r.Runs) {
			end = at(r.Runs[i+1])
		}
		return string(b[at(r.Runs[i]):end])
	}
	out := func(o ipc.OutputRun) int { return o.Stdout }
	errAt := func(o ipc.OutputRun) int { return o.Stderr }
	for i, p := range []ipc.ServiceProc{first, second} {
		if r.Runs[i].PID != p.PID || r.Runs[i].Cut {
			t.Fatalf("run %d: %+v, want pid %d", i, r.Runs[i], p.PID)
		}
		if got, want := seg(r.Stdout, i, out), fmt.Sprintf("out-%d\n", p.PID); got != want {
			t.Errorf("run %d's stdout %q, want %q (all: %q)", i, got, want, r.Stdout)
		}
		if got, want := seg(r.Stderr, i, errAt), fmt.Sprintf("err-%d\n", p.PID); got != want {
			t.Errorf("run %d's stderr %q, want %q (all: %q)", i, got, want, r.Stderr)
		}
	}
}

// A second keeper on the same data location exits with a clear error after
// the lock wait and kills nothing: the first keeper's service and warden keep
// running.
func TestSecondKeeperExitsAndKillsNothing(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	h.setState("1", []ipc.LaunchSpec{shSpec("a", sleepy)}, nil)
	srv := h.waitState("a", ipc.StateRunning)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	clk := clocktest.New(h.clk.Now())
	sink := &logtest.Sink{}
	go func() {
		done <- Run(ctx, Config{Layout: l, Clock: clk, WardenExe: "/usr/bin/false", Log: logx.New(sink, clk, nil, "keeper")})
	}()
	clk.BlockUntil(1) // the lock's retry
	clk.Advance(keeperLockWait)
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "keeper.lock") || !strings.Contains(err.Error(), "another keeper is already running") {
			t.Fatalf("second keeper: %v; want an error naming keeper.lock", err)
		}
	case <-within(patience):
		cancel()
		clocktest.Receive(t, "the end of the second keeper", done)
		t.Fatal("the second keeper ran")
	}
	if len(sink.Find("keeper", "keeper.lock", "keeper_running", "")) != 1 {
		t.Fatalf("no record of the refused start: %+v", sink.Records())
	}
	if !alive(srv) {
		t.Fatal("the second keeper killed the first one's service")
	}
	if r := h.request(ipc.Message{Type: ipc.TypeHealth, ID: "2"}); r.Type != ipc.TypeHealthReply {
		t.Fatalf("the first keeper's warden link: %+v", r)
	}
}

// A lock held only for a moment does not stop a keeper: a process that a keeper
// forked (a service being started) shares the lock's open file until its exec,
// so a keeper started right after another one was killed can find the lock
// briefly held. The keeper waits for it and then starts
// normally.
func TestKeeperWaitsForABrieflyHeldLock(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	holder, err := os.OpenFile(l.KeeperLock(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(holder.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, l)
	h.clk = clocktest.New(time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC))
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	exe := selfLink(t)
	go func() {
		h.done <- Run(ctx, Config{Layout: l, Clock: h.clk, WardenExe: exe, WardenArgs: []string{relayArg},
			WardenEnv: []string{"NESTBOX_HELPER_RELAY=" + h.ln.Addr().String(), "PATH=/usr/bin:/bin"}, Version: harnessVersion,
			Log: logx.New(h.sink, h.clk, nil, "keeper")})
	}()
	t.Cleanup(h.stop)
	h.clk.BlockUntil(1) // the lock's retry
	h.clk.Advance(keeperLockWait / 2)
	if len(h.findRecords("keeper.start", nil)) != 0 {
		t.Fatal("the keeper started while the lock was held")
	}
	holder.Close()
	go h.passLock()
	h.hello()
	if h.clk.Now().Sub(time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC)) >= keeperLockWait {
		t.Fatalf("the keeper waited %v for the lock", h.clk.Now().Sub(time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC)))
	}
}

// The keeper records each service's start and end with its folder, pid and
// exit, and its own start.
func TestServiceStartsAndEndsRecorded(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	h.waitRecord("keeper.start", attrs("version", harnessVersion))
	h.waitRecord("warden.start", nil)
	h.setState("1", []ipc.LaunchSpec{shSpec("a", "exit 3")}, nil)
	run := h.waitState("a", ipc.StateRunning)
	h.waitState("a", ipc.StateExited)
	h.waitRecord("service.exit", func(r logx.Record) bool {
		return r.Folder == "a" && r.Attr("pid") == itoa(run.PID) && r.Attr("exit") == "exit 3"
	})
	if len(h.findRecords("service.start", func(r logx.Record) bool { return r.Folder == "a" && r.Attr("pid") == itoa(run.PID) })) != 1 {
		t.Fatalf("the service's start is not recorded:\n%s", h.logText())
	}
}

// A service that ends while no warden listens leaves a service_exited record,
// delivered at the next hello, once.
//
//gate:slow runs real wardens and services as processes through several starts
func TestServiceEndWhileNoWardenIsRecorded(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	flag := l.Home + "/exit-now"
	h := startHarness(t, l)
	h.hello()
	h.setState("1", []ipc.LaunchSpec{shSpec("a", "trap 'exit 0' INT; while [ ! -f "+flag+" ] && kill -0 $PPID 2>/dev/null; do sleep 0.02; done; rm -f "+flag+"; exit 4")}, nil)
	h.waitState("a", ipc.StateRunning)
	h.stop()
	writeState(t, l, func() statefile.State { st := readState(t, l); st.Services = nil; return st }())

	h2 := startHarness(t, l)
	h2.keeperHello()
	h2.clk.BlockUntil(1)
	h2.clk.Advance(keeperWardenWait)
	eventually(t, "a running from the stored state", func() bool { return len(readState(t, l).Services) == 1 })
	// The warden ends twice: restarted at once, then after the second
	// restart delay, while which no warden listens.
	h2.endWarden()
	h2.keeperHello()
	h2.endWarden()
	h2.clk.BlockUntil(1)
	eventually(t, "no warden", func() bool { return readState(t, l).Warden == nil })
	ran := readState(t, l).Services[ipc.Folder("a")]
	_ = os.WriteFile(flag, nil, 0o600)
	waitStateFile(t, l, "a's end noted", func(st statefile.State) bool {
		return len(st.PendingRecords) == 1 && st.PendingRecords[0].Kind == ipc.RecordServiceExited && st.PendingRecords[0].Detail == "a exit 4"
	})
	h2.clk.Advance(10 * time.Second)
	h2.hello()
	if m := h2.waitMsg(ipc.TypePendingRecords); len(m.Records) != 1 || m.Records[0].Detail != "a exit 4" {
		t.Fatalf("records %+v", m.Records)
	} else if p := m.Records[0].Proc; p == nil || p.State != ipc.StateExited || p.PID != ran.PID || !p.Start.Equal(ran.Start) ||
		*p.ExitCode != 4 || p.Restarts != 0 || p.Since.IsZero() || m.Records[0].Earlier {
		t.Fatalf("the record of the end %+v, its run %+v; it ran as %+v", m.Records[0], p, ran)
	}
	waitStateFile(t, l, "no records after their delivery", func(st statefile.State) bool { return len(st.PendingRecords) == 0 })
}

// The state file holds the desired state as the warden last sent it.
func TestDesiredStateStored(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	a, b := shSpec("a", sleepy), shSpec("b", sleepy)
	hold := ipc.Hold{Service: ipc.Folder("b"), Module: "claudever", Reason: "no_usable_claude"}
	if r := h.request(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: []ipc.LaunchSpec{a, b}, Disabled: []ipc.Service{ipc.Folder("a")}, Holds: []ipc.Hold{hold}}); !r.OK {
		t.Fatal(r.Error)
	}
	st := readState(t, l)
	got, _ := json.Marshal(st.Desired)
	want, _ := json.Marshal(statefile.Desired{Specs: []ipc.LaunchSpec{a, b}, Disabled: []ipc.Service{ipc.Folder("a")}, Holds: []ipc.Hold{hold}})
	if string(got) != string(want) {
		t.Fatalf("desired state stored\n%s\nwant\n%s", got, want)
	}
	if fi, err := os.Stat(l.KeeperFile()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode: %v %v", fi.Mode().Perm(), err)
	}
}

// The keeper's own stop kills a service that ignores SIGINT once its shutdown
// grace has passed, before the service's own stop grace: nothing it started
// outlives it (a new keeper would start a second service for the folder).
func TestTheKeepersStopKillsWhatOutlivesItsShutdownGrace(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	stubborn, deaf := stubbornSpec(l, "a")
	a := h.startAll("1", stubborn)[0]
	eventually(t, "the trap", deaf)
	h.stop()
	h.wasKilled()
	if alive(a) {
		_ = syscall.Kill(-a.PGID, syscall.SIGKILL)
		t.Fatal("a service that ignores SIGINT outlived the keeper's stop")
	}
}

// stubbornSpec is a service that no SIGINT ends; deaf says that it is past the
// moment in which one still would.
func stubbornSpec(l layout.Layout, folder string) (sp ipc.LaunchSpec, deaf func() bool) {
	file := filepath.Join(l.Home, folder+"-deaf")
	sp = shSpec(folder, "trap '' INT; : > "+file+"; while kill -0 $PPID 2>/dev/null; do sleep 1; done")
	sp.StopGrace = ipc.Duration(time.Hour)
	return sp.WithID(), func() bool { _, err := os.Stat(file); return err == nil }
}

// wasKilled fails if everything ended within the shutdown grace.
func (h *harness) wasKilled() {
	h.t.Helper()
	if len(h.findRecords("keeper.stop", func(r logx.Record) bool { return r.Code == "shutdown_grace_passed" })) == 0 {
		h.t.Fatalf("nothing had to be killed; log:\n%s", h.logText())
	}
}

// slowKill is the system's process table on a computer so busy that a kill
// takes effect a moment after it was sent.
type slowKill struct {
	proc.Proc
	clk clock.Clock
}

func (p slowKill) KillGroup(pgid int, sig syscall.Signal) error {
	p.clk.AfterFunc(200*time.Millisecond, func() { _ = p.Proc.KillGroup(pgid, sig) })
	return nil
}

// The keeper ends only once what it killed is gone: the next one, or the
// program that takes this one's place, would find it still there.
func TestTheKeepersStopWaitsForWhatItKilled(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarnessWith(t, l, func(c *Config) { c.Procs = slowKill{proc.System(), clock.Real()} })
	h.hello()
	stubborn, deaf := stubbornSpec(l, "a")
	a := h.startAll("1", stubborn)[0]
	eventually(t, "the trap", deaf)
	h.stop()
	h.wasKilled()
	if alive(a) {
		_ = syscall.Kill(-a.PGID, syscall.SIGKILL)
		t.Fatal("the keeper ended before the service it killed")
	}
}

// The report of an ended run says whether the keeper was asked to end it: a
// restart, a changed spec or a stop is asked for; an exit of the service's own
// is not. The next run's report carries no such mark.
func TestTheEndOfARunSaysWhetherItWasAskedFor(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	h.setState("1", []ipc.LaunchSpec{shSpec("a", sleepy)}, nil)
	h.waitState("a", ipc.StateRunning)
	if r := h.request(ipc.Message{Type: ipc.TypeRestart, ID: "2", Service: ipc.Folder("a")}); !r.OK {
		t.Fatalf("restart refused: %s", r.Error)
	}
	if got := h.waitState("a", ipc.StateExited); !got.Asked {
		t.Fatal("the end of a restarted run is not marked as asked for")
	}
	if got := h.waitState("a", ipc.StateRunning); got.Asked {
		t.Fatal("the new run's report is marked as asked for")
	}
	h.setState("3", []ipc.LaunchSpec{shSpec("a", sleepy+" ")}, nil)
	if got := h.waitState("a", ipc.StateExited); !got.Asked {
		t.Fatal("the end of a run replaced for a changed spec is not marked as asked for")
	}
	h.waitState("a", ipc.StateRunning)
	h.setState("4", []ipc.LaunchSpec{shSpec("b", "exit 3")}, nil)
	if got := h.waitState("b", ipc.StateExited); got.Asked {
		t.Fatal("a run that ended by itself is marked as asked for")
	}
}

// A restart that arrives while the service is already stopping interrupts it
// no second time: Claude Code takes one interrupt as the graceful stop, and the
// stop grace already runs. The service is started again once it has exited.
func TestARestartDuringAStopInterruptsTheServiceOnce(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	file, ints, beats := l.Home+"/launches", l.Home+"/interrupts", l.Home+"/beats"
	gate := l.Home + "/may-exit"
	h := startHarness(t, l)
	h.hello()
	// Each interrupt is counted and the script goes on until the gate file
	// exists; a beat after every pause shows the shell has run any trap due.
	sp := shSpec("a", "trap 'echo i >> "+ints+"' INT; echo v >> "+file+"; while [ ! -f "+gate+" ] && kill -0 $PPID 2>/dev/null; do sleep 0.01; echo b >> "+beats+"; done; rm -f "+gate+"; exit 0")
	h.setState("1", []ipc.LaunchSpec{sp}, nil)
	first := h.waitState("a", ipc.StateRunning)
	waitLaunches(t, file, 1)
	if r := h.request(ipc.Message{Type: ipc.TypeRestart, ID: "2", Service: ipc.Folder("a")}); !r.OK {
		t.Fatal(r.Error)
	}
	eventually(t, "the first interrupt", func() bool { return len(readLaunches(t, ints)) >= 1 })
	if r := h.request(ipc.Message{Type: ipc.TypeRestart, ID: "3", Service: ipc.Folder("a")}); !r.OK {
		t.Fatal(r.Error)
	}
	// The output request is handled after the restart, in order.
	h.request(ipc.Message{Type: ipc.TypeGetOutput, ID: "o", Service: ipc.Folder("a")})
	n := len(readLaunches(t, beats))
	eventually(t, "two more beats", func() bool { return len(readLaunches(t, beats)) >= n+2 })
	if got := len(readLaunches(t, ints)); got != 1 {
		t.Fatalf("the stopping service was interrupted %d times, want once", got)
	}
	_ = os.WriteFile(gate, nil, 0o600)
	next := h.waitState("a", ipc.StateRunning)
	if next.PID == first.PID {
		t.Fatal("same service reported again")
	}
	waitLaunches(t, file, 2)
	if got := len(readLaunches(t, file)); got != 2 {
		t.Fatalf("%d launches, want 2", got)
	}
}

// A warden that says it is ending by its own request (a restart of
// everything) is started again at once, whatever crashes came before: no
// back-off wait, no failure, and the end does not count toward the back-off.
//
//gate:slow runs a real warden relay through several starts
func TestWardenThatAskedToEndStartsAgainAtOnceAndIsNotCounted(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	// One quick crash: the next start would wait 10 s.
	h.endWarden()
	h.keeperHello()
	h.sayHello("warden", "test")
	if r := h.request(ipc.Message{Type: ipc.TypeWardenEnding, ID: "e"}); !r.OK {
		t.Fatalf("warden_ending refused: %s", r.Error)
	}
	h.endWarden()
	h.keeperHello() // no clock advance: the start did not wait
	h.sayHello("warden", "test")
	if log := h.logText(); strings.Contains(log, "warden.restart") || strings.Contains(log, "failed") {
		t.Fatalf("an asked end is no failure and has no back-off; log:\n%s", log)
	}
}

// A folder and an extension of one name are two services: what is asked for one,
// a stop, a hold, being turned off or its output, never reaches the other.
//
//gate:slow starts and stops real services
func TestAFolderAndAnExtensionOfOneNameAreTwoServices(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	folder, ext := shSpec("notes", "echo the folder; "+sleepy), shSpec("", "echo the extension; "+sleepy)
	ext.Service = ipc.Extension("notes")
	ext = ext.WithID()
	both := []ipc.LaunchSpec{folder, ext}
	ran := h.startAll("1", both...)
	if ran[0].PID == ran[1].PID || folder.SpecID == ext.SpecID {
		t.Fatalf("they run as %+v", ran)
	}
	eventually(t, "both outputs", func() bool {
		a, b := h.request(ipc.Message{Type: ipc.TypeGetOutput, ID: "o1", Service: folder.Service}), h.request(ipc.Message{Type: ipc.TypeGetOutput, ID: "o2", Service: ext.Service})
		return a.Service == folder.Service && string(a.Stdout) == "the folder\n" && b.Service == ext.Service && string(b.Stdout) == "the extension\n"
	})
	st := readState(t, l)
	if st.Services[folder.Service].PID != ran[0].PID || st.Services[ext.Service].PID != ran[1].PID {
		t.Errorf("the state names the processes %+v", st.Services)
	}

	h.request(ipc.Message{Type: ipc.TypeStop, ID: "2", Service: ext.Service, Mode: ipc.StopNow})
	h.waitStateOf(ext.Service, ipc.StateStopped)
	mustAlive(t, "the extension's stop", ran[0])

	h.request(ipc.Message{Type: ipc.TypeSetState, ID: "3", Specs: both, Holds: []ipc.Hold{{Service: ext.Service, Module: "m", Reason: "r"}}})
	h.waitStateOf(ext.Service, ipc.StateHeld)
	h.request(ipc.Message{Type: ipc.TypeRestart, ID: "4", Service: folder.Service, Mode: ipc.StopNow})
	h.waitState("notes", ipc.StateExited)
	again := h.waitState("notes", ipc.StateRunning)

	h.request(ipc.Message{Type: ipc.TypeSetState, ID: "5", Specs: both, Disabled: []ipc.Service{folder.Service}})
	h.waitState("notes", ipc.StateStopped)
	if alive(again) {
		t.Error("the folder turned off runs on")
	}
	mustAlive(t, "the folder turned off", h.waitStateOf(ext.Service, ipc.StateRunning))
	if r := h.request(ipc.Message{Type: ipc.TypeStart, ID: "6", Service: ipc.Service{Kind: "run", Name: "notes"}}); r.Code != ipc.CodeUnknownService {
		t.Errorf("a service of another kind: %+v", r)
	}
}
