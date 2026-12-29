package placing

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/proc"
)

// program is a stand-in for a new executable: a script that runs body. It tells
// with $said the process id of what it started, which started gives once it is
// there; that is killed when the test ends.
func program(t *testing.T, body string) (exe string, started func() int) {
	t.Helper()
	exe = filepath.Join(t.TempDir(), "nestbox")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nsaid=\"$0.said\"\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(exe+".said", 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(exe+".said", os.O_RDWR, 0) // both ways, so that neither end waits for the other to open it
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	next := clocktest.Lines(t, "the program to run and say what it started", func() (string, error) { return bufio.NewReader(f).ReadString('\n') })
	return exe, func() int {
		t.Helper()
		line := next()
		pid, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil || pid <= 1 {
			t.Fatalf("no process id: %q", line)
		}
		t.Cleanup(func() {
			if runs(pid) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		})
		return pid
	}
}

func runs(pid int) bool {
	i, err := proc.System().Get(pid)
	return err == nil && !i.Ended
}

// A new executable that gives no answer is ended with what it started, at the
// limit or when the check is stopped.
//
//gate:slow it starts scripts written anew, which macOS checks first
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
			exe, started := program(t, `sleep 60 & echo $! >"$said"; wait`)
			done := make(chan error, 1)
			go func() { _, err := ReadExe(ctx, clk, exe); done <- err }()
			pid := started()
			clk.BlockUntil(1) // the timer of the limit is made once the program runs
			clk.Advance(versionRunTimeout - time.Second)
			select {
			case err := <-done:
				t.Fatalf("ended before: %v", err)
			default:
			}
			end(clk, cancel)
			if err := clocktest.Receive(t, "the end of the check", done); err == nil || err.Error() != exe+" version --json: signal: killed" {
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
	exe, started := program(t, `sleep 60 & echo $! >"$said"; echo '{"version":"1.1.0"}'`)
	says, err := ReadExe(t.Context(), clock.Real(), exe)
	if err != nil || says.Version != "1.1.0" {
		t.Errorf("%+v, %v", says, err)
	}
	if !runs(started()) {
		t.Error("what it left running was ended")
	}
}

// What a new executable says of itself is read by one run of version --json.
//
//gate:slow the system looks at each new file at its first start
func TestWhatANewExecutableSaysOfItselfDecides(t *testing.T) {
	t.Parallel()
	in := Host{Clock: clock.Real(), ReadExe: ReadExe}
	for _, c := range []struct {
		name, body string
		words      []string
		other, bad bool // it named another version; another failure
	}{
		{"its version and commands", `echo "$*" >>"$0.runs"; echo '{"version":"1.1.0","switching_to":"1.3.0","words":["status","up"]}'`, []string{"status", "up"}, false, false},
		{"no commands", `echo '{"version":"1.1.0","test":false}'`, nil, false, false},
		{"another version", `echo '{"version":"1.2.0"}'`, nil, true, false},
		{"its version for a person", `echo nestbox 1.1.0`, nil, true, false},
		{"a failed run", `exit 3`, nil, false, true},
	} {
		exe := filepath.Join(t.TempDir(), "nestbox")
		if err := os.WriteFile(exe, []byte("#!/bin/sh\n"+c.body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		says, err := in.runsAs(t.Context(), exe, "1.1.0")
		if errors.Is(err, ErrOtherVersion) != c.other || (err != nil) != (c.other || c.bad) || err == nil && !slices.Equal(says.Words, c.words) {
			t.Errorf("%s: %+v, %v", c.name, says, err)
		}
		if b, err := os.ReadFile(exe + ".runs"); err == nil && string(b) != "version --json\n" {
			t.Errorf("%s: run as %q", c.name, b)
		}
	}
}
