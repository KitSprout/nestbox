package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"nestbox/internal/clock"
)

// selfTestEvent is the event the warden runs the hook program with to see
// that it starts and answers; the hook program contacts nothing for it and
// prints {"ok":true,"pv":<protocol>}.
const selfTestEvent = "SelfTest"

// killWait is how long after the self-test's process group was killed its
// output pipes are waited for.
const killWait = time.Second

// outputKept and errorKept bound what is read from the self-test's output
// and what an error quotes of its standard error.
const (
	outputKept = 64 << 10
	errorKept  = 4 << 10
	quoteMax   = 200
)

// selfTestAnswer is what the hook program prints for the self-test event.
type selfTestAnswer struct {
	OK bool `json:"ok"`
	PV int  `json:"pv"`
}

// selfTest runs the self-test of the nestbox version whose plugin is in
// dir: the /bin/sh line its hooks file gives every hook, with the event
// replaced by the self-test's, in a session of its own as Claude Code runs a
// hook, killed with that whole session at the limit. It passes (nil) when
// the line ends 0 having printed the self-test's answer; the error says what
// failed: the file, the line, the time limit, the exit status or the answer.
// A test that ctx stopped first is no result: its error wraps
// context.Canceled.
func selfTest(ctx context.Context, clk clock.Clock, dir string, limit time.Duration) error {
	argv, err := hookLine(dir)
	if err != nil {
		return err
	}
	argv[len(argv)-1] = selfTestEvent
	out, err := runSession(ctx, clk, argv, limit)
	if err != nil {
		return err
	}
	first, _, _ := strings.Cut(string(out), "\n")
	var a selfTestAnswer
	if err := json.Unmarshal([]byte(first), &a); err != nil || !a.OK || a.PV < 1 {
		return fmt.Errorf("the self-test's answer is not the self-test's: %q", quote(first))
	}
	return nil
}

// hookLine reads the command line of the plugin's hooks from its hooks file
// (the shell, -c, the script, the executable and the event): the first
// command entry of the plugin's events, in their order.
func hookLine(dir string) ([]string, error) {
	p := filepath.Join(dir, "hooks", "hooks.json")
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("reading the plugin's hooks file: %w", err)
	}
	var f struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Type    string   `json:"type"`
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s is not JSON: %w", p, err)
	}
	for _, ev := range HookEvents() {
		for _, g := range f.Hooks[ev] {
			for _, h := range g.Hooks {
				if h.Type != "command" {
					continue
				}
				if h.Command != Shell || len(h.Args) != 4 || h.Args[0] != "-c" {
					return nil, fmt.Errorf("%s: the %s entry is not the shell line (%q %q)", p, ev, h.Command, h.Args)
				}
				return append([]string{h.Command}, h.Args...), nil
			}
		}
	}
	return nil, fmt.Errorf("%s has no command entry", p)
}

// runSession runs argv as Claude Code runs a hook (in a session of its own,
// no input) and returns its output. At the limit, on clk, it kills the whole
// session, whatever the line started. A start failure, an exit status other
// than 0 and the limit are errors.
func runSession(ctx context.Context, clk clock.Clock, argv []string, limit time.Duration) ([]byte, error) {
	ctx, cancel := clock.WithTimeout(ctx, clk, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // the session leader's group: the line and what it started
	}
	cmd.WaitDelay = killWait
	stdout, stderr := &capped{max: outputKept}, &capped{max: errorKept}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return stdout.b.Bytes(), nil
	case errors.Is(context.Cause(ctx), context.DeadlineExceeded):
		return nil, fmt.Errorf("no answer within the time limit (%v)", limit)
	case ctx.Err() != nil:
		return nil, fmt.Errorf("stopped before it ended: %w", context.Canceled)
	case errors.As(err, &exit):
		return nil, fmt.Errorf("exit status %d: %s", exit.ExitCode(), quote(stderr.b.String()))
	}
	return nil, err
}

// capped keeps the first max bytes written to it.
type capped struct {
	b   bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.b.Len(); room > 0 {
		c.b.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// quote bounds a text from the line for an error (the warden's log, an
// event's text), cut on a character boundary.
func quote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= quoteMax {
		return s
	}
	n := quoteMax
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}

// warmLimit bounds warm: some systems check a newly written executable at
// its first start, which takes seconds under load.
const warmLimit = 15 * time.Second

// warm starts the executable the plugin in dir names once (`nestbox
// version`, its result ignored), so that the self-test that follows does not
// pay for the system's first-start check of a newly placed executable. It
// returns once the program ended or warmLimit passed.
func warm(ctx context.Context, clk clock.Clock, dir string) {
	argv, err := hookLine(dir)
	if err != nil {
		return
	}
	_, _ = runSession(ctx, clk, []string{argv[3], "version"}, warmLimit)
}
