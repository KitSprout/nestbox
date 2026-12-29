package extension

import (
	"context"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest/progtest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// gitShell runs body with /bin/sh in git's place.
func gitShell(ctx context.Context, body string) (string, error) {
	g := Git{Env: []string{"PATH=/usr/bin:/bin", "MARK=given"}, LookPath: func(string) (string, error) { return "/bin/sh", nil }}
	return g.run(ctx, "-c", body)
}

func TestGitRunsWithoutATerminalAndSaysItsLastLine(t *testing.T) {
	t.Parallel()
	if out, err := gitShell(context.Background(), "echo $MARK $GIT_TERMINAL_PROMPT; cat; echo note >&2"); err != nil || out != "given 0\n" {
		t.Errorf("%q %v", out, err)
	}
	for body, want := range map[string]string{
		"echo one >&2; echo two >&2; exit 3": "two",
		"exit 3":                             "exit status 3",
		"kill -9 $$":                         "signal: killed",
		"echo terminal prompts disabled >&2; exit 1": "the repository does not exist, or reading it needs a login git does not have",
	} {
		if out, err := gitShell(context.Background(), body); err == nil || err.Error() != "git "+body+" failed: "+want || out != "" {
			t.Errorf("%s: %q %v", body, out, err)
		}
	}
}

func TestAFetchThatIsStoppedEndsGitWithWhatItStarted(t *testing.T) {
	t.Parallel()
	path, line := progtest.Fifo(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan error, 1)
	go func() {
		_, err := gitShell(ctx, "trap '' INT TERM; sleep 300 & echo $! > '"+path+"'; echo $$ > '"+path+"'; wait")
		got <- err
	}()
	left, pid := progtest.Child(t, line()), progtest.Child(t, line())
	if sid, err := unix.Getsid(pid); err != nil || sid != pid {
		t.Errorf("git runs in session %d, %v; want one of its own, %d", sid, err, pid)
	}
	cancel()
	if err := clocktest.Receive(t, "the end of the fetch", got); err == nil || err.Error() != "the fetch was stopped" {
		t.Errorf("%v", err)
	}
	progtest.Gone(t, "what git started", left)
	if _, err := gitShell(ctx, "echo x"); err == nil || err.Error() != "the fetch was stopped" {
		t.Errorf("stopped before it began: %v", err)
	}
}

func TestWhatGitLeavesRunningGoesOn(t *testing.T) {
	progtest.During(t, &gitStopWait, progtest.Short)
	out, err := gitShell(context.Background(), "sleep 300 >/dev/null 2>&1 & echo $!")
	if err != nil {
		t.Fatal(err)
	}
	if left := progtest.Child(t, out); !progtest.Runs(left) {
		t.Error("what git left running was ended")
	}
	// Its output held open, it is not known to be whole.
	pid := filepath.Join(t.TempDir(), "pid")
	_, err = gitShell(context.Background(), "sleep 300 & echo $! > '"+pid+"'")
	if err == nil || !strings.HasSuffix(err.Error(), " failed: exec: WaitDelay expired before I/O complete") {
		t.Errorf("its output held open: %v", err)
	}
	b, _ := os.ReadFile(pid)
	if left := progtest.Child(t, string(b)); !progtest.Runs(left) {
		t.Error("what holds git's output was ended")
	}
}
