package fakeclaude

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
)

func TestMain(m *testing.M) {
	RunIfAsked()
	dir, err := os.MkdirTemp("", "nbfake-hook")
	if err != nil {
		panic(err)
	}
	hookFile = filepath.Join(dir, "hook.sh")
	if err := os.WriteFile(hookFile, []byte(hookScript), 0o700); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func waitFor(t *testing.T, path string) []byte {
	t.Helper()
	deadline := clock.Real().Now().Add(10 * time.Second)
	for clock.Real().Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			return b
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
	return nil
}

// waitForAll reads path until it holds every one of want, since a file can
// exist before the lines it is to hold are written; it fails with what the
// file held when the wait ended.
func waitForAll(t *testing.T, path string, want ...string) string {
	t.Helper()
	var got string
	deadline := clock.Real().Now().Add(10 * time.Second)
	for clock.Real().Now().Before(deadline) {
		b, _ := os.ReadFile(path)
		got = string(b)
		missing := false
		for _, w := range want {
			if !strings.Contains(got, w) {
				missing = true
				break
			}
		}
		if !missing {
			return got
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
	}
	t.Fatalf("%s never held %q; it holds: %s", path, want, got)
	return ""
}

func TestAServiceStartsASessionThatRunsItsCommandForEachRequest(t *testing.T) {
	dir := t.TempDir()
	exe, env := Setup(t, Control{Service: Service{Register: true, Session: &Session{
		Dir: dir, Command: []string{"/bin/sh", "-c", "echo \"$MARK $(cat) $PPID\""}, Env: []string{"MARK=m"}}}})
	cmd := exec.Command(exe, "remote-control", "--name", "box")
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	}()
	mine := filepath.Join(dir, strconv.Itoa(cmd.Process.Pid))
	var session int
	for _, name := range []string{"a", "b"} {
		for i := 0; ; i++ {
			if _, err := os.Stat(mine); err == nil || i > 500 {
				break
			}
			_ = clock.Sleep(context.Background(), clock.Real(), 10*time.Millisecond)
		}
		if err := writeRequest(filepath.Join(mine, name+".in"), []byte("hello "+name)); err != nil {
			t.Fatal(err)
		}
		out := strings.Fields(string(waitFor(t, filepath.Join(mine, name+".out"))))
		if len(out) != 4 || out[0] != "m" || out[1] != "hello" || out[2] != name {
			t.Fatalf("the command's answer %q", out)
		}
		pid, _ := strconv.Atoi(out[3])
		if session != 0 && pid != session {
			t.Fatalf("the second request ran under process %d, the first under %d: one session answers both", pid, session)
		}
		session = pid
	}
	if session == cmd.Process.Pid || session == 0 {
		t.Fatalf("the command's parent is %d; want the session child, not the service %d", session, cmd.Process.Pid)
	}
	if ppid, err := parentOf(session); err != nil || ppid != cmd.Process.Pid {
		t.Fatalf("the session's parent is %d (%v), want the service %d", ppid, err, cmd.Process.Pid)
	}
}

func parentOf(pid int) (int, error) {
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(out)))
}

// A service with session ids starts its session as a pre-created
// one with an id of its own; the next service of the same folder resumes it,
// the backend refuses it, and the lines a real service and session then
// write are in their debug logs.
func TestALaterServiceResumesTheEarlierSessionAndTheBackendRefusesIt(t *testing.T) {
	dir, logs, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	exe, env := Setup(t, Control{Service: Service{Register: true, Session: &Session{
		Dir: dir, Command: []string{"/bin/sh", "-c", "cat"}, IDs: true, RefuseEarlier: true}}})
	debug := filepath.Join(logs, "debug.log")
	run := func() (pid int, stop func()) {
		cmd := exec.Command(exe, "remote-control", "--name", "box", "--debug-file", debug)
		cmd.Env, cmd.Dir = env, cwd
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd.Process.Pid, func() {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
	}
	pid, stop := run()
	first := strings.TrimSpace(string(waitFor(t, filepath.Join(dir, strconv.Itoa(pid), "session-id"))))
	if !strings.HasPrefix(first, "cse_") {
		t.Fatalf("the session's id %q", first)
	}
	stop()
	pid, stop = run()
	defer stop()
	second := strings.TrimSpace(string(waitFor(t, filepath.Join(dir, strconv.Itoa(pid), "session-id"))))
	if second == first {
		t.Fatal("the later service's session has the earlier one's id")
	}
	waitForAll(t, filepath.Join(logs, "debug-"+first+".log"),
		"[ERROR] CCRClient: Epoch mismatch (409, reason=session_not_active), shutting down")
	service := waitForAll(t, debug, "workId="+first+" exited status=failed",
		"[ERROR] Bridge session failed: Process exited with error")
	if strings.Contains(service, "workId="+second) {
		t.Fatal("the service refused its own new session")
	}
}

// A session child whose service is gone ends by itself, so a service that
// ended while it started its child, or was ended alone, leaves no process
// running after its test.
func TestASessionEndsWhenItsServiceIsGone(t *testing.T) {
	dir := t.TempDir()
	exe, env := Setup(t, Control{Service: Service{Register: true, Session: &Session{
		Dir: dir, Command: []string{"/bin/sh", "-c", "echo $PPID"}}}})
	cmd := exec.Command(exe, "remote-control", "--name", "box")
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	}()
	mine := filepath.Join(dir, strconv.Itoa(cmd.Process.Pid))
	for i := 0; i < 500; i++ {
		if _, err := os.Stat(mine); err == nil {
			break
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 10*time.Millisecond)
	}
	if err := writeRequest(filepath.Join(mine, "a.in"), nil); err != nil {
		t.Fatal(err)
	}
	session, err := strconv.Atoi(strings.TrimSpace(string(waitFor(t, filepath.Join(mine, "a.out")))))
	if err != nil || session == 0 {
		t.Fatalf("the session's pid: %v", err)
	}
	// The service alone ends, as a SIGKILL that missed its child leaves it.
	_ = syscall.Kill(cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Wait()
	deadline := clock.Real().Now().Add(5 * time.Second)
	for syscall.Kill(session, 0) == nil {
		if !clock.Real().Now().Before(deadline) {
			_ = syscall.Kill(session, syscall.SIGKILL)
			t.Fatalf("the session %d still runs after its service ended", session)
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
	}
}

// writeRequest puts a request where a session reads it: written aside and
// renamed, so the session never takes it while it is still empty.
func writeRequest(path string, data []byte) error {
	part := strings.TrimSuffix(path, ".in") + ".part"
	if err := os.WriteFile(part, data, 0o600); err != nil {
		return err
	}
	return os.Rename(part, path)
}

// A test binary that lost the mark on its way must not run its tests, which
// would start it again.
func TestAStandInWithoutItsMarkRunsNoTests(t *testing.T) {
	t.Parallel()
	const second = "FAKECLAUDE_TEST_SECOND" // ends it here if the tests do run
	if os.Getenv(second) != "" {
		t.Fatal("the tests ran again")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "auth", "status", "--json")
	cmd.Env = []string{"HOME=" + t.TempDir(), second + "=1"}
	out, err := cmd.CombinedOutput()
	var ended *exec.ExitError
	if !errors.As(err, &ended) || ended.ExitCode() != 2 || !strings.Contains(string(out), "without "+EnvRun) {
		t.Errorf("%v\n%s", err, out)
	}
}
