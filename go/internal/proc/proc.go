// Package proc reads and controls processes: who is at the other end of a
// local socket, a process's facts and ancestors, whether one of them is
// Claude Code, process groups and signals, running a program to its end (Run,
// the one runner of nestbox's outside programs), running a command on a
// pseudo-terminal, reading the login shell's environment, and asking a new
// terminal's shell where a command is.
package proc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/clock"
)

// Info describes one process. When its command line cannot be read (the
// system shows it only to the process's own user; a process starting or
// ending may not have one), ArgsErr says why and Args (and on macOS Exe) are
// empty: empty then means unknown, not "runs nothing in particular". On
// Linux Exe may also be empty for another user's process whose Args were
// read.
type Info struct {
	PID, PPID, PGID, UID int
	// Start is what the host's clock said when the process started. On Linux
	// it is worked out when this program first sees the process, so one that
	// started before the clock was set, and is first seen after, is off by as
	// much. Zero when it cannot be read.
	Start time.Time
	// Run names this start of the process, the same to every program and
	// also after the host's clock was set; "" when it cannot be read.
	Run string
	// Ended marks a process that has ended and whose parent has not taken
	// note of it yet: it keeps its pid and does nothing any more.
	Ended   bool
	Exe     string
	Args    []string
	ArgsErr error
}

// ErrNotFound means no process has that pid.
var ErrNotFound = errors.New("process not found")

// Proc is the process table and the signals nestbox sends. List returns
// processes without Exe and Args. Tests give a fake.
type Proc interface {
	Get(pid int) (Info, error)
	List() ([]Info, error)
	Signal(pid int, sig syscall.Signal) error
	KillGroup(pgid int, sig syscall.Signal) error
}

// System returns the operating system's process table.
func System() Proc { return system{} }

type system struct{}

func (system) Get(pid int) (Info, error) { return get(pid) }
func (system) List() ([]Info, error)     { return list() }

// Signal sends sig to one process; a process already gone is not an error.
func (system) Signal(pid int, sig syscall.Signal) error {
	if pid <= 0 {
		return errors.New("refusing to signal a pid of zero or less")
	}
	if err := syscall.Kill(pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// KillGroup sends sig to every process of group pgid; a group already gone
// is not an error.
func (system) KillGroup(pgid int, sig syscall.Signal) error {
	if pgid <= 1 {
		return errors.New("refusing to signal process group 1 or lower")
	}
	if err := syscall.Kill(-pgid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// NewGroup returns attr (a new one when nil) set to start the command as the
// leader of a new process group, so the group can be signalled as one.
func NewGroup(attr *syscall.SysProcAttr) *syscall.SysProcAttr {
	if attr == nil {
		attr = &syscall.SysProcAttr{}
	}
	attr.Setpgid = true
	return attr
}

// Ancestors returns pid's parent, grandparent and so on up to pid 1. It
// stops at a loop, and returns what it found with the error at a parent it
// cannot read.
func Ancestors(p Proc, pid int) ([]Info, error) {
	self, err := p.Get(pid)
	if err != nil {
		return nil, err
	}
	var out []Info
	seen := map[int]bool{pid: true}
	for next := self.PPID; next > 0 && !seen[next]; {
		seen[next] = true
		i, err := p.Get(next)
		if err != nil {
			return out, err
		}
		out = append(out, i)
		if next == 1 {
			break
		}
		next = i.PPID
	}
	return out, nil
}

// Children returns the processes whose parent is pid, with Exe and Args.
func Children(p Proc, pid int) ([]Info, error) {
	all, err := p.List()
	if err != nil {
		return nil, err
	}
	var out []Info
	for _, c := range all {
		if c.PPID != pid {
			continue
		}
		if full, err := p.Get(c.PID); err == nil {
			out = append(out, full)
		}
	}
	return out, nil
}

// Alive reports whether pid exists and started at start, so a pid the system
// has given to another program is never taken for ours.
func Alive(p Proc, pid int, start time.Time) bool {
	if pid <= 0 {
		return false
	}
	i, err := p.Get(pid)
	return err == nil && SameStart(i.Start, start)
}

// Is reports whether i, the process that has a recorded pid now, is the one
// that was recorded with start and run: by the name of its start where both
// have one, else by the start time, which two programs can read differently
// on Linux once the host's clock was set.
func (i Info) Is(start time.Time, run string) bool {
	if run != "" && i.Run != "" {
		return run == i.Run
	}
	return SameStart(i.Start, start)
}

// StartedAs reports whether i is the process whose start another program wrote down as text: on
// Linux the ticks since the boot, which no change of the host's clock touches, elsewhere the
// time as ps prints it. sure is false where text does not decide it: it has another form, or
// is another time, whose zone is not known.
func (i Info) StartedAs(text string) (is, sure bool) {
	if ticks, err := strconv.ParseInt(text, 10, 64); err == nil {
		_, at, ok := sinceBootOf(i.Run)
		return ok && at == ticks, ok
	}
	for _, zone := range []*time.Location{time.UTC, time.Local} {
		if at, err := time.ParseInLocation(time.ANSIC, text, zone); err == nil && at.Equal(i.Start.Truncate(time.Second)) {
			return true, true
		}
	}
	return false, false
}

// Before reports whether i started before a process that was recorded with
// start and run: by the time since the boot where both names of a start hold
// it, as on Linux, else by the start times, beyond their grain.
func (i Info) Before(start time.Time, run string) bool {
	boot, at, ok := sinceBootOf(i.Run)
	boot2, at2, ok2 := sinceBootOf(run)
	if ok && ok2 && boot == boot2 {
		return at < at2
	}
	return !i.Start.IsZero() && i.Start.Before(start) && !SameStart(i.Start, start)
}

// sinceBootOf reads the name of a start that holds the host's boot and the
// time since it.
func sinceBootOf(run string) (boot string, at int64, ok bool) {
	boot, ticks, ok := strings.Cut(run, ":")
	if !ok {
		return "", 0, false
	}
	at, err := strconv.ParseInt(ticks, 10, 64)
	return boot, at, err == nil
}

// SameStart reports whether two start times name the same process start; the
// systems report them to the second.
func SameStart(a, b time.Time) bool {
	d := a.Sub(b)
	return d > -time.Second && d < time.Second
}

// BackendID returns the backend session id (cse_…) in a Claude Code session
// process's command line, or "" when there is none.
func BackendID(args []string) string { return claudetext.BackendID(args) }

// IsClaude reports whether the process is Claude Code, by its executable and its
// arguments.
func IsClaude(i Info) bool { return claudetext.IsClaude(i.Exe, i.Args) }

// RemoteControls lists the processes that run a Remote Control server of Claude
// Code, with Exe and Args: the one search for them. Those of which skip says so are
// left out, by what List gives of them, before anything more of a process is read. One
// whose command line cannot be read is not among them, nor one that has ended.
func RemoteControls(p Proc, skip func(Info) bool) ([]Info, error) {
	all, err := p.List()
	if err != nil {
		return nil, err
	}
	var out []Info
	for _, i := range all {
		if i.Ended || skip(i) {
			continue
		}
		if full, err := p.Get(i.PID); err == nil && claudetext.IsServer(full.Exe, full.Args) {
			out = append(out, full)
		}
	}
	return out, nil
}

// MayBeClaude is IsClaude for deciding whether a caller runs under Claude
// Code: p is an ancestor of a caller running as user uid. An ancestor whose
// command line could not be read counts as Claude Code when it runs as the
// same user (or its user is unknown), and not when it runs as another user:
// the system never shows another user's command line (launchd, login and
// sshd run as root).
func MayBeClaude(p Info, uid int) bool {
	if p.ArgsErr == nil {
		return IsClaude(p)
	}
	return p.UID < 0 || p.UID == uid
}

// shellOutputWait bounds the wait for a shell's output once the shell has
// ended or been stopped: a program its startup files left running may hold
// the output open.
const shellOutputWait = 500 * time.Millisecond

// loginShellCommand prints the environment, NUL-separated so values may hold
// newlines.
const loginShellCommand = "env -0"

// LoginShellEnv runs shell as a login shell to print its environment and
// returns the NAME=value entries. ctx bounds the run; the caller sets its
// deadline on its clock.
func LoginShellEnv(ctx context.Context, shell string) ([]string, error) {
	if shell == "" {
		return nil, errors.New("no login shell")
	}
	ran, err := Run(ctx, Command{Path: shell, Args: []string{"-l", "-c", loginShellCommand},
		Stdout: Output{Keep: All}, OutputWait: shellOutputWait, Clock: clock.Real()})
	if err == nil {
		err = ran.Err() // an output still held open is no fault: the shell itself ended well
	}
	if err == nil && ran.Why != ByItself {
		err = ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("login shell %s: %w", shell, err)
	}
	var env []string
	for _, e := range bytes.Split(ran.Stdout, []byte{0}) {
		if i := bytes.IndexByte(e, '='); i > 0 {
			env = append(env, string(e))
		}
	}
	return env, nil
}

// TerminalLookPath runs shell as a log-in or a macOS terminal starts it,
// a login and interactive shell (`-l -i`, which bash, zsh, fish and the
// POSIX shells take), and returns the path `command -v name` gives there; "" with an
// error when none. The shell runs with env, no input, and in a session of
// its own with no terminal, so its startup files cannot touch the caller's
// terminal; what they print is passed over. ctx bounds the run; the caller
// sets its deadline on its clock.
func TerminalLookPath(ctx context.Context, shell string, env []string, name string) (string, error) {
	if shell == "" {
		return "", errors.New("no shell")
	}
	ran, err := Run(ctx, Command{Path: shell, Args: []string{"-l", "-i", "-c", "command -v " + name}, Env: env, Group: OwnSession,
		Stdout: Output{Keep: All}, OutputWait: shellOutputWait, Clock: clock.Real()})
	if ctx.Err() != nil {
		return "", fmt.Errorf("shell %s: %w", shell, ctx.Err())
	}
	// the last line that is a path to the name: startup files may print
	// before it, paths of their own too
	lines := strings.Split(strings.TrimSpace(string(ran.Stdout)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); filepath.IsAbs(l) && filepath.Base(l) == name {
			return l, nil
		}
	}
	switch {
	case err != nil: // it did not start
	case ran.Err() != nil:
		err = ran.Err()
	case ran.OutputErr != nil:
		err = ran.OutputErr
	default:
		err = errors.New("no path was given")
	}
	return "", fmt.Errorf("shell %s: %w", shell, err)
}
