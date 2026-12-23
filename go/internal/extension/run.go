package extension

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/proc"
)

const (
	// QueryTimeout ends a query that gives no time of its own.
	QueryTimeout = 2 * time.Minute
	// StopGrace is how long a program that is asked to end may take.
	StopGrace = 5 * time.Second
	// outputMax bounds what is kept of a program's output.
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

// Callers, as a program is told.
const (
	ByUser    = "user"
	BySession = "session"
	ByNestbox = "nestbox" // for an item of the inbox
)

// Run is one run of an installed extension's command.
type Run struct {
	Ext     *Installed
	Command Command
	Values  Values
	Caller  string // ByUser, BySession or ByNestbox
	// Item are the variables that tell of the item it is run for, by their
	// names after NESTBOX_EXT_ITEM_.
	Item map[string]string
	// Folder and Session are the calling session's folder and address, when
	// they are known.
	Folder, Session string
	Dir             string   // the caller's working folder
	Environ         []string // the caller's environment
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

// Result is how a run ended.
type Result struct {
	Code   int // 0 to 3, 6 or 7
	Stdout []byte
	Stderr string
	// TimedOut says the run was ended at its Timeout, Stopped that it was
	// ended by its context.
	TimedOut, Stopped bool
}

// Limit is how long a command may run: a query its own time or the usual one,
// another command as long as it takes.
func (c Command) Limit() time.Duration {
	switch {
	case c.Kind != Query:
		return 0
	case c.Timeout > 0:
		return c.Timeout
	}
	return QueryTimeout
}

// Args is the command line of the run: the program, its first words, the
// options and, after --, the arguments. A program without a path is found in
// the environment's path first.
func (r Run) Args() []string {
	var out []string
	for i, w := range r.Command.Run {
		if strings.HasPrefix(w, "./") {
			w = filepath.Join(r.Ext.Dir, w)
		} else if p := inDirs(w, r.Ext.Env.Dirs(r.Ext.Dir)); i == 0 && !strings.Contains(w, "/") && p != "" {
			w = p
		}
		out = append(out, w)
	}
	for _, f := range r.Command.Flags {
		v, ok := r.Values.Flags[f.Name]
		switch {
		case !ok || f.Type == TypeSwitch && v != On:
		case f.Type == TypeSwitch:
			out = append(out, "--"+f.Name)
		default:
			out = append(out, "--"+f.Name, v)
		}
	}
	if len(r.Values.Args) > 0 {
		out = append(append(out, "--"), r.Values.Args...)
	}
	return out
}

// envPrefix starts every variable a program gets from nestbox.
const envPrefix = "NESTBOX_EXT_"

// Env is the environment of the run: the caller's, with the environment's
// path first in PATH, and what nestbox tells the program.
func (r Run) Env() []string {
	var out []string
	for _, kv := range r.Environ {
		if !strings.HasPrefix(kv, envPrefix) {
			out = append(out, kv)
		}
	}
	out = FirstInPath(out, r.Ext.Env.Dirs(r.Ext.Dir))
	set := func(name, value string) {
		out = append(out, envPrefix+strings.ToUpper(strings.ReplaceAll(name, "-", "_"))+"="+value)
	}
	set("NAME", r.Ext.Name)
	set("DIR", r.Ext.Dir)
	set("DATA", r.Ext.lay.ExtensionData(r.Ext.Name))
	set("CALLER", r.Caller)
	if r.Folder != "" {
		set("FOLDER", r.Folder)
	}
	if r.Session != "" {
		set("SESSION", r.Session)
	}
	for _, s := range r.Ext.Manifest.Settings {
		if v, ok := r.Ext.Value(s); s.Secret {
			set("SECRET_"+s.Key, v) // a program may write a token it obtains there
		} else if ok {
			set("SET_"+s.Key, v)
		}
	}
	for i, a := range r.Command.Args {
		if i < len(r.Values.Args) && !a.Many {
			set("ARG_"+a.Name, r.Values.Args[i])
		}
	}
	for name, v := range r.Values.Flags {
		set("ARG_"+name, v)
	}
	for name, v := range r.Item {
		set("ITEM_"+name, v)
	}
	return out
}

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

// kept keeps up to outputMax of what is written and drops the rest.
type kept struct {
	bytes.Buffer
	over bool
}

func (k *kept) Write(p []byte) (int, error) {
	if n := outputMax - k.Len(); n < len(p) {
		k.over = true
		k.Buffer.Write(p[:max(n, 0)])
		return len(p), nil
	}
	return k.Buffer.Write(p)
}

// Do runs the program and waits for it. The error says why it did not start,
// or that it printed more than nestbox keeps.
func (r Run) Do(ctx context.Context) (Result, error) {
	if err := fsx.EnsureDir(r.Ext.lay.ExtensionData(r.Ext.Name)); err != nil {
		return Result{Code: 1}, err
	}
	if slices.ContainsFunc(r.Ext.Manifest.Settings, func(s Setting) bool { return s.Secret }) {
		if err := fsx.EnsureDir(r.Ext.lay.ExtensionSecrets(r.Ext.Name)); err != nil {
			return Result{Code: 1}, err
		}
	}
	var out, errs kept
	args := r.Args()
	if r.LookPath != nil && !strings.Contains(args[0], "/") {
		p, err := r.LookPath(args[0])
		if err != nil {
			return Result{Code: 1}, err
		}
		args[0] = p
	}
	env := r.Env()
	var cmd *exec.Cmd
	err := proc.RetryBusy(ctx, r.Clock, func() error {
		cmd = exec.Command(args[0], args[1:]...)
		cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = r.Dir, env, r.Stdin, r.Stdout, r.Stderr
		if r.Stdout == nil {
			cmd.Stdout = &out
		}
		if r.Stderr == nil {
			cmd.Stderr = &errs
		}
		if r.Apart {
			cmd.SysProcAttr = proc.NewGroup(nil)
		}
		cmd.WaitDelay = pipeGrace
		return cmd.Start()
	})
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return Result{Code: 1}, fmt.Errorf("%s could not be started: %w", strings.TrimPrefix(r.Command.Run[0], "./"), err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	res := Result{}
	var limit <-chan time.Time
	if r.Timeout > 0 {
		t := r.Clock.NewTimer(r.Timeout)
		defer t.Stop()
		limit = t.C()
	}
	select {
	case err = <-ended:
	case <-limit:
		res.TimedOut = true
		err = r.stop(cmd, syscall.SIGTERM, ended)
	case <-ctx.Done():
		res.Stopped = true
		err = r.stop(cmd, syscall.SIGINT, ended)
	}
	res.Code = exitCode(cmd, err)
	res.Stdout, res.Stderr = out.Bytes(), errs.String()
	if res.TimedOut || res.Stopped {
		res.Code = 1
	}
	if out.over && res.Code == 0 {
		res.Code = 1
		return res, &OutputError{}
	}
	return res, nil
}

// OutputError says a program ran and printed more than nestbox keeps.
type OutputError struct{}

func (*OutputError) Error() string { return fmt.Sprintf("it printed more than %d MB", outputMax>>20) }

// stop asks the program to end and ends it, with all it started when it runs
// apart, once the grace is over.
func (r Run) stop(cmd *exec.Cmd, sig syscall.Signal, ended <-chan error) error {
	send := func(s syscall.Signal) { _ = proc.System().Signal(cmd.Process.Pid, s) }
	if r.Apart {
		send = func(s syscall.Signal) { _ = proc.System().KillGroup(cmd.Process.Pid, s) }
	}
	send(sig)
	t := r.Clock.NewTimer(StopGrace)
	defer t.Stop()
	select {
	case err := <-ended:
		if r.Apart {
			send(syscall.SIGKILL) // what it started and left
		}
		return err
	case <-t.C():
		send(syscall.SIGKILL)
		return <-ended
	}
}

// exitCode is the program's exit code as nestbox's: one with no meaning of
// its own, and an end by a signal, are 1.
func exitCode(cmd *exec.Cmd, err error) int {
	if cmd.ProcessState == nil {
		return 1
	}
	code := cmd.ProcessState.ExitCode()
	if code == 0 && err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return 1
	}
	if code >= 0 && code <= 3 || slices.Contains([]int{ExitOffline, ExitLater}, code) {
		return code
	}
	return 1
}

// NotAllowed is the refusal of an action a session runs without the user
// having allowed it.
func NotAllowed(name, command string) string {
	return fmt.Sprintf("'nestbox %s %s' is not allowed for Claude here; run 'nestbox extensions set %s' in a terminal to allow it",
		name, command, name)
}

// Reason is what the program said on standard error, without the word error
// before it.
func (r Result) Reason() string {
	return strings.TrimPrefix(strings.TrimSpace(r.Stderr), "error: ")
}
