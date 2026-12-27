package selfupdate

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/proc"
)

// program is a stand-in for a new executable: a script that runs body.
func program(t *testing.T, body string) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "nestbox")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

// startedBy waits until the program exe has written the process id of what it
// started beside itself, and gives it; that is killed when the test ends.
func startedBy(t *testing.T, exe string) int {
	t.Helper()
	for range 5000 {
		if b, _ := os.ReadFile(exe + ".pid"); strings.HasSuffix(string(b), "\n") {
			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			if err != nil || pid <= 1 {
				t.Fatalf("no process id: %q", b)
			}
			t.Cleanup(func() {
				if runs(pid) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			})
			return pid
		}
		_ = clock.Sleep(context.Background(), clock.Real(), time.Millisecond)
	}
	t.Fatal("the program did not begin")
	return 0
}

func runs(pid int) bool {
	i, err := proc.System().Get(pid)
	return err == nil && !i.Ended
}

// A new executable that gives no answer is ended with what it started, at the
// limit or when the check is stopped.
//
//gate:slow it waits for programs to begin
func TestANewExecutableThatDoesNotAnswerIsEnded(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(clk *clocktest.Fake, cancel func()){
		"at the limit": func(clk *clocktest.Fake, _ func()) { clk.Advance(versionRunTimeout) },
		"stopped":      func(_ *clocktest.Fake, cancel func()) { cancel() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clk := clocktest.New(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			exe := program(t, `sleep 60 & echo $! >"$0.pid"; wait`)
			done := make(chan error, 1)
			go func() { _, err := readExe(ctx, clk, exe); done <- err }()
			pid := startedBy(t, exe)
			clk.Advance(versionRunTimeout - time.Second)
			select {
			case err := <-done:
				t.Fatalf("ended before: %v", err)
			default:
			}
			end(clk, cancel)
			if err := <-done; err == nil || err.Error() != exe+" version --json: signal: killed" {
				t.Errorf("%v", err)
			}
			if runs(pid) {
				t.Error("what it started still runs")
			}
		})
	}
}

// What a new executable leaves running with its output open does not hold up the
// check, and its answer counts.
//
//gate:slow it waits out the time for which that output is read
func TestWhatANewExecutableLeavesRunningDoesNotHoldUpTheCheck(t *testing.T) {
	t.Parallel()
	exe := program(t, `sleep 60 & echo $! >"$0.pid"; echo '{"version":"1.1.0"}'`)
	says, err := readExe(t.Context(), clock.Real(), exe)
	if err != nil || says.Version != "1.1.0" {
		t.Errorf("%+v, %v", says, err)
	}
	if !runs(startedBy(t, exe)) {
		t.Error("what it left running was ended")
	}
}
