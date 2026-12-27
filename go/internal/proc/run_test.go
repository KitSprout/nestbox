package proc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
)

// shell is the command that runs script with /bin/sh on a clock that stands
// still until the test moves it, so no limit passes by itself.
func shell(script string) (Command, *clocktest.Fake) {
	clk := clocktest.New(time.Unix(0, 0))
	return Command{Path: "/bin/sh", Args: []string{"-c", script}, Clock: clk}, clk
}

func mustRun(t *testing.T, ctx context.Context, c Command) Ended {
	t.Helper()
	e, err := Run(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if e.KillErr != nil {
		t.Errorf("its group could not be ended: %v", e.KillErr)
	}
	return e
}

// gate is an input that comes when the test lets it.
func gate(t *testing.T) (in *os.File, open func()) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	return r, func() { _, _ = w.WriteString("go\n") }
}

// pidIn reads the process id a script printed; what has it is killed when the
// test ends.
func pidIn(t *testing.T, line string) int {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || pid <= 1 {
		t.Errorf("no process id: %q", line)
		return 0
	}
	t.Cleanup(func() {
		if runs(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return pid
}

func runs(pid int) bool {
	i, err := System().Get(pid)
	return err == nil && !i.Ended
}

func TestRunGivesHowAProgramEndedAndWhatItWrote(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c, clk := shell(`echo "$PROBE $1 in $(pwd -P)"; echo problem >&2; exit 3`)
	c.Args = append(c.Args, "sh", "word")
	c.Dir, c.Env = dir, []string{"PROBE=value", "PATH=/usr/bin:/bin"}
	c.Stdout, c.Stderr = Output{Keep: All}, Output{Keep: All}
	c.Started = func(int) { clk.Advance(7 * time.Second) }
	e := mustRun(t, context.Background(), c)
	if want := "value word in " + realPath(t, dir) + "\n"; string(e.Stdout) != want || string(e.Stderr) != "problem\n" {
		t.Errorf("wrote %q and %q, want %q and a problem", e.Stdout, e.Stderr, want)
	}
	if e.Why != ByItself || e.Code != 3 || e.Signal != 0 || e.Err() == nil || e.Err().Error() != "exit status 3" {
		t.Errorf("ended %+v, %v", e, e.Err())
	}
	if e.StdoutCut || e.StderrCut || e.OutputErr != nil || e.Took != 7*time.Second {
		t.Errorf("ended %+v", e)
	}
	c, _ = shell("cat; exit 0") // nothing is asked for: nothing is given
	if e = mustRun(t, context.Background(), c); e.Err() != nil || e.Code != 0 || e.Stdout != nil || e.Stderr != nil {
		t.Errorf("ended %+v, %v", e, e.Err())
	}
}

// leftBehind runs a program that starts another one, which holds the output
// open, and ends by itself once its first line was read. It returns the other
// one's process id.
func leftBehind(t *testing.T, change func(*Command)) (Ended, int) {
	t.Helper()
	c, _ := shell("sleep 300 & echo $!; read go")
	in, open := gate(t)
	c.Input, c.OutputWait = in, 50*time.Millisecond
	left := 0
	c.Stdout.Keep = All
	c.Stdout.Line = func(l string) { left = pidIn(t, l); open() }
	change(&c)
	return mustRun(t, context.Background(), c), left
}

func TestRunLeavesWhatAProgramThatEndedByItselfLeftRunning(t *testing.T) {
	t.Parallel()
	for name, g := range map[string]Group{"own group": OwnGroup, "own session": OwnSession, "caller's group": CallersGroup} {
		e, left := leftBehind(t, func(c *Command) { c.Group = g })
		if e.Why != ByItself || e.Err() != nil || !errors.Is(e.OutputErr, ErrOutputHeld) {
			t.Errorf("%s: ended %+v, %v", name, e, e.Err())
		}
		if strings.TrimSpace(string(e.Stdout)) != strconv.Itoa(left) {
			t.Errorf("%s: output %q, want the id %d", name, e.Stdout, left)
		}
		if !runs(left) {
			t.Errorf("%s: what it left running was ended", name)
		}
	}
}

func TestRunEndsTheGroupOfAProgramThatEndedByItselfWhenAsked(t *testing.T) {
	t.Parallel()
	for name, g := range map[string]Group{"own group": OwnGroup, "own session": OwnSession} {
		e, left := leftBehind(t, func(c *Command) { c.Group, c.EndGroup, c.OutputWait = g, true, time.Minute })
		if e.Why != ByItself || e.Err() != nil || e.OutputErr != nil {
			t.Errorf("%s: ended %+v, %v", name, e, e.Err())
		}
		if runs(left) {
			t.Errorf("%s: what it left running goes on", name)
		}
	}
	c, _ := shell("exit 0")
	c.Group, c.EndGroup = CallersGroup, true
	if _, err := Run(context.Background(), c); err == nil {
		t.Error("the end of the caller's own group was taken as a wish")
	}
}

// A child of the program's that takes no notice of any signal but SIGKILL, and
// says its process id.
const stubborn = `/bin/sh -c 'trap "" TERM INT; echo $$; exec sleep 300' & `

func TestRunKillsTheGroupAtTheLimit(t *testing.T) {
	t.Parallel()
	c, clk := shell(stubborn + "wait")
	c.Limit, c.LimitSignal = time.Minute, 0
	left := 0
	c.Stdout.Line = func(l string) { left = pidIn(t, l); clk.Advance(time.Minute) }
	e := mustRun(t, context.Background(), c)
	if e.Why != AtLimit || e.Signal != syscall.SIGKILL || e.Code != -1 || e.Took != time.Minute || e.OutputErr != nil {
		t.Errorf("ended %+v", e)
	}
	if e.Err() == nil || e.Err().Error() != "signal: killed" {
		t.Errorf("ended %v", e.Err())
	}
	if runs(left) {
		t.Error("what it started goes on")
	}
}

func TestRunAsksAProgramToEndAtTheLimitFirst(t *testing.T) {
	t.Parallel()
	c, clk := shell("trap 'echo bye; exit 5' TERM; " + stubborn + "wait")
	c.Limit, c.LimitSignal, c.CancelSignal, c.Grace = time.Minute, syscall.SIGTERM, syscall.SIGINT, 5*time.Second
	c.Stdout.Keep = All
	left := 0
	c.Stdout.Line = func(l string) {
		if left == 0 {
			left = pidIn(t, l)
			clk.Advance(time.Minute)
		}
	}
	e := mustRun(t, context.Background(), c)
	if e.Why != AtLimit || e.Signal != 0 || e.Code != 5 || !strings.HasSuffix(string(e.Stdout), "\nbye\n") {
		t.Errorf("ended %+v with %q", e, e.Stdout)
	}
	if e.Took != time.Minute { // the grace is not waited out for the rest of its group
		t.Errorf("took %v", e.Took)
	}
	if runs(left) {
		t.Error("what it started and took no notice goes on")
	}
}

func TestRunKillsAProgramThatTakesNoNoticeOfTheFirstSignal(t *testing.T) {
	t.Parallel()
	c, clk := shell("trap '' TERM; echo ready; sleep 300; sleep 300")
	c.Limit, c.LimitSignal, c.Grace = time.Minute, syscall.SIGTERM, 5*time.Second
	ready := make(chan struct{})
	c.Stdout.Line = func(string) { close(ready) }
	done := make(chan Ended, 1)
	go func() { e, _ := Run(context.Background(), c); done <- e }()
	<-ready
	clk.Advance(time.Minute)
	clk.BlockUntil(1) // the grace
	clk.Advance(5*time.Second - 1)
	select {
	case e := <-done:
		t.Fatalf("killed within the grace: %+v", e)
	default:
	}
	clk.Advance(1)
	if e := <-done; e.Why != AtLimit || e.Signal != syscall.SIGKILL || e.Took != time.Minute+5*time.Second || e.KillErr != nil {
		t.Errorf("ended %+v", e)
	}
	if n := clk.Waiters(); n != 0 {
		t.Errorf("%d timers left", n)
	}
}

func TestRunEndsAProgramWhenTheContextIsCancelled(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		first syscall.Signal
		code  int
		sig   syscall.Signal
	}{"at once": {0, -1, syscall.SIGKILL}, "asked first": {syscall.SIGINT, 6, 0}} {
		cmd, _ := shell("trap 'exit 6' INT; " + stubborn + "wait")
		cmd.Limit, cmd.LimitSignal, cmd.CancelSignal, cmd.Grace = time.Hour, syscall.SIGTERM, c.first, time.Minute
		ctx, cancel := context.WithCancel(context.Background())
		left := 0
		cmd.Stdout.Line = func(l string) { left = pidIn(t, l); cancel() }
		e := mustRun(t, ctx, cmd)
		cancel()
		if e.Why != Cancelled || e.Code != c.code || e.Signal != c.sig {
			t.Errorf("%s: ended %+v", name, e)
		}
		if runs(left) {
			t.Errorf("%s: what it started goes on", name)
		}
	}
}

func TestRunTakesADeadlineFromTheContextToo(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"its own", "its parent's"} {
		c, clk := shell("echo ready; sleep 300; sleep 300")
		c.Limit = time.Hour
		c.Stdout.Line = func(string) { clk.Advance(time.Minute) }
		ctx, cancel := clock.WithTimeout(context.Background(), clk, time.Minute)
		run := ctx
		if name == "its parent's" {
			sub, cancelSub := context.WithCancel(ctx)
			defer cancelSub()
			run = sub
		}
		e := mustRun(t, run, c)
		cancel()
		if e.Why != AtDeadline || e.Signal != syscall.SIGKILL || e.Took != time.Minute {
			t.Errorf("%s: ended %+v", name, e)
		}
	}
}

func TestRunTellsAnothersSignalFromItsOwn(t *testing.T) {
	t.Parallel()
	c, _ := shell("kill -9 $$")
	c.Limit, c.EndGroup = time.Minute, true
	if e := mustRun(t, context.Background(), c); e.Why != ByItself || e.Signal != syscall.SIGKILL || e.Code != -1 {
		t.Errorf("ended %+v", e)
	}
}

// A program that has ended ended by itself, also when its limit has passed by
// the time that is seen.
func TestRunTakesAnEndBeforeTheLimitAsTheProgramsOwn(t *testing.T) {
	t.Parallel()
	c, clk := shell("exit 4")
	c.Limit, c.LimitSignal = time.Minute, syscall.SIGTERM
	c.Started = func(pid int) { untilEnded(t, pid); clk.Advance(time.Minute) }
	e := mustRun(t, context.Background(), c)
	if e.Why != ByItself || e.Code != 4 || e.Signal != 0 {
		t.Errorf("ended %+v", e)
	}
}

func TestRunKeepsTheHeadOrTheTailOfAnOutput(t *testing.T) {
	t.Parallel()
	const some = "printf abcdefghij"
	const much = "head -c 300000 /dev/zero | tr '\\0' x; printf end"
	for _, c := range []struct {
		script string
		out    Output
		want   string
		cut    bool
	}{
		{some, Output{Keep: 4}, "abcd", true},
		{some, Output{Keep: 10}, "abcdefghij", false},
		{some, Output{Keep: 4, Tail: true}, "ghij", true},
		{some, Output{Keep: 10, Tail: true}, "abcdefghij", false},
		{much, Output{Keep: 5}, "xxxxx", true},
		{much, Output{Keep: 5, Tail: true}, "xxend", true},
		{much, Output{Keep: 200000, Tail: true}, strings.Repeat("x", 199997) + "end", true},
		{some, Output{Keep: All, Tail: true}, "abcdefghij", false},
	} {
		cmd, _ := shell(c.script)
		cmd.Stdout = c.out
		e := mustRun(t, context.Background(), cmd)
		if string(e.Stdout) != c.want || e.StdoutCut != c.cut || e.Err() != nil {
			t.Errorf("%.20s with %+v: kept %d bytes, cut %v, %v; want %d, %v", c.script, c.out, len(e.Stdout), e.StdoutCut, e.Err(), len(c.want), c.cut)
		}
		cmd.Stdout, cmd.Stderr, cmd.Args[1] = Output{}, c.out, "exec >&2; "+c.script
		if e = mustRun(t, context.Background(), cmd); string(e.Stderr) != c.want || e.StderrCut != c.cut || e.StdoutCut {
			t.Errorf("%.20s on standard error with %+v: kept %d bytes, cut %v", c.script, c.out, len(e.Stderr), e.StderrCut)
		}
	}
}

func TestRunGivesEachLine(t *testing.T) {
	t.Parallel()
	c, _ := shell(`printf 'one\n\ntwo\r\n'; head -c 1100000 /dev/zero | tr '\0' x; printf '\nthree\nlast'`)
	var got []string
	c.Stdout.Line = func(l string) { got = append(got, l) }
	mustRun(t, context.Background(), c)
	want := []string{"one", "", "two", strings.Repeat("x", lineMax), "three", "last"}
	if len(got) != len(want) {
		t.Fatalf("%d lines, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d has %d bytes, want %.20q with %d", i, len(got[i]), want[i], len(want[i]))
		}
	}
}

func TestRunWritesAnOutputOn(t *testing.T) {
	t.Parallel()
	c, _ := shell("echo a; echo b >&2; echo c; echo d >&2")
	var live bytes.Buffer
	c.Stdout, c.Joined = Output{Keep: 5, Tail: true, To: &live}, true
	if e := mustRun(t, context.Background(), c); live.String() != "a\nb\nc\nd\n" || string(e.Stdout) != "\nc\nd\n" || e.Stderr != nil {
		t.Errorf("wrote on %q and kept %q", live.String(), e.Stdout)
	}

	// a file goes to the program itself, so what it leaves running may hold it
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	c, _ = shell("sleep 300 & echo $!")
	c.Stdout, c.Stderr = Output{To: f}, Output{To: f}
	e := mustRun(t, context.Background(), c)
	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if left := pidIn(t, string(b)); e.OutputErr != nil || !runs(left) {
		t.Errorf("ended %+v; %d", e, left)
	}
}

type fullWriter struct{}

func (fullWriter) Write([]byte) (int, error) { return 0, syscall.ENOSPC }

func TestRunClosesAnOutputThatIsNotTaken(t *testing.T) {
	t.Parallel()
	c, _ := shell("while echo more; do :; done 2>/dev/null; exit 1")
	c.Stdout.To = fullWriter{}
	if e := mustRun(t, context.Background(), c); !errors.Is(e.OutputErr, syscall.ENOSPC) || e.Why != ByItself || e.Err() == nil {
		t.Errorf("ended %+v, %v", e, e.Err())
	}
}

func TestRunGivesAProgramItsInput(t *testing.T) {
	t.Parallel()
	in, open := gate(t)
	open()
	for name, c := range map[string]struct {
		in     io.Reader
		script string
		want   string
	}{
		"none":            {nil, "cat; echo end", "end\n"},
		"bytes":           {strings.NewReader("given\n"), "cat; echo end", "given\nend\n"},
		"a file":          {in, "read a; echo $a", "go\n"},
		"more than taken": {bytes.NewReader(make([]byte, 1<<20)), "echo end", "end\n"},
	} {
		cmd, _ := shell(c.script)
		cmd.Input, cmd.Stdout = c.in, Output{Keep: All}
		if e := mustRun(t, context.Background(), cmd); string(e.Stdout) != c.want || e.Err() != nil {
			t.Errorf("%s: wrote %q, %v; want %q", name, e.Stdout, e.Err(), c.want)
		}
	}
}

// An input that is held open has no end while the program runs: a program that
// reads to it goes on, and one that does not care ends as ever.
func TestRunHoldsAnInputOpen(t *testing.T) {
	t.Parallel()
	c, clk := shell("read a; echo $a; cat; echo closed")
	c.Input, c.HoldInput, c.Limit = strings.NewReader("given\n"), true, time.Minute
	c.Stdout.Keep = All
	c.Stdout.Line = func(string) { clk.Advance(time.Minute) }
	if e := mustRun(t, context.Background(), c); e.Why != AtLimit || string(e.Stdout) != "given\n" {
		t.Errorf("ended %+v with %q", e, e.Stdout)
	}
	c, _ = shell("exit 0")
	c.HoldInput = true
	if e := mustRun(t, context.Background(), c); e.Why != ByItself || e.Err() != nil {
		t.Errorf("ended %+v, %v", e, e.Err())
	}
}

func TestRunSaysWhyAProgramDidNotStart(t *testing.T) {
	t.Parallel()
	c, clk := shell("exit 0")
	started := false
	c.Limit, c.Started = time.Minute, func(int) { started = true }
	c.Path = filepath.Join(t.TempDir(), "none")
	if _, err := Run(context.Background(), c); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a program that is not there: %v", err)
	}
	c.Path = "nbprobe-that-is-nowhere"
	if _, err := Run(context.Background(), c); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("a name that is not on PATH: %v", err)
	}
	c.Path = "/bin/sh"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Run(ctx, c); !errors.Is(err, context.Canceled) {
		t.Errorf("a context that has ended: %v", err)
	}
	if started || clk.Waiters() != 0 {
		t.Errorf("started %v, %d timers left", started, clk.Waiters())
	}
}

func TestRunStartsABusyExecutableAgain(t *testing.T) {
	t.Parallel()
	exe := filepath.Join(t.TempDir(), "probe")
	w, err := os.OpenFile(exe, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.WriteString("#!/bin/sh\necho ran\n"); err != nil {
		t.Fatal(err)
	}
	c, _ := shell("")
	c.Path, c.Args, c.Stdout.Keep = exe, nil, All
	tries := 0
	c.start = func(cmd *exec.Cmd) error {
		tries++
		switch {
		case tries == 1 && runtime.GOOS == "linux": // refused by the system itself
			err := cmd.Start()
			w.Close()
			return err
		case tries < 3:
			w.Close()
			return busyErr()
		}
		return cmd.Start()
	}
	// The clock stands still: the further tries wait on the real one.
	if e := mustRun(t, context.Background(), c); tries != 3 || string(e.Stdout) != "ran\n" || e.Err() != nil {
		t.Errorf("%d tries, wrote %q, %v", tries, e.Stdout, e.Err())
	}
}

func TestRunPutsAProgramIntoItsGroup(t *testing.T) {
	t.Parallel()
	session, err := unix.Getsid(0)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		group                Group
		ownGroup, ownSession bool
	}{"own group": {OwnGroup, true, false}, "own session": {OwnSession, true, true}, "caller's group": {CallersGroup, false, false}} {
		cmd, _ := shell("read go")
		in, open := gate(t)
		cmd.Input, cmd.Group = in, c.group
		cmd.Started = func(pid int) {
			defer open()
			group, sid := syscall.Getpgrp(), session
			if c.ownGroup {
				group = pid
			}
			if c.ownSession {
				sid = pid
			}
			i, err := System().Get(pid)
			if err != nil || i.PGID != group {
				t.Errorf("%s: in group %d, %v; want %d", name, i.PGID, err, group)
			}
			if got, err := unix.Getsid(pid); err != nil || got != sid {
				t.Errorf("%s: in session %d, %v; want %d", name, got, err, sid)
			}
		}
		if e := mustRun(t, context.Background(), cmd); e.Err() != nil {
			t.Errorf("%s: %v", name, e.Err())
		}
	}
}

// In the caller's group only the program is signalled: the group is the
// caller's.
func TestRunSignalsTheProgramAloneInTheCallersGroup(t *testing.T) {
	t.Parallel()
	c, clk := shell("sleep 300 & echo $!; wait")
	c.Group, c.Limit, c.OutputWait = CallersGroup, time.Minute, 50*time.Millisecond
	left := 0
	c.Stdout.Line = func(l string) { left = pidIn(t, l); clk.Advance(time.Minute) }
	if e := mustRun(t, context.Background(), c); e.Why != AtLimit || e.Signal != syscall.SIGKILL {
		t.Errorf("ended %+v", e)
	}
	if !runs(left) {
		t.Error("another process of the caller's group was ended")
	}
}

func TestTheEndOfAProgramIsSeenByLookingWhereItCannotBeWaitedFor(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lookUntilExited(cmd.Process.Pid)
	if !func() bool { i, err := System().Get(cmd.Process.Pid); return err == nil && i.Ended }() {
		t.Error("it returned before the end, or reaped the program")
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	lookUntilExited(cmd.Process.Pid) // gone
}
