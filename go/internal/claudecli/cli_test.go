package claudecli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
)

func TestNewRefusesARelativeExecutable(t *testing.T) {
	if _, err := New("claude", nil, nil, nil); err == nil {
		t.Fatal("a relative path was accepted")
	}
}

func TestVersionReadsTheExecutablesAnswer(t *testing.T) {
	c := newTestCLI(t, fakeControl{Version: "2.1.350"})
	v, err := c.Version(context.Background())
	if err != nil || v.String() != "2.1.350" {
		t.Fatalf("got %v, %v", v, err)
	}
}

func TestVersionUnreadableOutputIsAnError(t *testing.T) {
	c := newTestCLI(t, fakeControl{VersionOutput: "Claude Code, version unknown\n"})
	if _, err := c.Version(context.Background()); err == nil {
		t.Fatal("unreadable output gave a version")
	}
}

func TestARunPastItsLimitEndsItsProcessGroup(t *testing.T) {
	rec := t.TempDir()
	c := newTestCLI(t, fakeControl{Hang: []string{"version"}, Child: []string{"version"}, RecordDir: rec})
	errc := make(chan error, 1)
	go func() { _, err := c.Version(context.Background()); errc <- err }()
	// The run arms its limit once the executable started; wait until the
	// stand-in has recorded itself and its child, then pass the limit.
	c.clk.BlockUntil(1)
	waitForRecords(t, rec, 1)
	c.clk.Advance(commandTimeout)
	err := <-errc
	if !errors.Is(err, ErrNoAnswer) || errors.Is(err, ErrDamaged) {
		t.Fatalf("err = %v, want ErrNoAnswer, and no sign of damage in a kill of our own", err)
	}
	r := records(t, rec)[0]
	if r.PGID != r.PID {
		t.Errorf("the run is not its own process group: pid %d, group %d", r.PID, r.PGID)
	}
	for _, pid := range []int{r.PID, r.Child} {
		if pid == 0 {
			t.Fatal("the stand-in left no child")
		}
		waitGone(t, pid)
	}
	if len(c.logs.Find("claudecli", "claude.run", "no_answer", "")) != 1 {
		t.Errorf("no warning for the run past its limit: %+v", c.logs.Records())
	}
}

func TestARunThatEndsLeavesNothingOfItsGroup(t *testing.T) {
	rec := t.TempDir()
	c := newTestCLI(t, fakeControl{Version: "2.1.350", Child: []string{"version"}, RecordDir: rec})
	if _, err := c.Version(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := records(t, rec)[0]
	if r.Child == 0 {
		t.Fatal("the stand-in left no child")
	}
	waitGone(t, r.Child)
}

func TestARunRunsInTheExecutablesFolderWithExactlyItsEnvironment(t *testing.T) {
	rec := t.TempDir()
	c := newTestCLI(t, fakeControl{RecordDir: rec})
	if _, err := c.Version(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := records(t, rec)[0]
	want, _ := filepath.EvalSymlinks(filepath.Dir(c.Exe()))
	got, _ := filepath.EvalSymlinks(r.Cwd)
	if got != want {
		t.Errorf("working folder %s, want %s", got, want)
	}
	if !reflect.DeepEqual(r.Env, c.env) {
		t.Errorf("environment %q, want %q", r.Env, c.env)
	}
	if !reflect.DeepEqual(r.Args, []string{"--version"}) {
		t.Errorf("arguments %q", r.Args)
	}
}

func TestAMissingExecutableDoesNotStart(t *testing.T) {
	c := newTestCLI(t, fakeControl{})
	c.exe = filepath.Join(t.TempDir(), "claude")
	if _, err := c.Version(context.Background()); !errors.Is(err, ErrStart) {
		t.Fatalf("err = %v, want ErrStart", err)
	}
}

func TestACancelledRunReportsTheCancel(t *testing.T) {
	rec := t.TempDir()
	c := newTestCLI(t, fakeControl{Hang: []string{"version"}, RecordDir: rec})
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := c.Version(ctx); errc <- err }()
	waitForRecords(t, rec, 1)
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) || errors.Is(err, ErrDamaged) {
		t.Fatalf("err = %v, want the cancel alone", err)
	}
	waitGone(t, records(t, rec)[0].PID)
}

func TestACancelBeforeTheStartIsNoFailedStart(t *testing.T) {
	c := newTestCLI(t, fakeControl{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Version(ctx); !errors.Is(err, context.Canceled) || errors.Is(err, ErrStart) {
		t.Fatalf("err = %v, want the cancel alone", err)
	}
}

func TestACallersEarlierDeadlineIsNotTheRunsOwnLimit(t *testing.T) {
	rec := t.TempDir()
	c := newTestCLI(t, fakeControl{Hang: []string{"version"}, RecordDir: rec})
	ctx, cancel := clock.WithTimeout(context.Background(), c.clk, commandTimeout/2)
	defer cancel()
	errc := make(chan error, 1)
	go func() { _, err := c.Version(ctx); errc <- err }()
	waitForRecords(t, rec, 1)
	c.clk.Advance(commandTimeout / 2)
	if err := <-errc; !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrNoAnswer) || errors.Is(err, ErrDamaged) {
		t.Fatalf("err = %v, want the caller's deadline alone", err)
	}
	if n := len(c.logs.Find("claudecli", "claude.run", "", "")); n != 0 {
		t.Errorf("%d records of a run its caller ended: %+v", n, c.logs.Records())
	}
}

func TestARunKeepsTheFirstOfALongOutputAndReadsTheRest(t *testing.T) {
	c := newTestCLI(t, fakeControl{})
	c.exe = filepath.Join(t.TempDir(), "claude")
	const script = "#!/bin/sh\nprintf first\nhead -c 5000000 /dev/zero\nprintf second >&2\nhead -c 5000000 /dev/zero >&2\nexit 3\n"
	if err := os.WriteFile(c.exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := c.run(context.Background(), runSpec{timeout: commandTimeout})
	if err != nil || res.code != 3 {
		t.Fatalf("exit %d, %v; want 3", res.code, err)
	}
	if len(res.stdout) != outputCap || !bytes.HasPrefix(res.stdout, []byte("first")) {
		t.Errorf("kept %d bytes of the output, want its first %d", len(res.stdout), outputCap)
	}
	if len(res.stderr) != outputCap || !bytes.HasPrefix(res.stderr, []byte("second")) {
		t.Errorf("kept %d bytes of the errors, want their first %d", len(res.stderr), outputCap)
	}
}

func TestAnOutputHeldOpenOutsideTheGroupIsNotWaitedFor(t *testing.T) {
	c := newTestCLI(t, fakeControl{})
	var err error
	if c.exe, err = os.Executable(); err != nil {
		t.Fatal(err)
	}
	c.outputWait = 50 * time.Millisecond
	res, err := c.run(context.Background(), runSpec{args: []string{leaveOutsider}, timeout: commandTimeout})
	if err != nil || res.code != 0 {
		t.Fatalf("exit %d, %v", res.code, err)
	}
	pid, err := strconv.Atoi(string(res.stdout))
	if err != nil || pid <= 1 {
		t.Fatalf("no process id: %q", res.stdout)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil { // it is in a session of its own
		t.Errorf("what left the group was ended: %v", err)
	}
}

// waitForRecords waits until dir holds n records of the stand-in.
func waitForRecords(t *testing.T, dir string, n int) {
	t.Helper()
	waitFor(t, "the stand-in's records", func() bool {
		m, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		return len(m) >= n
	})
}

// waitGone waits until pid no longer exists.
func waitGone(t *testing.T, pid int) {
	t.Helper()
	waitFor(t, "a process to end", func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	})
}
