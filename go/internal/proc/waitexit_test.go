package proc

import (
	"os/exec"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
)

// patience fires long after a real process has done what it is waited for: only
// a test that would never finish reaches it.
func patience(t *testing.T) <-chan time.Time {
	t.Helper()
	tm := clock.Real().NewTimer(2 * time.Minute)
	t.Cleanup(func() { tm.Stop() })
	return tm.C()
}

// eventually looks again and again, a moment apart, until ok holds.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	late, tick := patience(t), clock.Real().NewTicker(2*time.Millisecond)
	defer tick.Stop()
	for !ok() {
		select {
		case <-tick.C():
		case <-late:
			t.Fatalf("%s did not happen", what)
		}
	}
}

// untilEnded returns once the process pid, not reaped yet, has ended.
func untilEnded(t *testing.T, pid int) {
	t.Helper()
	eventually(t, "the end of the process", func() bool {
		i, err := System().Get(pid)
		return err == nil && i.Ended
	})
}

// WaitExited returns once a child has ended without reaping it: until its
// parent reaps it, its pid, and so its process group's id, cannot be given to
// another process, so signalling the group is safe.
func TestWaitExitedDoesNotReap(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 3")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- WaitExited(cmd.Process.Pid) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-patience(t):
		t.Fatal("WaitExited did not return for a child that exited")
	}
	if err := syscall.Kill(cmd.Process.Pid, 0); err != nil {
		t.Fatalf("the child was reaped by WaitExited (kill 0: %v)", err)
	}
	err := cmd.Wait()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 3 {
		t.Fatalf("exit status after WaitExited: %v, want exit 3", err)
	}
}

// A child that already ended (a zombie) before WaitExited is asked counts as
// ended at once.
func TestWaitExitedOnAZombie(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	untilEnded(t, cmd.Process.Pid) // it has exited and is not reaped
	done := make(chan error, 1)
	go func() { done <- WaitExited(cmd.Process.Pid) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-patience(t):
		t.Fatal("WaitExited did not return for a zombie")
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
