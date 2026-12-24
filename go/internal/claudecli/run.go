package claudecli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

var (
	// ErrNoAnswer means a run gave no answer within its time limit; its
	// process group was ended. It says nothing about the executable itself
	// (the first run of a newly written one can be slow).
	ErrNoAnswer = errors.New("no answer in time")
	// ErrStart means the executable could not be started.
	ErrStart = errors.New("could not start")
	// ErrDamaged means the run showed a sign of a damaged executable: the
	// operating system refused it as not executable (an exec format error),
	// or killed it with SIGKILL, as macOS does when its signature pages are
	// damaged. The content check confirms it.
	ErrDamaged = errors.New("the executable may be damaged")
)

// The waits of a run. These are limits of nestbox's own making, not values
// Claude Code or the user sets.
const (
	// commandTimeout bounds each short command: --version, remote-control
	// --help and auth status.
	commandTimeout = 30 * time.Second
	// drainWait bounds the wait for the end of a run's output once its
	// process group is gone: a process that left the group could hold it
	// open.
	drainWait = 2 * time.Second
	// outputCap bounds what is kept of a run's standard output or error; the
	// rest is read and dropped.
	outputCap = 4 << 20
)

// CLI runs one Claude Code executable with one environment.
type CLI struct {
	exe   string
	env   []string
	clk   clock.Clock
	log   *logx.Logger
	procs proc.Proc
}

// New returns a CLI for the executable at exe, an absolute path, run with
// exactly env (CLAUDE_CONFIG_DIR belongs in it when the install set one).
// Time limits are measured on clk; log may be nil.
func New(exe string, env []string, clk clock.Clock, log *logx.Logger) (*CLI, error) {
	if !filepath.IsAbs(exe) {
		return nil, fmt.Errorf("Claude Code executable %q is not an absolute path", exe)
	}
	return &CLI{exe: exe, env: append([]string(nil), env...), clk: clk, log: log.WithComp("claudecli"), procs: proc.System()}, nil
}

// Exe is the executable this CLI runs.
func (c *CLI) Exe() string { return c.exe }

// runSpec is one run: its arguments, working folder (the executable's folder
// when empty), environment (the CLI's when nil), standard input and time
// limit.
type runSpec struct {
	args    []string
	dir     string
	env     []string
	stdin   []byte
	timeout time.Duration
}

// runResult is what a finished run gave.
type runResult struct {
	stdout, stderr []byte
	code           int
	took           time.Duration
}

// run starts the executable as the leader of a new process group, waits for
// it to end or for its time limit, then ends whatever is left of the group.
// A non-zero exit is reported in code, not as an error; a run past its limit
// is ErrNoAnswer, one that could not start ErrStart, and one whose ctx ended
// first ctx's error.
func (c *CLI) run(ctx context.Context, s runSpec) (runResult, error) {
	what := c.describe(s.args)
	start := c.clk.Now()
	dir := s.dir
	if dir == "" {
		dir = filepath.Dir(c.exe)
	}
	env := s.env
	if env == nil {
		env = c.env
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return runResult{}, fmt.Errorf("%s: %w: %w", what, ErrStart, err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		closeAll(outR, outW)
		return runResult{}, fmt.Errorf("%s: %w: %w", what, ErrStart, err)
	}
	var inR *os.File
	if s.stdin != nil {
		var inW *os.File
		if inR, inW, err = os.Pipe(); err != nil {
			closeAll(outR, outW, errR, errW)
			return runResult{}, fmt.Errorf("%s: %w: %w", what, ErrStart, err)
		}
		// The input is small: written before the start into the pipe's
		// buffer, its write end closed, so the executable reads it and then
		// the end of its input.
		_, werr := inW.Write(s.stdin)
		inW.Close()
		if werr != nil {
			closeAll(inR, outR, outW, errR, errW)
			return runResult{}, fmt.Errorf("%s: %w: writing its input: %w", what, ErrStart, werr)
		}
	}
	cmd := exec.Command(c.exe, s.args...)
	cmd.Dir = dir
	cmd.Env = env
	if inR != nil {
		cmd.Stdin = inR
	}
	cmd.Stdout, cmd.Stderr = outW, errW // files: Wait has no copying of its own to wait for
	cmd.SysProcAttr = proc.NewGroup(nil)
	err = cmd.Start()
	closeAll(inR, outW, errW)
	if err != nil {
		closeAll(outR, errR)
		if errors.Is(err, syscall.ENOEXEC) {
			return runResult{}, fmt.Errorf("%s: %w: %w: %w", what, ErrStart, ErrDamaged, err)
		}
		return runResult{}, fmt.Errorf("%s: %w: %w", what, ErrStart, err)
	}
	pgid := cmd.Process.Pid

	var stdout, stderr capped
	var readers sync.WaitGroup
	readers.Add(2)
	go func() { defer readers.Done(); _, _ = io.Copy(&stdout, outR) }()
	go func() { defer readers.Done(); _, _ = io.Copy(&stderr, errR) }()
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()

	tctx, cancel := clock.WithTimeout(ctx, c.clk, s.timeout)
	defer cancel()
	var werr error
	ended := false
	select {
	case werr = <-waited:
		ended = true
	case <-tctx.Done():
	}
	// End the whole group: at the limit the executable and all it started;
	// after a normal end whatever it left running.
	if kerr := c.procs.KillGroup(pgid, syscall.SIGKILL); kerr != nil {
		c.log.WarnErr("claude.run", logx.Code(kerr, "kill_failed"), "ending the process group failed", "cmd", what)
	}
	if !ended {
		werr = <-waited
	}
	c.drain(&readers, outR, errR)
	took := c.clk.Now().Sub(start)

	if !ended {
		if ctx.Err() != nil {
			return runResult{}, fmt.Errorf("%s: %w", what, ctx.Err())
		}
		c.log.Warn("claude.run", "no_answer", "no answer in time; its process group was ended", "cmd", what, "limit", s.timeout.String())
		return runResult{}, fmt.Errorf("%s: %w within %s", what, ErrNoAnswer, s.timeout)
	}
	res := runResult{stdout: stdout.b.Bytes(), stderr: stderr.b.Bytes(), took: took}
	var ee *exec.ExitError
	switch {
	case errors.As(werr, &ee):
		res.code = ee.ExitCode()
		if res.code < 0 {
			// The group is killed only after the run ended, so a SIGKILL
			// here came from elsewhere.
			if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() && ws.Signal() == syscall.SIGKILL {
				return runResult{}, fmt.Errorf("%s: ended by SIGKILL: %w: %w", what, ErrDamaged, werr)
			}
			return runResult{}, fmt.Errorf("%s: ended by a signal: %w", what, werr)
		}
	case werr != nil:
		return runResult{}, fmt.Errorf("%s: %w", what, werr)
	}
	c.log.Debug("claude.run", "run ended", "cmd", what, "exit", res.code, "ms", took.Milliseconds())
	return res, nil
}

// drain waits for the readers to reach the end of the output, at most
// drainWait, then closes the read ends.
func (c *CLI) drain(readers *sync.WaitGroup, files ...*os.File) {
	done := make(chan struct{})
	go func() { readers.Wait(); close(done) }()
	t := c.clk.NewTimer(drainWait)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C():
		closeAll(files...) // a process outside the group holds the output: stop reading
		<-done
	}
	closeAll(files...)
}

// describe names a run for logs and errors: the executable's name and the
// arguments.
func (c *CLI) describe(args []string) string {
	return strings.Join(append([]string{filepath.Base(c.exe)}, args...), " ")
}

func closeAll(files ...*os.File) {
	for _, f := range files {
		if f != nil {
			_ = f.Close()
		}
	}
}

// capped keeps the first outputCap bytes written to it and drops the rest, so
// the writer is never blocked.
type capped struct{ b bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	if room := outputCap - c.b.Len(); room > 0 {
		if len(p) > room {
			c.b.Write(p[:room])
		} else {
			c.b.Write(p)
		}
	}
	return len(p), nil
}

// emailLike matches a word that may be an e-mail address.
var emailLike = regexp.MustCompile(`[^\s"'<>()\[\]{},;:]+@[^\s"'<>()\[\]{},;:]+`)

// firstLine shortens output for an error message. Anything that looks like
// an e-mail address becomes "<email>": error messages reach logs and
// terminals, where the account's address has no place.
func firstLine(b []byte) string {
	s := strings.TrimSpace(string(b))
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	s = emailLike.ReplaceAllString(s, "<email>")
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
