//go:build linux

package proc

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// clockTicks is USER_HZ, 100 on every mainstream Linux; sysconf is not
// reachable without cgo.
const clockTicks = 100

var (
	bootOnce sync.Once
	bootTime time.Time
)

// bootID names the host's boot; "" when it cannot be read.
var bootID = sync.OnceValue(func() string {
	b, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(b))
})

func boot() time.Time {
	bootOnce.Do(func() {
		b, err := os.ReadFile("/proc/stat")
		if err != nil {
			return
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		for sc.Scan() {
			if f := strings.Fields(sc.Text()); len(f) == 2 && f[0] == "btime" {
				if s, err := strconv.ParseInt(f[1], 10, 64); err == nil {
					bootTime = time.Unix(s, 0)
				}
			}
		}
	})
	return bootTime
}

// stat parses /proc/<pid>/stat; the command name in parentheses may contain
// spaces, so fields are counted from the last ')'.
func stat(pid int) (Info, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		// A process that ends between the opening and the read gives ESRCH.
		if os.IsNotExist(err) || errors.Is(err, unix.ESRCH) {
			return Info{}, fmt.Errorf("pid %d: %w", pid, ErrNotFound)
		}
		return Info{}, err
	}
	s := string(b)
	r := strings.LastIndexByte(s, ')')
	if r < 0 {
		return Info{}, fmt.Errorf("pid %d: bad stat", pid)
	}
	f := strings.Fields(s[r+1:])
	// f[0] is field 3 (state); ppid is field 4, pgrp 5, starttime 22.
	if len(f) < 20 {
		return Info{}, fmt.Errorf("pid %d: short stat", pid)
	}
	ppid, _ := strconv.Atoi(f[1])
	pgid, _ := strconv.Atoi(f[2])
	ticks, _ := strconv.ParseInt(f[19], 10, 64)
	start := boot().Add(time.Duration(ticks) * time.Second / clockTicks)
	run := ""
	if id := bootID(); id != "" {
		run = id + ":" + f[19]
	}
	return Info{PID: pid, PPID: ppid, PGID: pgid, Start: start, Run: run, Ended: f[0] == "Z" || f[0] == "X", UID: uidOf(pid)}, nil
}

func uidOf(pid int) int {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return -1
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, "Uid:") {
			if f := strings.Fields(line); len(f) >= 3 {
				u, _ := strconv.Atoi(f[2]) // effective uid
				return u
			}
		}
	}
	return -1
}

func get(pid int) (Info, error) {
	i, err := stat(pid)
	if err != nil {
		return Info{}, err
	}
	// The executable link is readable only for this user's processes; the
	// command line, which IsClaude also reads, for every process.
	if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil {
		i.Exe = exe
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		i.ArgsErr = fmt.Errorf("pid %d: command line: %w", pid, err)
		return i, nil
	}
	b = bytes.TrimRight(b, "\x00")
	if len(b) == 0 {
		// A kernel thread or a process that is ending: what it runs is unknown.
		i.ArgsErr = fmt.Errorf("pid %d: empty command line", pid)
		return i, nil
	}
	i.Args = strings.Split(string(b), "\x00")
	return i, nil
}

func list() ([]Info, error) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var out []Info
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if i, err := stat(pid); err == nil {
			out = append(out, i)
		}
	}
	return out, nil
}

// PeerCred returns the pid and user of the process at the other end of c.
func PeerCred(c *net.UnixConn) (pid, uid int, err error) {
	rc, err := c.SyscallConn()
	if err != nil {
		return 0, 0, err
	}
	var serr error
	cerr := rc.Control(func(fd uintptr) {
		var u *unix.Ucred
		u, serr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if serr == nil {
			pid, uid = int(u.Pid), int(u.Uid)
		}
	})
	if cerr != nil {
		return 0, 0, cerr
	}
	return pid, uid, serr
}

// Cwd returns pid's working folder.
func Cwd(pid int) (string, error) {
	return os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "cwd"))
}

// The requests that read and set a terminal's state.
const getTermios, setTermios = unix.TCGETS, unix.TCSETS

// IsTerminal reports whether fd is a terminal.
func IsTerminal(fd uintptr) bool {
	_, err := unix.IoctlGetTermios(int(fd), getTermios)
	return err == nil
}
