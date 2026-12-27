package switchlog

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/proc"
)

// command is a run of script in the place of another version's program: the
// shell reads a file named like the first argument, `switch`, from its working
// folder. Its clock stands still until the test moves it. said has the lines, and
// hear is called with each.
type command struct {
	Command
	clk  *clocktest.Fake
	hear func(line string)
	mu   sync.Mutex
	said []string
}

func theCommand(t *testing.T, script string) *command {
	t.Helper()
	dir := t.TempDir()
	put(t, filepath.Join(dir, "switch"), script+"\n")
	c := &command{clk: clocktest.New(time.Unix(0, 0)), hear: func(string) {}}
	c.Command = Command{Exe: "/bin/sh", What: ConvertData, Journal: filepath.Join(dir, "the journal"), Dir: dir,
		Env: []string{"PATH=/usr/bin:/bin", "PROBE=given"}, Clock: c.clk, Said: func(line string) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.hear(line)
			c.said = append(c.said, line)
		}}
	return c
}

func (c *command) run(t *testing.T, ctx context.Context) Ended {
	t.Helper()
	e, err := c.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if e.KillErr != nil {
		t.Errorf("its group could not be ended: %v", e.KillErr)
	}
	return e
}

// runs says whether the process whose id the script printed still runs; it
// ends with the test.
func runs(t *testing.T, line string) bool {
	t.Helper()
	pid, err := strconv.Atoi(line)
	if err != nil || pid <= 1 {
		t.Fatalf("no process id: %q", line)
	}
	i, err := proc.System().Get(pid)
	if err != nil || i.Ended {
		return false
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return true
}

// The command's input is a pipe that stays open: a reader of it is still at it
// when others, begun after it, have long come to the end of theirs.
func TestACommandIsRunByTheContract(t *testing.T) {
	t.Parallel()
	c := theCommand(t, `[ -p /dev/stdin ] && echo "$1 $2 $3 $PROBE"; pwd -P; ps -o pgid= -p $$ | tr -d ' '; echo $$
exec 3<&0
(cat <&3 >/dev/null; : >ended) &
for i in 1 2 3 4 5 6 7 8 9 10; do : | cat; done
[ -e ended ] || echo open`)
	pid, before := 0, true
	c.Started = func(p int) { pid = p }
	c.hear = func(string) { before = before && pid != 0 }
	e := c.run(t, context.Background())
	dir, err := filepath.EvalSymlinks(c.Dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"convert --journal " + c.Journal + " given", dir, strconv.Itoa(pid), strconv.Itoa(pid), "open"}
	if e.Err() != nil || e.Why != proc.ByItself || e.Last != "" || !slices.Equal(c.said, want) {
		t.Errorf("ended %+v, %v and said %q, want %q", e, e.Err(), c.said, want)
	}
	if !before {
		t.Error("a line came before the process id")
	}
}

// The lines are given on as they stand; the reason of a failure is the last one
// on the error output with something in it, also without an end.
func TestTheReasonOfACommandIsItsLastLine(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ script, last string }{
		"blank lines after it": {`echo one >&2; echo ' two ' >&2; echo ' ' >&2; echo >&2; exit 3`, "two"},
		"no end of the line":   {`echo one >&2; printf two >&2; exit 3`, "two"},
		"after a long line":    {`head -c 1100000 /dev/zero | tr '\0' x >&2; echo >&2; echo two >&2; exit 3`, "two"},
		"none of its own":      {`echo one; exit 3`, ""},
	} {
		c := theCommand(t, tc.script)
		if e := c.run(t, context.Background()); e.Last != tc.last || e.Code(errors.New("x")) != CodeConvertFailed || e.Err() == nil {
			t.Errorf("%s: the reason is %.20q of %v", name, e.Last, e.Err())
		}
		switch name {
		case "blank lines after it":
			if want := []string{"one", " two ", " ", ""}; !slices.Equal(c.said, want) {
				t.Errorf("%s: said %q, want %q", name, c.said, want)
			}
		case "after a long line":
			if len(c.said) != 2 || len(c.said[0]) != 1<<20 {
				t.Errorf("%s: %d lines", name, len(c.said))
			}
		}
	}
}

func TestACommandIsKilledWithItsGroup(t *testing.T) {
	t.Parallel()
	for _, limit := range []bool{true, false} {
		c := theCommand(t, `sleep 300 & echo $!; echo $$; printf half >&2; wait`)
		ctx, cancel := context.WithCancel(context.Background())
		want, lines := proc.Cancelled, 0
		if limit {
			want = proc.AtLimit
			c.clk.Advance(ConvertLimit) // what passed before it began does not count
		}
		c.hear = func(string) {
			if lines++; lines != 2 {
				return
			}
			if !limit {
				cancel()
				return
			}
			c.clk.Advance(ConvertLimit)
		}
		e := c.run(t, ctx)
		cancel()
		if e.Why != want || e.Signal != syscall.SIGKILL || e.Code(errors.New("x")) != CodeConvertFailed {
			t.Errorf("limit %v: ended %+v with the code %s", limit, e, e.Code(errors.New("x")))
		}
		for _, line := range c.said {
			if line != "half" && runs(t, line) {
				t.Errorf("limit %v: a process of it goes on", limit)
			}
		}
	}
}

// What a command that is done leaves in its group could go on writing.
func TestWhatACommandLeavesInItsGroupEndsWithIt(t *testing.T) {
	t.Parallel()
	c := theCommand(t, `sleep 300 & echo $!`)
	if e := c.run(t, context.Background()); e.Err() != nil || e.Why != proc.ByItself || e.OutputErr != nil {
		t.Errorf("ended %+v, %v", e, e.Err())
	}
	if len(c.said) != 1 || runs(t, c.said[0]) {
		t.Errorf("what it left goes on: %q", c.said)
	}
}

func TestASignalOfAnothersSaysNothingAgainstTheVersion(t *testing.T) {
	t.Parallel()
	c := theCommand(t, `echo no space left on device >&2; kill -TERM $$`)
	e := c.run(t, context.Background())
	if e.Why != proc.ByItself || e.Signal != syscall.SIGTERM || e.Code(errors.New(e.Last)) != CodeCutOff {
		t.Errorf("ended %+v with the code %s", e, e.Code(errors.New(e.Last)))
	}
}

func TestACommandThatDoesNotStart(t *testing.T) {
	t.Parallel()
	c := theCommand(t, "echo ran")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e, err := c.Run(ctx); !errors.Is(err, context.Canceled) || e.Code(err) != CodeConvertFailed || len(c.said) != 0 {
		t.Errorf("after a cancel: %v, said %q", err, c.said)
	}
	c.Exe = filepath.Join(c.Dir, "nothing")
	if e, err := c.Run(context.Background()); !errors.Is(err, fs.ErrNotExist) || e.Code(err) != CodeConvertFailed || !strings.Contains(err.Error(), c.Exe) {
		t.Errorf("without its program: %v", err)
	}
}
