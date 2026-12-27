//go:build darwin

package keeper

import (
	"errors"

	"golang.org/x/sys/unix"
)

// waitExited blocks until the child pid has ended, without reaping it (a
// kqueue NOTE_EXIT): until the supervisor reaps it, neither its pid nor its
// process group's id can be given to another process. A child that already
// ended is a zombie, which kqueue does not find (ESRCH): it has ended too.
func waitExited(pid int) error {
	kq, err := unix.Kqueue()
	if err != nil {
		return err
	}
	defer unix.Close(kq)
	change := []unix.Kevent_t{{Ident: uint64(pid), Filter: unix.EVFILT_PROC, Flags: unix.EV_ADD | unix.EV_ONESHOT, Fflags: unix.NOTE_EXIT}}
	out := make([]unix.Kevent_t, 1)
	for {
		n, err := unix.Kevent(kq, change, out, nil)
		switch {
		case errors.Is(err, unix.EINTR):
			continue
		case errors.Is(err, unix.ESRCH):
			return nil
		case err != nil:
			return err
		case n > 0 && out[0].Flags&unix.EV_ERROR != 0:
			if unix.Errno(out[0].Data) == unix.ESRCH {
				return nil
			}
			return unix.Errno(out[0].Data)
		case n > 0:
			return nil
		}
	}
}
