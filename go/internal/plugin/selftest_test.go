package plugin

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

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
	if err := selfTest(t.Context(), clock.Real(), dir, 5*time.Second); err != nil {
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
			err := selfTest(t.Context(), clock.Real(), dir, 5*time.Second)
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
		if err := selfTest(t.Context(), clock.Real(), dir, 5*time.Second); err == nil || !strings.Contains(err.Error(), "exit status 1: ") {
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
	if err := selfTest(t.Context(), clock.Real(), dir, time.Second); err == nil || !strings.Contains(err.Error(), "not the shell line") {
		t.Fatalf("%v", err)
	}
	if err := os.Remove(hooks); err != nil {
		t.Fatal(err)
	}
	if err := selfTest(t.Context(), clock.Real(), dir, time.Second); err == nil || !strings.Contains(err.Error(), "hooks file") {
		t.Fatalf("%v", err)
	}
}

func TestTheSelfTestIsHeldToTheLimitAndKillsWhatTheHookStarted(t *testing.T) {
	t.Parallel()
	// The hook starts a child and tells its pid through a named pipe, which
	// is also how the test knows the hook is running before time passes.
	fifo := filepath.Join(t.TempDir(), "ready")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := pluginWith(t, `sleep 30 & echo $! > `+fifo+"\nwait")
	clk := clocktest.New(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	res := make(chan error, 1)
	go func() { res <- selfTest(t.Context(), clk, dir, hookTimeout) }()
	pid, err := os.ReadFile(fifo)
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(hookTimeout - time.Second)
	select {
	case err := <-res:
		t.Fatalf("ended before the limit: %v", err)
	default:
	}
	clk.Advance(time.Second)
	if err := <-res; err == nil || !strings.Contains(err.Error(), "time limit") {
		t.Fatalf("%v", err)
	}
	if alive(strings.TrimSpace(string(pid))) {
		t.Fatal("what the hook started is still running")
	}
}

func TestASelfTestStoppedByItsCallerIsNoResult(t *testing.T) {
	t.Parallel()
	dir := pluginWith(t, "sleep 30")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := selfTest(ctx, clock.Real(), dir, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}

// alive reports whether the process is running: a zombie is not.
func alive(pid string) bool {
	out, err := exec.Command("ps", "-o", "stat=", "-p", pid).Output()
	st := strings.TrimSpace(string(out))
	return err == nil && st != "" && !strings.HasPrefix(st, "Z")
}
