//go:build linux

package keeper

import (
	"errors"

	"golang.org/x/sys/unix"
)

// waitExited blocks until the child pid has ended, without reaping it
// (waitid with WNOWAIT): until the supervisor reaps it, neither its pid nor
// its process group's id can be given to another process.
func waitExited(pid int) error {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
