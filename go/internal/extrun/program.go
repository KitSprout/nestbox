// Package extrun is the run of an extension's program as the warden answered it: what is
// asked for (RunArgs), the answer (RunReply), and the program started and waited for with
// what it printed. Whether a run may be is judged by the module extensions.
package extrun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/proc"
)

// StopGrace is how long a program that is asked to end may take.
//
//nestbox:fixed ext_stop_grace
const StopGrace = 5 * time.Second

// Variables for the tests.
var (
	// outputMax bounds what is kept of a program's output.
	//
	//nestbox:fixed ext_output_max
	outputMax = 32 << 20
	// pipeGrace is how long after the program's end its output is still read,
	// when something it started holds it open.
	pipeGrace = time.Second
)

// Exit codes a program can give, as nestbox's; any other counts as 1.
const (
	ExitOffline = 6 // the outside cannot be reached
	ExitLater   = 7 // try again later
)

// Result is how a run ended.
type Result struct {
	Code   int // 0 to 3, 6 or 7
	Stdout []byte
	Stderr string
	// TimedOut says the run was ended at its Timeout, Stopped that it was
	// ended by its context.
	TimedOut, Stopped bool
	// KillErr says why what the program had started could not be ended with
	// it. Only the warden has a log for it; the command line and a session's
	// tool leave it, as the run itself ended as the rest says.
	KillErr error
}

// EnvPrefix starts every variable a program gets from nestbox.
const EnvPrefix = "NESTBOX_EXT_"

// FirstInPath is environ with dirs put first in its PATH.
func FirstInPath(environ, dirs []string) []string {
	if len(dirs) == 0 {
		return environ
	}
	out := slices.Clone(environ)
	front := strings.Join(dirs, string(os.PathListSeparator))
	for i, kv := range out {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			if v != "" {
				front += string(os.PathListSeparator) + v
			}
			out[i] = "PATH=" + front
			return out
		}
	}
	return append(out, "PATH="+front)
}

// Program is a program of an extension as whoever runs it starts it: what is run is
// worked out already, and nothing of the extension's files is read for it.
type Program struct {
	Name      string   // what an error calls it, as its manifest names it
	Args      []string // the program and its arguments
	Variables map[string]string
	Path      []string // the folders that come first in PATH
	Dir       string   // the working folder
	Environ   []string // the environment of who starts it

	// Stdin is the program's input; nil gives it none. Stdout nil keeps the
	// output for the Result. Stderr gets its messages; nil keeps them too.
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	// Apart runs the program in a process group of its own, so that it is
	// ended with all it started: for a query, and for a caller that is no
	// terminal. At a terminal an action stays in the caller's group, where it
	// can ask and hear Ctrl+C.
	Apart bool
	// Timeout ends the program; 0 never does.
	Timeout time.Duration
	Clock   clock.Clock
	// LookPath finds a program without a path; nil: in this process's PATH.
	LookPath func(name string) (string, error)
}

// Env is the program's environment.
func (p Program) Env() []string {
	var out []string
	for _, kv := range p.Environ {
		if !strings.HasPrefix(kv, EnvPrefix) {
			out = append(out, kv)
		}
	}
	out = FirstInPath(out, p.Path)
	for _, name := range slices.Sorted(maps.Keys(p.Variables)) {
		out = append(out, name+"="+p.Variables[name])
	}
	return out
}

// Do runs the program and waits for it. The error says why it did not start,
// or that it printed more than nestbox keeps.
func (p Program) Do(ctx context.Context) (Result, error) {
	path := p.Args[0]
	if p.LookPath != nil && !strings.Contains(path, "/") {
		at, err := p.LookPath(path)
		if err != nil {
			return Result{Code: 1}, err
		}
		path = at
	}
	c := proc.Command{Path: path, Args: p.Args[1:], Dir: p.Dir, Env: p.Env(), Group: proc.CallersGroup, Input: p.Stdin,
		Stdout: output(p.Stdout), Stderr: output(p.Stderr), Joined: p.Stdout != nil && p.Stdout == p.Stderr,
		Limit: p.Timeout, LimitSignal: syscall.SIGTERM, CancelSignal: syscall.SIGINT, Grace: StopGrace,
		OutputWait: pipeGrace, Clock: p.Clock}
	if p.Apart {
		c.Group = proc.OwnGroup
	}
	e, err := proc.Run(ctx, c)
	if err != nil {
		if errors.Is(err, ctx.Err()) { // stopped before it began
			return Result{Code: 1, Stopped: true}, nil
		}
		return Result{Code: 1}, fmt.Errorf("%s could not be started: %w", p.Name, fsx.Bare(err))
	}
	res := Result{Code: exitCode(e), Stdout: e.Stdout, Stderr: string(e.Stderr),
		TimedOut: e.Why == proc.AtLimit, Stopped: e.Why == proc.AtDeadline || e.Why == proc.Cancelled, KillErr: e.KillErr}
	if e.StdoutCut && res.Code == 0 {
		res.Code = 1
		return res, &OutputError{}
	}
	return res, nil
}

// output passes what a program writes on to w, or keeps it when w is nil.
func output(w io.Writer) proc.Output {
	if w == nil {
		return proc.Output{Keep: outputMax}
	}
	return proc.Output{To: w}
}

// OutputError says a program ran and printed more than nestbox keeps.
type OutputError struct{}

func (*OutputError) Error() string { return fmt.Sprintf("it printed more than %d MB", outputMax>>20) }

// exitCode is the program's exit code as nestbox's: one with no meaning of
// its own, an end by a signal or by nestbox, and an output that could not be
// passed on are 1.
func exitCode(e proc.Ended) int {
	switch {
	case e.Why != proc.ByItself, e.Code == 0 && e.OutputErr != nil && !errors.Is(e.OutputErr, proc.ErrOutputHeld):
		return 1
	case e.Code >= 0 && e.Code <= 3, e.Code == ExitOffline, e.Code == ExitLater:
		return e.Code
	}
	return 1
}

// Reason is what the program said on standard error, without the word error
// before it.
func (r Result) Reason() string {
	return strings.TrimPrefix(strings.TrimSpace(r.Stderr), "error: ")
}
