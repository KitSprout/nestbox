package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// script writes a shell script standing in for a program.
func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "prog")
	must(t, os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755))
	return p
}

func onMac(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the runner's terminal is macOS only")
	}
}

// A detached command's streams come apart with its exit code, and its
// parent is adopted by the system: no process of the run is its ancestor.
func TestADetachedCommandIsOutsideTheRunsTree(t *testing.T) {
	onMac(t)
	exe := script(t, `echo "out $1"; echo "err" >&2; ps -o ppid= -p $PPID | tr -d ' '; exit 3`)
	r := (&realRunner{dir: t.TempDir(), clock: realClock{}}).Run(context.Background(),
		Cmd{Args: []string{exe, "a b"}, Env: os.Environ(), Detached: true, Timeout: 20 * time.Second})
	if r.Code != 3 || r.Problem != "" {
		t.Fatalf("exit %d, problem %q", r.Code, r.Problem)
	}
	lines := strings.Split(strings.TrimSpace(r.Stdout), "\n")
	if lines[0] != "out a b" || r.Stderr != "err\n" {
		t.Fatalf("stdout %q stderr %q", r.Stdout, r.Stderr)
	}
	if lines[len(lines)-1] != "1" {
		t.Errorf("the command's parent's parent is %s, not the system", lines[len(lines)-1])
	}
}

// On a terminal, each [y/N] question is answered yes; standard error stays
// apart and the window has the given width.
func TestATerminalCommandIsAnsweredYes(t *testing.T) {
	hasTerminal(t)
	exe := script(t, `[ -t 0 ] && [ -t 1 ] || exit 9
echo "width $(stty size </dev/tty | cut -d' ' -f2)"
printf 'First? [y/N] '; read a; echo "got $a"
printf 'Second? [y/N] '; read b; echo "got $b"
echo "to stderr" >&2
exit 0`)
	r := (&realRunner{dir: t.TempDir(), clock: realClock{}}).Run(context.Background(),
		Cmd{Args: []string{exe}, Env: os.Environ(), Terminal: true, Detached: true, Columns: 97, Timeout: 20 * time.Second})
	out := stripEscapes(r.Stdout)
	if r.Code != 0 || r.Answered != 2 || strings.Count(out, "got y") != 2 {
		t.Fatalf("exit %d, answered %d, problem %q\n%q", r.Code, r.Answered, r.Problem, out)
	}
	if !strings.Contains(out, "width 97") {
		t.Errorf("the window: %q", out)
	}
	if r.Stderr != "to stderr\n" || strings.Contains(out, "to stderr") {
		t.Errorf("standard error not apart: %q / %q", r.Stderr, out)
	}
}

// A request for a login code is never answered: the command is stopped and
// the result says why.
func TestALoginCodeRequestStopsTheCommand(t *testing.T) {
	hasTerminal(t)
	exe := script(t, `printf 'Not logged in to Claude. Open this address, log in, and paste the code:\n  https://example.invalid\nCode: '; read c; echo "typed $c"; exit 0`)
	r := (&realRunner{dir: t.TempDir(), clock: realClock{}}).Run(context.Background(),
		Cmd{Args: []string{exe}, Env: os.Environ(), Terminal: true, Detached: true, Timeout: 30 * time.Second})
	if !strings.Contains(r.Problem, "login code") || strings.Contains(r.Stdout, "typed") {
		t.Fatalf("problem %q, output %q", r.Problem, r.Stdout)
	}
}

// A command that runs past its time is stopped.
func TestACommandPastItsTimeIsStopped(t *testing.T) {
	onMac(t)
	exe := script(t, `sleep 30`)
	start := time.Now()
	r := (&realRunner{dir: t.TempDir(), clock: realClock{}}).Run(context.Background(),
		Cmd{Args: []string{exe}, Env: os.Environ(), Detached: true, Timeout: time.Second})
	if !strings.Contains(r.Problem, "did not end within 1s") || r.Code != -1 {
		t.Fatalf("problem %q exit %d", r.Problem, r.Code)
	}
	if time.Since(start) > 15*time.Second {
		t.Errorf("took %s", time.Since(start))
	}
}

// A command run directly keeps its streams apart.
func TestADirectCommand(t *testing.T) {
	exe := script(t, `echo out; echo err >&2; exit 4`)
	r := (&realRunner{dir: t.TempDir(), clock: realClock{}}).Run(context.Background(),
		Cmd{Args: []string{exe}, Env: os.Environ(), Timeout: 10 * time.Second})
	if r.Code != 4 || r.Stdout != "out\n" || r.Stderr != "err\n" {
		t.Fatalf("%+v", r)
	}
}

// A command's duration is what it took.
func TestACommandsDurationIsRecorded(t *testing.T) {
	exe := script(t, `sleep 0.3`)
	r := (&realRunner{dir: t.TempDir(), clock: realClock{}}).Run(context.Background(),
		Cmd{Args: []string{exe}, Env: os.Environ(), Timeout: 10 * time.Second})
	if r.Took < 300*time.Millisecond {
		t.Fatalf("took %s", r.Took)
	}
}
