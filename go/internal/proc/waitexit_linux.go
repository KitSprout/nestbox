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

// exitedNow tells, without waiting, whether the child pid has ended. It asks the
// kernel and not the process table, which shows a program whose first thread has
// ended as ended while its other threads run on, and which may hide it.
func exitedNow(pid int) bool {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT|unix.WNOHANG, nil)
		switch {
		case err == nil:
			return info.Signo != 0
		case errors.Is(err, unix.ECHILD):
			return true // it is reaped
		case !errors.Is(err, unix.EINTR):
			i, err := get(pid)
			return err == nil && i.Ended
		}
	}
}

// bytesToRead asks how much is in a pipe.
const bytesToRead = unix.TIOCINQ
