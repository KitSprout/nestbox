//go:build darwin

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

// startPTY starts cmd on a new pseudo-terminal of the given width, in a
// session of its own with the terminal as its controlling one, and returns
// the terminal's master end.
func startPTY(cmd *exec.Cmd, columns int) (*os.File, error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	fd := m.Fd()
	for _, req := range []uintptr{syscall.TIOCPTYGRANT, syscall.TIOCPTYUNLK} {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, 0); e != 0 {
			m.Close()
			return nil, e
		}
	}
	var name [128]byte
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCPTYGNAME, uintptr(unsafe.Pointer(&name[0]))); e != 0 {
		m.Close()
		return nil, e
	}
	n := bytes.IndexByte(name[:], 0)
	if n <= 0 {
		m.Close()
		return nil, errors.New("no pseudo-terminal name")
	}
	s, err := os.OpenFile(string(name[:n]), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		m.Close()
		return nil, err
	}
	defer s.Close()
	if columns > 0 {
		ws := struct{ rows, cols, x, y uint16 }{40, uint16(columns), 0, 0}
		_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, s.Fd(), syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(&ws)))
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = s, s, s
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		m.Close()
		return nil, err
	}
	return m, nil
}
