package keeper

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// waitExited returns once a child has ended without reaping it: until the
// supervisor reaps it, its pid, and so its process group's id, cannot be
// given to another process, so signalling the group is safe.
func TestWaitExitedDoesNotReap(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 3")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- waitExited(cmd.Process.Pid) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-within(patience):
		t.Fatal("waitExited did not return for a child that exited")
	}
	if err := syscall.Kill(cmd.Process.Pid, 0); err != nil {
		t.Fatalf("the child was reaped by waitExited (kill 0: %v)", err)
	}
	err := cmd.Wait()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 3 {
		t.Fatalf("exit status after waitExited: %v, want exit 3", err)
	}
}

// A child that already ended (a zombie) before waitExited is asked counts as
// ended at once.
func TestWaitExitedOnAZombie(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pause(200 * time.Millisecond) // it has exited and is not reaped
	done := make(chan error, 1)
	go func() { done <- waitExited(cmd.Process.Pid) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-within(patience):
		t.Fatal("waitExited did not return for a zombie")
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
