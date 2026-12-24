package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// yesPrompt ends a yes/no question the program asks; menuPrompt is in the
// last line of a menu, which Cmd.Keys are typed into; loginPrompt ends the
// request for a login code, which the run never answers.
var (
	yesPrompt   = regexp.MustCompile(`\[y/N\] $`)
	menuPrompt  = regexp.MustCompile(`Esc cancel`)
	loginPrompt = regexp.MustCompile(`(?m)(^Code: |Paste the code the page shows[^\n]*: )$`)
)

// realRunner starts real processes; its files go to dir.
type realRunner struct {
	dir   string
	clock Clock
	mu    sync.Mutex
	n     int
}

func (r *realRunner) files() (out, errf, pid, status string, err error) {
	r.mu.Lock()
	r.n++
	n := r.n
	r.mu.Unlock()
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return "", "", "", "", err
	}
	base := filepath.Join(r.dir, fmt.Sprintf("cmd-%03d", n))
	return base + ".out", base + ".err", base + ".pid", base + ".exit", nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Run starts c and returns what it did; res is named so that the deferred
// duration lands in the result returned.
func (r *realRunner) Run(ctx context.Context, c Cmd) (res Result) {
	res = Result{Code: -1, Started: r.clock.Now()}
	defer func() { res.Took = r.clock.Now().Sub(res.Started) }()
	if !c.Detached && !c.Terminal {
		r.direct(ctx, c, &res)
		return res
	}
	out, errf, pidf, status, err := r.files()
	if err != nil {
		res.Problem = "its output files could not be made: " + err.Error()
		return res
	}
	// A subshell starts the command in the background and ends at once, so
	// the system adopts it: no process of this run, and no Claude Code that
	// runs this tool, is among its ancestors. Its exit status goes to a file
	// the foreground shell waits for.
	stdin, stdout := "</dev/null >"+shellQuote(out), ""
	if c.Terminal {
		stdin = "</dev/tty"
	}
	line := `( ( "$0" "$@" ` + stdin + stdout + ` 2>` + shellQuote(errf) + ` & echo $! >` + shellQuote(pidf) +
		`; wait $!; echo $? >` + shellQuote(status) + ` ) & ); while [ ! -s ` + shellQuote(status) + ` ]; do sleep 0.05; done`
	tctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	cmd := exec.CommandContext(tctx, "/bin/sh", append([]string{"-c", line}, c.Args...)...)
	cmd.Env, cmd.Dir = c.Env, c.Dir
	var shown string
	if c.Terminal {
		shown = r.onTerminal(tctx, cmd, c, pidf, &res)
	} else if err := cmd.Run(); err != nil && tctx.Err() == nil {
		res.Problem = "the shell that starts it failed: " + err.Error()
	}
	if tctx.Err() != nil && res.Problem == "" {
		res.Problem = fmt.Sprintf("it did not end within %s and was stopped", c.Timeout)
	}
	if res.Problem != "" {
		stopPID(pidf)
	}
	if c.Terminal {
		res.Stdout = shown
	} else {
		b, _ := os.ReadFile(out)
		res.Stdout = string(b)
	}
	b, _ := os.ReadFile(errf)
	res.Stderr = string(b)
	if s, err := os.ReadFile(status); err == nil && res.Problem == "" {
		if n, err := strconv.Atoi(strings.TrimSpace(string(s))); err == nil {
			res.Code = n
		}
	}
	return res
}

// onTerminal runs the shell on a pseudo-terminal, answers yes to each
// question and returns what the terminal showed, escape codes and all.
func (r *realRunner) onTerminal(ctx context.Context, cmd *exec.Cmd, c Cmd, pidf string, res *Result) string {
	tty, err := startPTY(cmd, c.Columns)
	if err != nil {
		res.Problem = "the pseudo-terminal could not be started: " + err.Error()
		return ""
	}
	defer tty.Close()
	var mu sync.Mutex
	var shown bytes.Buffer
	answered, problem, keys := 0, "", c.Keys
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		from := 0 // where the text not yet answered starts
		for {
			n, err := tty.Read(buf)
			mu.Lock()
			shown.Write(buf[:n])
			rest := shown.Bytes()[from:]
			switch {
			case yesPrompt.Match(rest):
				_, _ = tty.Write([]byte("y\n"))
				answered++
				from = shown.Len()
			case keys != "" && menuPrompt.Match(rest):
				_, _ = tty.Write([]byte(keys))
				keys = ""
				from = shown.Len()
			case loginPrompt.Match(rest):
				problem = "it asked for a login code: Claude Code is not logged in; the run types none"
				stopPID(pidf)
				from = shown.Len()
			}
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	_ = cmd.Wait()
	t := time.NewTimer(2 * time.Second)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}
	mu.Lock()
	defer mu.Unlock()
	res.Answered = answered
	if problem != "" {
		res.Problem = problem
	}
	return shown.String()
}

// direct runs a command as a child of this process, streams apart.
func (r *realRunner) direct(ctx context.Context, c Cmd, res *Result) {
	tctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	var out, errb bytes.Buffer
	cmd := exec.CommandContext(tctx, c.Args[0], c.Args[1:]...)
	cmd.Env, cmd.Dir = c.Env, c.Dir
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	res.Stdout, res.Stderr = out.String(), errb.String()
	var ee *exec.ExitError
	switch {
	case tctx.Err() != nil:
		res.Problem = fmt.Sprintf("it did not end within %s and was stopped", c.Timeout)
	case errors.As(err, &ee):
		res.Code = ee.ExitCode()
	case err != nil:
		res.Problem = "it could not be started: " + err.Error()
	default:
		res.Code = 0
	}
}

// stopPID ends the process whose id the file holds: TERM, then KILL.
func stopPID(pidf string) {
	b, err := os.ReadFile(pidf)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	time.Sleep(2 * time.Second)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
