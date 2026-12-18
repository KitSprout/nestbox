package proc

import (
	"os"
	"os/exec"
	"syscall"
)

// StartPTY starts cmd on a new pseudo-terminal as the leader of a new
// session (and so of its own process group) with the terminal as its
// controlling terminal and its standard input, output and error. It returns
// the terminal's master end, which the caller reads and closes.
func StartPTY(cmd *exec.Cmd) (*os.File, error) {
	master, slave, err := OpenPTY()
	if err != nil {
		return nil, err
	}
	defer slave.Close()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
	cmd.SysProcAttr.Setctty = true
	cmd.SysProcAttr.Ctty = 0 // the child's standard input
	if err := cmd.Start(); err != nil {
		master.Close()
		return nil, err
	}
	return master, nil
}
