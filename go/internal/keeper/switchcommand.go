package keeper

import (
	"bufio"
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
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/switching"
)

// switchCommand runs `<version's executable> switch <what> --journal <path>`
// and waits for its end: in the data location, with this keeper's environment,
// in a process group of its own, its output line by line in the keeper's log.
// Its standard input is a pipe on which nothing comes and whose other end only
// this keeper holds, so the command sees it close when the keeper is gone and
// ends. Anything but exit 0 has failed, and so has a command that is still
// there after switchConvertLimit. When it returns, for whatever reason, the
// command and its group have ended.
func (k *keeper) switchCommand(ctx context.Context, j *switching.Journal, version, what string) error {
	if err := k.checkTarget(version); err != nil {
		return failedAs(switching.CodeFileRefused, err)
	}
	log := k.switchLog(j).With("version", version, "command", what)
	cmd := exec.Command(k.cfg.Layout.NestboxExe(version), "switch", what, "--journal", k.cfg.Layout.SwitchJournal())
	cmd.Dir = k.cfg.Layout.Data
	cmd.Env = os.Environ()
	cmd.SysProcAttr = proc.NewGroup(nil)
	c, err := startSwitchCommand(cmd, log)
	if err != nil {
		return switchCommandFailed(fmt.Errorf("the command switch %s of version %s cannot be started: %w", what, version, err), "")
	}
	pid := cmd.Process.Pid
	log.Info("keeper.switch.command", "A command of the switch started.", "command_pid", pid)
	began := k.clk.Now()
	limit := k.clk.NewTimer(scaled(switchConvertLimit, k.cfg.TimerScale))
	defer limit.Stop()
	ended := make(chan error, 1)
	go func() { ended <- waitExited(pid) }()
	late, lost := false, false
	select {
	case err := <-ended:
		if lost = err != nil; lost {
			log.WarnErr("keeper.switch.command", logx.Code(err, "wait_failed"), "The command cannot be waited for; ending it.", "command_pid", pid)
		}
	case <-ctx.Done():
	case <-limit.C():
		late = true
	}
	// Its group ends before the command is reaped, while the group's id cannot
	// be another's.
	_ = k.procs.KillGroup(pid, syscall.SIGKILL)
	err = cmd.Wait()
	waitGroupGone(k.os, pid, groupGoneWait)
	last := c.close(k)
	took := k.clk.Now().Sub(began)
	if err != nil && ctx.Err() == nil && !late && !lost && endedBySignal(err) {
		// Not this keeper's signal. The system service manager's stop reaches
		// the command too, maybe before this keeper: that is no failure.
		if clock.Sleep(ctx, k.clk, switchStopWait) == nil {
			log.Warn("keeper.switch.command", "ended_by_signal", "The command was ended by a signal that is not this keeper's.", "command_pid", pid, "exit", exitErrText(err))
			err = fmt.Errorf("switch %s of version %s: %w", what, version, err)
			if last != "" {
				err = fmt.Errorf("%w: %s", err, last)
			}
			return failedAs(switching.CodeCutOff, err)
		}
	}
	switch {
	case ctx.Err() != nil:
		log.Info("keeper.switch.command", "The keeper is stopping; the command was ended.", "command_pid", pid)
		return ctx.Err()
	case late:
		log.Warn("keeper.switch.command", "limit_passed", "The command did not end in time and was ended with its group.", "command_pid", pid, "took", took)
		err = fmt.Errorf("switch %s of version %s did not end within %d minutes", what, version, int(switchConvertLimit/time.Minute))
		if last != "" {
			err = fmt.Errorf("%w: %s", err, last)
		}
		return switchCommandFailed(err, "")
	case err != nil:
		log.Warn("keeper.switch.command", "command_failed", "The command failed.", "command_pid", pid, "exit", exitErrText(err), "took", took)
		return switchCommandFailed(fmt.Errorf("switch %s of version %s: %w", what, version, err), last)
	}
	log.Info("keeper.switch.command", "The command ended.", "command_pid", pid, "took", took)
	return nil
}

// switchStopWait is how long the keeper waits, after a command was ended by a
// signal it did not send, for its own stop.
const switchStopWait = 2 * time.Second

func endedBySignal(err error) bool {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return false
	}
	ws, ok := ee.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled()
}

// switchCommandFailed is the failure of a command: last, the last line of its
// error output, tells it, or err where it wrote none. A full disk is known by
// the system's own words for it.
func switchCommandFailed(err error, last string) error {
	if last == "" {
		last = err.Error()
	}
	code := switching.CodeConvertFailed
	if errors.Is(err, syscall.ENOSPC) || strings.Contains(last, syscall.ENOSPC.Error()) {
		code = switching.CodeNoSpace
	}
	return &stageError{code: code, detail: last}
}

// switchPipes are this keeper's ends of a running command's pipes.
type switchPipes struct {
	in, out, err *os.File
	copied       chan struct{} // closed once both outputs are read to their end

	mu   sync.Mutex
	last string // the last line of the error output that is not blank
}

// startSwitchCommand starts cmd on its pipes. All ends are close-on-exec, so
// no service or warden started meanwhile holds one.
func startSwitchCommand(cmd *exec.Cmd, log *logx.Logger) (*switchPipes, error) {
	var files []*os.File
	closeAll := func(fs ...*os.File) {
		for _, f := range fs {
			f.Close()
		}
	}
	for range 3 {
		r, w, err := os.Pipe()
		if err != nil {
			closeAll(files...)
			return nil, err
		}
		files = append(files, r, w)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = files[0], files[3], files[5]
	c := &switchPipes{in: files[1], out: files[2], err: files[4], copied: make(chan struct{})}
	if err := cmd.Start(); err != nil {
		closeAll(files...)
		return nil, err
	}
	closeAll(files[0], files[3], files[5])
	log = log.With("command_pid", cmd.Process.Pid)
	var wg sync.WaitGroup
	read := func(f *os.File, name string, line func(string)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			readLines(f, func(s string) {
				log.Info("keeper.switch.output", "A command of the switch wrote a line to its output.", "stream", name, "line", s)
				line(s)
			})
		}()
	}
	read(c.out, "stdout", func(string) {})
	read(c.err, "stderr", func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			c.mu.Lock()
			c.last = s
			c.mu.Unlock()
		}
	})
	go func() { wg.Wait(); close(c.copied) }()
	return c, nil
}

// close waits a little for the ended command's last output, closes the pipes
// and returns the last line of its error output.
func (c *switchPipes) close(k *keeper) string {
	drain := k.os.NewTimer(outputDrainWait)
	defer drain.Stop()
	select {
	case <-c.copied:
	case <-drain.C():
	}
	c.in.Close()
	c.out.Close()
	c.err.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

// switchLineBytes bounds one line of a command's output; a longer one is read
// on and its rest left out, so the command never waits for its output.
const switchLineBytes = 64 << 10

func readLines(r io.Reader, line func(string)) {
	br := bufio.NewReaderSize(r, switchLineBytes)
	for rest := false; ; {
		b, more, err := br.ReadLine()
		if err != nil {
			return
		}
		if !rest {
			line(string(b))
		}
		rest = more
	}
}
