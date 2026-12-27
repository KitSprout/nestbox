//go:build linux

package proc

import (
	"errors"

	"golang.org/x/sys/unix"
)

// WaitExited blocks until the child pid has ended, without reaping it
// (waitid with WNOWAIT): until its parent reaps it, neither its pid nor its
// process group's id can be given to another process.
func WaitExited(pid int) error {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
