package plugin

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
)

// runner is a shell script every test executable is a link to: it runs the
// body file beside the link it was started through. The first start of a
// newly written program is slow on some systems (a first-launch check that
// grows with the load), so the programs of the tests are not newly written:
// one script is written and started once, before the tests.
var runnerPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "nbplugin")
	if err != nil {
		panic(err)
	}
	runnerPath = filepath.Join(dir, "runner")
	script := "#!/bin/sh\nexec /bin/sh \"$(dirname \"$0\")/body\" \"$@\"\n"
	if err := os.WriteFile(runnerPath, []byte(script), 0o755); err != nil {
		panic(err)
	}
	_ = exec.Command(runnerPath).Run() // the first start
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// pluginWith writes the plugin of an executable that runs the shell script
// body, in a folder whose name has a space, as a macOS path may.
func pluginWith(t *testing.T, body string) (dir string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "with space")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "nestbox")
	if err := os.Symlink(runnerPath, exe); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "body"), []byte(body+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(root, "plugin")
	if err := Write(dir, exe, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	return dir
}

const answer = `echo '{"ok":true,"pv":1}'`

func TestTheSelfTestPassesWhenTheHookProgramAnswers(t *testing.T) {
	t.Parallel()
	// The script checks that it is run as the hook line runs it: argument
	// 1 is "hook", argument 2 the self-test's event.
	dir := pluginWith(t, `[ "$1 $2" = "hook SelfTest" ] || exit 9`+"\n"+answer)
	if err := selfTest(t.Context(), clock.Real(), nil, dir, 5*time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestTheSelfTestFailsOnAnExitStatusAnAnswerThatIsNotTheSelfTestsAndAMissingProgram(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ body, want string }{
		"exit 2 becomes status 1": {"echo broken >&2; exit 2", "exit status 1: broken"},
		"a crash":                 {"kill -SEGV $$", "exit status 1"},
		"another answer":          {`echo '{"ok":false}'`, "answer is not the self-test's"},
		"no answer":               {"true", "answer is not the self-test's"},
		"not JSON":                {"echo hello", `"hello"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := pluginWith(t, c.body)
			err := selfTest(t.Context(), clock.Real(), nil, dir, 5*time.Second)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v, want %q", err, c.want)
			}
		})
	}
	t.Run("missing executable", func(t *testing.T) {
		t.Parallel()
		dir := pluginWith(t, answer)
		if err := os.Remove(filepath.Join(dir, "..", "nestbox")); err != nil {
			t.Fatal(err)
		}
		if err := selfTest(t.Context(), clock.Real(), nil, dir, 5*time.Second); err == nil || !strings.Contains(err.Error(), "exit status 1: ") {
			t.Fatalf("%v", err)
		}
	})
}

func TestTheSelfTestFailsWhenTheHooksFileIsMissingOrNotTheShellLine(t *testing.T) {
	t.Parallel()
	dir := pluginWith(t, answer)
	hooks := filepath.Join(dir, "hooks", "hooks.json")
	if err := os.WriteFile(hooks, []byte(`{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"/bin/echo","args":["x"]}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := selfTest(t.Context(), clock.Real(), nil, dir, time.Second); err == nil || !strings.Contains(err.Error(), "not the shell line") {
		t.Fatalf("%v", err)
	}
	if err := os.Remove(hooks); err != nil {
		t.Fatal(err)
	}
	if err := selfTest(t.Context(), clock.Real(), nil, dir, time.Second); err == nil || !strings.Contains(err.Error(), "hooks file") {
		t.Fatalf("%v", err)
	}
}

func TestTheSelfTestIsHeldToTheLimitAndKillsWhatTheHookStarted(t *testing.T) {
	t.Parallel()
	// The hook starts a child and tells its pid, which is also how the test
	// knows the hook is running before time passes.
	path, next := said(t)
	dir := pluginWith(t, "sleep 30 & echo $! >'"+path+"'\nwait")
	clk := clocktest.New(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	res := make(chan error, 1)
	go func() { res <- selfTest(t.Context(), clk, nil, dir, api.HookTimeout) }()
	pid := next(res)
	killed(t, pid)
	clk.BlockUntil(1) // the timer of the limit is made once the program runs
	clk.Advance(api.HookTimeout - time.Second)
	select {
	case err := <-res:
		t.Fatalf("ended before the limit: %v", err)
	default:
	}
	clk.Advance(time.Second)
	if err := <-res; err == nil || !strings.Contains(err.Error(), "time limit") {
		t.Fatalf("%v", err)
	}
	if alive(pid) {
		t.Fatal("what the hook started is still running")
	}
}

func TestASelfTestStoppedByItsCallerIsNoResult(t *testing.T) {
	t.Parallel()
	dir := pluginWith(t, "sleep 30")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := selfTest(ctx, clock.Real(), nil, dir, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}

// said is a named pipe a line of a test tells its test something through: next
// gives the line it wrote, once there is one, and fails the test when the run,
// whose result comes on ended, is over before, as one that could not start a
// program. The pipe is open for both ways from the start. A test that opened it
// for reading alone could wait for ever: a signal, as at the end of any child,
// interrupts the opening, and what was written before it is tried again is gone.
func said(t *testing.T) (path string, next func(ended <-chan error) string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "said")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return path, func(ended <-chan error) string {
		t.Helper()
		line := make(chan string, 1)
		go func() {
			s, _ := bufio.NewReader(f).ReadString('\n')
			line <- strings.TrimSpace(s)
		}()
		select {
		case s := <-line:
			return s
		case err := <-ended:
			_, _ = f.WriteString("\n") // lets the reader go
			t.Fatalf("the run ended before it said anything: %v", err)
			return ""
		}
	}
}

// killed ends the process pid, which a line left running, with the test.
func killed(t *testing.T, pid string) {
	t.Helper()
	n, err := strconv.Atoi(pid)
	if err != nil || n <= 1 {
		t.Fatalf("no process id: %q", pid)
	}
	t.Cleanup(func() {
		if alive(pid) {
			_ = syscall.Kill(n, syscall.SIGKILL)
		}
	})
}

func shell(body string) []string { return []string{"/bin/sh", "-c", body} }

func TestALineRunsAsClaudeCodeRunsAHook(t *testing.T) {
	t.Parallel()
	out, err := runSession(t.Context(), clock.Real(), nil,
		shell(`pwd; [ "$(ps -o pgid= -p $$ | tr -d ' ')" = $$ ] && echo leads; cat; echo end`), time.Minute)
	if f := strings.Fields(string(out)); err != nil || !slices.Equal(f, []string{"/", "leads", "end"}) {
		t.Errorf("%q, %v", out, err)
	}
}

func TestASelfTestStoppedWhileItRunsKillsWhatItStarted(t *testing.T) {
	t.Parallel()
	path, next := said(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	res := make(chan error, 1)
	go func() {
		_, err := runSession(ctx, clock.Real(), nil, shell("sleep 60 & echo $$ $! >'"+path+"'; wait"), time.Minute)
		res <- err
	}()
	line, pid, _ := strings.Cut(next(res), " ")
	killed(t, pid)
	leader, err := strconv.Atoi(line)
	if err != nil {
		t.Fatal(err)
	}
	if sid, err := unix.Getsid(leader); err != nil || sid != leader {
		t.Errorf("the line %d is in the session %d, %v", leader, sid, err)
	}
	cancel()
	if err := <-res; !errors.Is(err, context.Canceled) || err.Error() != "stopped before it ended: context canceled" {
		t.Errorf("%v", err)
	}
	if alive(pid) {
		t.Error("what the line started is still running")
	}
}

// The deadline of a caller is told as the limit is, before the start too.
func TestACallerWhoseTimeIsOverIsToldAsTheLimit(t *testing.T) {
	t.Parallel()
	clk := clocktest.New(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	ctx, cancel := clock.WithTimeout(t.Context(), clk, time.Second)
	defer cancel()
	path, next := said(t)
	res := make(chan error, 1)
	go func() {
		_, err := runSession(ctx, clk, nil, shell("echo runs >'"+path+"'; sleep 60"), time.Minute)
		res <- err
	}()
	next(res)
	clk.Advance(time.Second)
	const want = "no answer within the time limit (1m0s)"
	if err := <-res; err == nil || err.Error() != want {
		t.Errorf("while it runs: %v", err)
	}
	if _, err := runSession(ctx, clk, nil, shell("exit 0"), time.Minute); err == nil || err.Error() != want {
		t.Errorf("before the start: %v", err)
	}
}

func TestWhatALineLeavesRunningGoesOn(t *testing.T) {
	t.Parallel()
	out, err := runSession(t.Context(), clock.Real(), nil, shell("sleep 60 >/dev/null 2>&1 & echo $!"), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimSpace(string(out))
	killed(t, pid)
	if !alive(pid) {
		t.Error("it was ended")
	}
}

// An output that something left running holds open is a failure, unless the line
// failed by itself.
//
//gate:slow it waits out the time for which that output is read
func TestALineWhoseOutputStaysOpenFails(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ end, want string }{
		"ended well": {"exit 0", exec.ErrWaitDelay.Error()},
		"failed":     {"echo why >&2; exit 3", "exit status 3: why"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "pid")
			out, err := runSession(t.Context(), clock.Real(), nil, shell("sleep 60 & echo $! >'"+path+"'; "+c.end), time.Minute)
			if err == nil || err.Error() != c.want || out != nil {
				t.Errorf("%q, %v", out, err)
			}
			pid, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			killed(t, strings.TrimSpace(string(pid)))
		})
	}
}

func TestOfALongOutputTheBeginningIsKept(t *testing.T) {
	t.Parallel()
	out, err := runSession(t.Context(), clock.Real(), nil, shell("echo begin; head -c 200000 /dev/zero"), time.Minute)
	if err != nil || len(out) != outputKept || !strings.HasPrefix(string(out), "begin\n") {
		t.Errorf("%d bytes, %v", len(out), err)
	}
}

// alive reports whether the process is running: a zombie is not.
func alive(pid string) bool {
	out, err := exec.Command("ps", "-o", "stat=", "-p", pid).Output()
	st := strings.TrimSpace(string(out))
	return err == nil && st != "" && !strings.HasPrefix(st, "Z")
}
