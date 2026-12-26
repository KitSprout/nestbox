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

	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

// noSpaceWords are in the last line of a command's error output when it failed
// for a full disk; the system's own error reads so too.
const noSpaceWords = "no space left on device"

// detailMax is the most of a failure's text that goes into the journal.
const detailMax = 1000

// runTarget runs `<exe> switch <verb> --journal <path>`, by which another
// version saves or converts the stored data. The command runs in a process
// group of its own; its standard input is a pipe whose other end only this
// process holds, so it ends when the keeper is gone. Its output goes into the
// keeper's log. It has failed when it exits with anything but 0 or has not
// ended within the limit; then, and when ctx ends, it is killed with its group.
// Ended by a signal of someone else's, it was cut off.
func (k *keeper) runTarget(ctx context.Context, exe, verb string) error {
	fail := func(err error) error {
		if strings.Contains(strings.ToLower(err.Error()), noSpaceWords) {
			return logx.Code(err, switchlog.CodeNoSpace)
		}
		return logx.Code(err, switchlog.CodeConvertFailed)
	}
	log := k.log.With("verb", verb, "exe", exe)
	var files []*os.File
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	pipe := func() (r, w *os.File, err error) {
		if r, w, err = os.Pipe(); err == nil {
			files = append(files, r, w)
		}
		return r, w, err
	}
	in, _, err := pipe() // the end that is written to closes when this returns, or with this process
	if err != nil {
		return fail(err)
	}
	outR, outW, err := pipe()
	if err != nil {
		return fail(err)
	}
	errR, errW, err := pipe()
	if err != nil {
		return fail(err)
	}
	cmd := exec.Command(exe, "switch", verb, "--journal", k.cfg.Layout.SwitchJournal())
	cmd.Dir, cmd.Env = k.cfg.Layout.Data, os.Environ()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, outW, errW
	cmd.SysProcAttr = proc.NewGroup(nil)
	limit := k.clk.NewTimer(switchlog.ConvertLimit)
	defer limit.Stop()
	if err := cmd.Start(); err != nil {
		return fail(err)
	}
	in.Close()
	outW.Close()
	errW.Close()
	pid := cmd.Process.Pid
	log = log.With("pid", pid)
	log.Info("switch.run", "Running the other version's command.")

	var last lastLine
	copied := make(chan struct{})
	go func() {
		var both sync.WaitGroup
		both.Go(func() { copyLines(outR, log, nil) })
		both.Go(func() { copyLines(errR, log, &last) })
		both.Wait()
		close(copied)
	}()
	exited := make(chan struct{})
	var werr error
	reaped := false
	go func() {
		defer close(exited)
		if err := waitExited(pid); err != nil { // its end cannot be seen beforehand
			werr, reaped = cmd.Wait(), true
		}
	}()
	var cut error
	select {
	case <-exited:
	case <-limit.C():
		cut = fmt.Errorf("nestbox switch %s had not ended after %s", verb, switchlog.ConvertLimit)
	case <-ctx.Done():
		cut = ctx.Err()
	}
	if cut != nil {
		_ = k.procs.KillGroup(pid, syscall.SIGKILL)
		<-exited
	}
	if !reaped {
		// Whatever is left of its group goes while the command is not reaped
		// yet: the group's id cannot be another's.
		_ = k.procs.KillGroup(pid, syscall.SIGKILL)
		werr = cmd.Wait()
	}
	waitGroupGone(k.os, pid, groupGoneWait)
	drain := k.os.NewTimer(outputDrainWait)
	defer drain.Stop()
	select {
	case <-copied:
	case <-drain.C():
	}
	log.Info("switch.ran", "The other version's command ended.", "exit", exitErrText(werr))
	switch {
	case cut != nil:
		return fail(cut)
	case werr != nil && signaled(cmd):
		// Not by this keeper: a host that shuts down ends every process of its
		// service. That says nothing against the version.
		return logx.Code(fmt.Errorf("nestbox switch %s was ended by a signal: %s", verb, exitErrText(werr)), switchlog.CodeCutOff)
	case werr != nil:
		if line := last.get(); line != "" {
			return fail(errors.New(line))
		}
		return fail(fmt.Errorf("nestbox switch %s ended with %s", verb, exitErrText(werr)))
	}
	return nil
}

// signaled says whether a command that was waited for was ended by a signal.
func signaled(cmd *exec.Cmd) bool {
	ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled()
}

// lastLine is the last line that says anything.
type lastLine struct {
	mu   sync.Mutex
	text string
}

func (l *lastLine) set(s string) {
	if s = strings.TrimSpace(s); s != "" {
		l.mu.Lock()
		l.text = s
		l.mu.Unlock()
	}
}

func (l *lastLine) get() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text
}

// copyLines writes each line of r into the log, the last one into last too.
func copyLines(r io.Reader, log *logx.Logger, last *lastLine) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		log.Info("switch.output", "The other version's command wrote a line.", "line", sc.Text())
		if last != nil {
			last.set(sc.Text())
		}
	}
	_, _ = io.Copy(io.Discard, r) // after a line too long to take
}

// oneLine is s as one line of at most detailMax bytes.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > detailMax {
		s = strings.ToValidUTF8(s[:detailMax], "")
	}
	return s
}
