package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Cmd is one command the run starts.
type Cmd struct {
	Args []string // the executable and its arguments
	Env  []string // the whole environment
	Dir  string
	// Terminal runs it on a pseudo-terminal (standard input and output),
	// with standard error kept apart, and answers yes to each [y/N]
	// question. Detached starts it outside this process's tree, as from a
	// person's terminal, so no Claude Code is among its ancestors.
	Terminal, Detached bool
	// Keys are typed on the terminal once, when a menu is shown.
	Keys    string
	Columns int
	Timeout time.Duration
}

// Result is what a command did.
type Result struct {
	Stdout, Stderr string
	Code           int // -1 when it did not end by itself
	Started        time.Time
	Took           time.Duration
	Answered       int // yes answers typed
	// Problem says why it did not run to its own end: it could not start,
	// ran out of time, or asked for a login code (which the run never types).
	Problem string
}

// Runner starts commands.
type Runner interface {
	Run(ctx context.Context, c Cmd) Result
}

// Launchd is the part of launchctl the run uses.
type Launchd interface {
	// Print is launchctl print of a target, read only; loaded is false when
	// launchctl knows no such service.
	Print(ctx context.Context, target string) (out string, loaded bool, err error)
	// Bootout and Bootstrap act on the instance's own service only.
	Bootout(ctx context.Context, target string) error
	Bootstrap(ctx context.Context, domain, plist string) error
}

// Processes reads the process table, read only.
type Processes interface {
	// Under lists, as "<pid> <command line>", the processes whose command
	// line names a path in one of roots.
	Under(ctx context.Context, roots []string) ([]string, error)
}

// realProcesses reads the table with ps.
type realProcesses struct{}

func (realProcesses) Under(ctx context.Context, roots []string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-axww", "-o", "pid=,command=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return linesUnder(string(out), roots), nil
}

// linesUnder keeps the lines of ps's output that name a path in one of
// roots.
func linesUnder(ps string, roots []string) []string {
	var found []string
	for _, ln := range strings.Split(ps, "\n") {
		ln = strings.TrimSpace(ln)
		for _, r := range roots {
			if strings.Contains(ln, r+"/") || strings.HasSuffix(ln, r) {
				found = append(found, ln)
				break
			}
		}
	}
	return found
}

// Clock is the time the run reads and waits on.
type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ownLabel is the form of a label the run may act on: the keeper's label
// with an install's id. The plain label of the account's default install,
// and anything else, is refused before launchctl is started.
var ownLabel = regexp.MustCompile(`^nestbox\.keeper\.[0-9a-f]{8}$`)

// checkOwnTarget refuses a target or definition file that is not of the
// form of the instance's own.
func checkOwnTarget(label string) error {
	if !ownLabel.MatchString(label) {
		return fmt.Errorf("refused to act on %q: only a system service named nestbox.keeper.<id> is the run's own", label)
	}
	return nil
}

// realLaunchd runs /bin/launchctl.
type realLaunchd struct{ clock Clock }

func (l realLaunchd) run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "/bin/launchctl", args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

func (l realLaunchd) Print(ctx context.Context, target string) (string, bool, error) {
	out, err := l.run(ctx, "print", target)
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return string(out), false, nil
	}
	if err != nil {
		return string(out), false, err
	}
	return string(out), true, nil
}

func (l realLaunchd) Bootout(ctx context.Context, target string) error {
	label := target[strings.LastIndexByte(target, '/')+1:]
	if err := checkOwnTarget(label); err != nil {
		return err
	}
	out, err := l.run(ctx, "bootout", target)
	if err != nil {
		return fmt.Errorf("launchctl bootout %s: %v: %s", target, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (l realLaunchd) Bootstrap(ctx context.Context, domain, plist string) error {
	base := plist[strings.LastIndexByte(plist, '/')+1:]
	if err := checkOwnTarget(strings.TrimSuffix(base, ".plist")); err != nil {
		return err
	}
	out, err := l.run(ctx, "bootstrap", domain, plist)
	if err != nil {
		return fmt.Errorf("launchctl bootstrap %s %s: %v: %s", domain, plist, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// fieldOf is the value of the first line of launchctl print's output that
// reads "<key> = value", leading blanks aside.
func fieldOf(out, key string) string {
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), key+" = "); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
