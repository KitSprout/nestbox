package fakeclaude

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"nestbox/internal/proc"
)

// A control file names the test that wrote it.
func TestAControlFileNamesTheProcessOfItsTest(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(Control{Version: "1.2.3"})
	if err != nil {
		t.Fatal(err)
	}
	var c Control
	if err := json.Unmarshal(b, &c); err != nil || c.Version != "1.2.3" || c.Test == nil || c.Test.PID != os.Getpid() {
		t.Fatalf("read back: %+v (%v) from %s", c, err, b)
	}
}

// What the stand-in runs ends once the process of its test is gone, however that
// ended: a service, its session and one of claude --bg.
func TestWhatTheStandInRunsEndsWithItsTest(t *testing.T) {
	t.Parallel()
	test := exec.Command("/bin/sleep", "60")
	if err := test.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = test.Process.Kill() })
	info, err := proc.System().Get(test.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	s := newLineSession(t)
	c := s.session(Session{Outlive: true})
	c.IDs = true
	s.setUp(Control{Background: &c, Service: Service{Register: true, Session: &c},
		Test: &TestProcess{PID: info.PID, Started: info.Start, Run: info.Run}})
	t.Cleanup(func() { endBackground(t, c.Dir) })
	service, stop := startService(t, s.exe, s.env, s.cwd, t.TempDir())
	t.Cleanup(stop)
	waitFor(t, filepath.Join(c.Dir, strconv.Itoa(service.Process.Pid), "session-id"))
	out, err := s.run("--bg", "hello")
	if err != nil {
		t.Fatalf("claude --bg: %v %s", err, out)
	}
	background := pidOf(filepath.Join(c.Dir, "bg", strings.TrimSpace(out)))
	if !within(10*time.Second, func() bool {
		r, _ := filepath.Glob(filepath.Join(s.home, ".claude", "sessions", "*.json"))
		return len(r) == 2
	}) {
		t.Fatal("the sessions keep no records")
	}
	runs := func(pid int) bool { // one that ended and that nobody has waited for yet does not
		i, err := proc.System().Get(pid)
		return err == nil && !i.Ended
	}
	pids := []int{background, service.Process.Pid}
	records, _ := filepath.Glob(filepath.Join(s.home, ".claude", "sessions", "*.json"))
	for _, r := range records {
		pid, _ := strconv.Atoi(strings.TrimSuffix(filepath.Base(r), ".json"))
		pids = append(pids, pid)
	}
	for _, pid := range pids {
		if !runs(pid) {
			t.Fatalf("%d does not run while its test does", pid)
		}
	}
	_ = test.Process.Kill()
	_ = test.Wait()
	for _, pid := range pids {
		if !within(10*time.Second, func() bool { return !runs(pid) }) {
			t.Errorf("%d goes on without its test", pid)
		}
	}
}
