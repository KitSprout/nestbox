package fakeclaude

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// A session of claude --bg runs in the folder in which it was opened, and ends when
// its supervisor does.
func TestABackgroundSessionRunsInItsFolderAndEndsWithItsSupervisor(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{}, "--remote-control", "--name", "a title", "hello")
	if cwd, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(s.pid), "cwd")); err == nil {
		if want, _ := filepath.EvalSymlinks(s.cwd); cwd != want {
			t.Errorf("the session runs in %s, not in %s", cwd, want)
		}
	}
	supervisor := s.pid
	for range len(heldBy) - 1 {
		p, err := parentOf(supervisor)
		if err != nil {
			t.Fatal(err)
		}
		supervisor = p
	}
	if err := syscall.Kill(supervisor, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if !within(10*time.Second, func() bool { return !alive(s.pid) }) {
		t.Error("the session goes on without its supervisor")
	}
}
