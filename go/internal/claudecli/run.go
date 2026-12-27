package claudecli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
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

	outputWait time.Duration // 0 is what the runner takes; tests shorten it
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
}

// run starts the executable as the leader of a new process group, waits for
// it to end or for its time limit, then ends whatever is left of the group.
// A non-zero exit is reported in code, not as an error; a run past its limit
// is ErrNoAnswer, one that could not start ErrStart, and one whose ctx ended
// first ctx's error.
func (c *CLI) run(ctx context.Context, s runSpec) (runResult, error) {
	what := c.describe(s.args)
	cmd := proc.Command{
		Path: c.exe, Args: s.args, Dir: s.dir, Env: s.env,
		Stdout: proc.Output{Keep: outputCap}, Stderr: proc.Output{Keep: outputCap},
		Limit: s.timeout, EndGroup: true, OutputWait: c.outputWait, Clock: c.clk,
	}
	if cmd.Dir == "" {
		cmd.Dir = filepath.Dir(c.exe)
	}
	if cmd.Env == nil {
		cmd.Env = c.env
	}
	if s.stdin != nil {
		cmd.Input = bytes.NewReader(s.stdin)
	}
	ended, err := proc.Run(ctx, cmd)
	switch {
	case err == nil:
	case ctx.Err() != nil && errors.Is(err, ctx.Err()): // it was not started any more
		return runResult{}, fmt.Errorf("%s: %w", what, err)
	case errors.Is(err, syscall.ENOEXEC):
		return runResult{}, fmt.Errorf("%s: %w: %w: %w", what, ErrStart, ErrDamaged, err)
	default:
		return runResult{}, fmt.Errorf("%s: %w: %w", what, ErrStart, err)
	}
	if ended.KillErr != nil {
		c.log.WarnErr("claude.run", logx.Code(ended.KillErr, "kill_failed"), "ending the process group failed", "cmd", what)
	}
	// First why it ended: past the limit or a cancel the signal is our own and
	// says nothing about the executable.
	if ended.Why != proc.ByItself {
		if ctx.Err() != nil {
			return runResult{}, fmt.Errorf("%s: %w", what, ctx.Err())
		}
		c.log.Warn("claude.run", "no_answer", "no answer in time; its process group was ended", "cmd", what, "limit", s.timeout.String())
		return runResult{}, fmt.Errorf("%s: %w within %s", what, ErrNoAnswer, s.timeout)
	}
	switch {
	case ended.Signal == syscall.SIGKILL: // sent from elsewhere
		return runResult{}, fmt.Errorf("%s: ended by SIGKILL: %w: %w", what, ErrDamaged, ended.Err())
	case ended.Signal != 0:
		return runResult{}, fmt.Errorf("%s: ended by a signal: %w", what, ended.Err())
	case ended.Code < 0: // its end could not be read
		return runResult{}, fmt.Errorf("%s: %w", what, ended.Err())
	}
	c.log.Debug("claude.run", "run ended", "cmd", what, "exit", ended.Code, "ms", ended.Took.Milliseconds())
	return runResult{stdout: ended.Stdout, stderr: ended.Stderr, code: ended.Code}, nil
}

// describe names a run for logs and errors: the executable's name and the
// arguments.
func (c *CLI) describe(args []string) string {
	return strings.Join(append([]string{filepath.Base(c.exe)}, args...), " ")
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
