package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/switchlog"
)

// What the driver of a switch runs of the new version's program.
const (
	saveData    = "backup"
	convertData = "convert"
)

// childOutputWait is how long the output of an ended child is still read, for
// one whose own child keeps it open.
const childOutputWait = 2 * time.Second

// switchChild is one run of `nestbox switch backup` or `nestbox switch
// convert`, by the contract that two versions of nestbox keep with each
// other: the program of the version that is placed, in the data location, in
// a process group of its own, with a pipe as its input on which nothing comes
// and whose other end only this process holds, so that the child ends when its
// driver does. Exit 0 is done; anything else, and no end within the limit, is
// a failure.
type switchChild struct {
	exe     string // the placed executable
	what    string // saveData or convertData
	journal string // the journal's absolute path
	dir     string // the data location
	env     []string
	clk     clock.Clock
	// said gets each line the child writes on either stream.
	said func(line string)
}

// run runs the child to its end. The error of one that failed ends in the last
// line of its error output.
func (c switchChild) run(ctx context.Context) error {
	in, hold, err := os.Pipe()
	if err != nil {
		return err
	}
	defer hold.Close()
	cmd := exec.Command(c.exe, "switch", c.what, "--journal", c.journal)
	cmd.Dir, cmd.Env, cmd.Stdin = c.dir, c.env, in
	out, errOut := &lineWriter{said: c.said}, &lineWriter{said: c.said}
	cmd.Stdout, cmd.Stderr = out, errOut
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = childOutputWait
	limit := c.clk.NewTimer(switchlog.ConvertLimit) // it counts from before the start
	defer limit.Stop()
	err = cmd.Start()
	in.Close()
	if err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err = <-ended:
	case <-limit.C():
		c.kill(cmd)
		<-ended
		err = fmt.Errorf("it did not end within %d minutes", int(switchlog.ConvertLimit/time.Minute))
	case <-ctx.Done():
		c.kill(cmd)
		<-ended
		return ctx.Err()
	}
	out.end()
	errOut.end()
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return fmt.Errorf("%w (%s)", errSignalled, ws.Signal())
		}
		if last := errOut.lastLine(); last != "" {
			return errors.New(last)
		}
	}
	return err
}

// errSignalled: a signal that this process did not send ended the child, as
// when the host shuts down. It says nothing against the version.
var errSignalled = errors.New("it was ended by a signal")

// childCode is the code of a switch whose child failed with err.
func childCode(err error) string {
	if errors.Is(err, errSignalled) {
		return switchlog.CodeCutOff
	}
	return switchlog.CodeOf(err.Error())
}

func (c switchChild) kill(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

// lineWriter gives on what is written to it line by line and keeps the last.
type lineWriter struct {
	mu   sync.Mutex
	said func(string)
	rest strings.Builder
	last string
}

var _ io.Writer = (*lineWriter)(nil)

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, b := range p {
		if b == '\n' {
			w.line()
			continue
		}
		w.rest.WriteByte(b)
	}
	return len(p), nil
}

// line gives on the line that is whole; one of spaces is dropped.
func (w *lineWriter) line() {
	l := strings.TrimSpace(w.rest.String())
	w.rest.Reset()
	if l == "" {
		return
	}
	w.last = l
	if w.said != nil {
		w.said(l)
	}
}

func (w *lineWriter) end() { w.mu.Lock(); defer w.mu.Unlock(); w.line() }

func (w *lineWriter) lastLine() string { w.mu.Lock(); defer w.mu.Unlock(); return w.last }
