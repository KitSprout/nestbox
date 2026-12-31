package keeper

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
)

// quietKeeper is a keeper that a test calls itself, without its loop; its own
// executable is not there; what a state file names as its warden is started as
// the relay, as by any keeper of these tests, and finds no test listening.
func quietKeeper(l layout.Layout) (*keeper, *clocktest.Fake) {
	clk := clocktest.New(time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC))
	return newKeeper(Config{Layout: l, Clock: clk, Version: harnessVersion, WardenExe: filepath.Join(l.Home, "no such nestbox"),
		WardenArgs: []string{relayArg}, WardenEnv: []string{"NESTBOX_HELPER_RELAY=" + filepath.Join(l.Home, "nobody"), "PATH=/usr/bin:/bin"}}), clk
}

// What the last run left is known by its pid and the name of its start, which
// stays the same when the host's clock is set; by the start time only where the
// file has no name for it.
func TestALeftoverIsKnownByItsStart(t *testing.T) {
	t.Parallel()
	const off = -5 * time.Second
	for name, tc := range map[string]struct {
		change func(*statefile.ProcRef)
		older  bool // the state is in the file of the first form
		ended  bool
		silent bool // the system names no start now
	}{
		"the clock was set":                    {change: func(r *statefile.ProcRef) { r.Start = r.Start.Add(off) }, ended: true},
		"the clock was set, an older file":     {change: func(r *statefile.ProcRef) { r.Start = r.Start.Add(off) }, older: true, ended: true},
		"another process with its pid":         {change: func(r *statefile.ProcRef) { r.Run = "another start" }},
		"no name, the same time":               {change: func(r *statefile.ProcRef) { r.Run = "" }, older: true, ended: true},
		"no name, another time, an older file": {change: func(r *statefile.ProcRef) { r.Run, r.Start = "", r.Start.Add(off) }, older: true},
		"no name now, the same time":           {change: func(*statefile.ProcRef) {}, silent: true, ended: true},
		"no name now, another time":            {change: func(r *statefile.ProcRef) { r.Start = r.Start.Add(off) }, silent: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLayout(t)
			info := detached(t)
			if info.Run == "" {
				t.Fatal("no name for the start of a process of this test")
			}
			ref := statefile.ProcRef{PID: info.PID, PGID: info.PGID, Start: info.Start, Run: info.Run}
			tc.change(&ref)
			st := statefile.State{Services: map[ipc.Service]statefile.ProcRef{ipc.Folder("a"): ref}}
			if tc.older {
				b, err := json.Marshal(statefile.OlderFile{Schema: 1, Services: map[string]statefile.ProcRef{"a": ref}})
				if err == nil {
					err = putFile(l.KeeperState(), string(b))
				}
				if err != nil {
					t.Fatal(err)
				}
			} else {
				writeState(t, l, st)
			}
			k, _ := quietKeeper(l)
			if tc.silent {
				k.cfg.Procs = movedStarts{Proc: sysProcs, pid: info.PID, unnamed: true}
				k.procs = k.cfg.Procs
			}
			k.open(nil)
			if gone := !stillRuns(info.PID, info.Start, info.Run); gone != tc.ended {
				t.Errorf("the process was ended: %v, want %v", gone, tc.ended)
			}
			if got := readState(t, l).Services[ipc.Folder("a")]; got.Run != ref.Run {
				t.Errorf("the keeper's file names the start %q, want %q", got.Run, ref.Run)
			}
		})
	}
}

// movedStarts is the process table with the start time of pid told by apart
// from the true one, as Linux does after the host's clock was set.
type movedStarts struct {
	proc.Proc
	pid int
	by  time.Duration
	// unnamed leaves out the name of its start.
	unnamed bool
}

func (m movedStarts) Get(pid int) (proc.Info, error) {
	i, err := m.Proc.Get(pid)
	if err == nil && pid == m.pid {
		i.Start = i.Start.Add(m.by)
		if m.unnamed {
			i.Run = ""
		}
	}
	return i, err
}

// countedGets is the process table that counts how often it is asked.
type countedGets struct {
	proc.Proc
	n int
}

func (c *countedGets) Get(pid int) (proc.Info, error) { c.n++; return c.Proc.Get(pid) }

// The wait for a process to be gone knows it by the name of its start too.
func TestTheWaitForAProcessKnowsItByTheNameOfItsStart(t *testing.T) {
	t.Parallel()
	p := detached(t)
	for run, waits := range map[string]bool{p.Run: true, p.Run + "0": false} {
		procs := &countedGets{Proc: movedStarts{Proc: sysProcs, pid: p.PID, by: 3 * time.Second}}
		k := newKeeper(Config{Layout: newLayout(t), Procs: procs})
		limit := 5 * osPoll
		if waits {
			limit = 50 * osPoll // a busy computer takes more than a few of them for one look
		}
		k.waitPidGone(statefile.ProcRef{PID: p.PID, PGID: p.PGID, Start: p.Start, Run: run}, limit)
		if (procs.n > 1) != waits {
			t.Errorf("recorded as %q, runs as %q: asked %d times, want a wait %v", run, p.Run, procs.n, waits)
		}
	}
}

// A warden that cannot be started at all is tried again by the restart delays,
// also long after the last one that ran.
func TestAWardenThatCannotBeStartedIsTriedByTheDelays(t *testing.T) {
	t.Parallel()
	k, clk := quietKeeper(newLayout(t))
	for _, ran := range []time.Time{{}, clk.Now().Add(-time.Hour)} {
		k.wardenStart, k.wardenTimer = ran, nil
		k.startWarden()
		if k.wardenTimer == nil {
			t.Fatal("no next try is waiting")
		}
		if next, _ := clk.Next(); next.Sub(clk.Now()) != 10*time.Second {
			t.Errorf("the next try comes after %s", next.Sub(clk.Now()))
		}
		k.wardenTimer.Stop()
	}
}

// A keeper that is killed right after it has started a service has written neither its state
// file nor told anybody: nobody has taken the word of the start here. The next one ends that
// service with its group all the same, so that none runs beside its own.
func TestAServiceStartedJustBeforeTheKeeperWasKilledIsEnded(t *testing.T) {
	t.Parallel()
	for name, tty := range map[string]bool{"with pipes": false, "at a terminal": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l, sp := newLayout(t), shSpec("a", sleepy)
			sp.TTY = tty
			killed, _ := quietKeeper(l)
			killed.applyDesired(statefile.Desired{Specs: []ipc.LaunchSpec{sp}})
			var ev ipc.ServiceProc
			for ev.State != ipc.StateRunning {
				ev = <-killed.events
			}
			t.Cleanup(func() { _ = sysProcs.KillGroup(ev.PGID, syscall.SIGKILL) })
			killed.groups.end(func(int) {}) // it starts none any more
			if ps := statefile.ReadProcesses(l.KeeperFile()); len(ps) != 0 {
				t.Fatalf("the state file has it already: %+v", ps)
			}
			h := startHarness(t, l)
			h.hello() // the keeper ends leftovers before it starts the warden
			if stillRuns(ev.PID, ev.Start, ev.Run) {
				t.Errorf("the service goes on; log:\n%s", h.logText())
			}
		})
	}
}

// Killed between the word of a start and the word of its process, a keeper leaves a start
// without a process. The next one looks for that process and ends it, of several at once each,
// and a script's too.
func TestAServiceWhoseStartWasCutOffIsFoundAndEnded(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	script := filepath.Join(l.Home, "run")
	if err := putFile(script, "#!/bin/sh\n"+sleepy); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(script, 0o700); err != nil {
		t.Fatal(err)
	}
	a, b := shSpec("a", sleepy), shSpec("b", "")
	a.Args = append(a.Args, "sh", l.ServiceFiles(a.Service.Kind, a.Service.Name)) // as a folder's names its settings
	c := shSpec("c", sleepy)                                                      // a program that is no script and names nothing of nestbox
	c.Cwd = l.Data
	b.Exe, b.Args, b.Cwd = script, []string{"--quiet"}, l.Data // as an extension's
	cut := statefile.NewStarted(l.KeeperStarted())
	var left []proc.Info
	for _, sp := range []ipc.LaunchSpec{a, b, c} {
		if err := cut.Begin(&sp, realClock.Now()); err != nil {
			t.Fatal(err)
		}
		left = append(left, startOf(t, sp))
	}
	h := startHarness(t, l)
	h.hello()
	for _, p := range left {
		if stillRuns(p.PID, p.Start, p.Run) {
			t.Errorf("%q goes on; log:\n%s", p.Args, h.logText())
		}
	}
	if n := len(h.findRecords("keeper.leftover", attrs("what", "starting"))); n != 3 {
		t.Errorf("%d records of a leftover, want 3; log:\n%s", n, h.logText())
	}
}

// What is not surely the service whose start was cut off is left alone.
func TestAProcessThatIsNotTheOneStartedIsLeftAlone(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]func(st *ipc.LaunchSpec, at *time.Time){
		"another argument":    func(st *ipc.LaunchSpec, _ *time.Time) { st.Args = []string{"-c", sleepy + " "} },
		"one argument less":   func(st *ipc.LaunchSpec, _ *time.Time) { st.Args = st.Args[:1] },
		"another program":     func(st *ipc.LaunchSpec, _ *time.Time) { st.Exe = "/bin/bash" },
		"another folder":      func(st *ipc.LaunchSpec, _ *time.Time) { st.Cwd = filepath.Join(st.Cwd, "run") },
		"another nestbox's":   func(*ipc.LaunchSpec, *time.Time) {},
		"started long before": func(_ *ipc.LaunchSpec, at *time.Time) { *at = at.Add(5 * time.Second) },
		"started long after":  func(_ *ipc.LaunchSpec, at *time.Time) { *at = at.Add(-startSpan - 5*time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l, sp := newLayout(t), shSpec("a", sleepy)
			sp.Cwd = l.Data
			if name == "another nestbox's" {
				sp.Cwd = l.Home
			}
			other, at := sp, realClock.Now()
			p := startOf(t, sp)
			c(&other, &at)
			if err := statefile.NewStarted(l.KeeperStarted()).Begin(&other, at); err != nil {
				t.Fatal(err)
			}
			h := startHarness(t, l)
			h.hello()
			if !stillRuns(p.PID, p.Start, p.Run) {
				t.Errorf("it was ended; log:\n%s", h.logText())
			}
		})
	}
}

// startOf starts sp as a keeper does, in a group of its own, and waits until its command
// line can be read.
func startOf(t *testing.T, sp ipc.LaunchSpec) proc.Info {
	t.Helper()
	cmd := exec.Command(sp.Exe, sp.Args...)
	cmd.Dir, cmd.Env, cmd.SysProcAttr = sp.Cwd, sp.Env, proc.NewGroup(nil)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	t.Cleanup(func() { _ = sysProcs.KillGroup(cmd.Process.Pid, syscall.SIGKILL); <-ended })
	// The keeper tells it by its command line, which can be read a moment after its start.
	var p proc.Info
	eventually(t, "the command line of the program started", func() bool {
		i, err := sysProcs.Get(cmd.Process.Pid)
		p = i
		return err == nil && len(i.Args) > len(sp.Args) && slices.Equal(i.Args[len(i.Args)-len(sp.Args):], sp.Args) // a script's begins with its shell
	})
	return p
}
