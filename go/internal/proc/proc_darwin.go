//go:build darwin

package proc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"nestbox/internal/clock"
)

func fromKinfo(kp *unix.KinfoProc) Info {
	return Info{
		PID:   int(kp.Proc.P_pid),
		PPID:  int(kp.Eproc.Ppid),
		PGID:  int(kp.Eproc.Pgid),
		UID:   int(kp.Eproc.Ucred.Uid),
		Start: time.Unix(int64(kp.Proc.P_starttime.Sec), int64(kp.Proc.P_starttime.Usec)*1000),
		Run:   fmt.Sprintf("%d.%06d", kp.Proc.P_starttime.Sec, kp.Proc.P_starttime.Usec),
		Ended: kp.Proc.P_stat == statZombie,
	}
}

// statZombie is SZOMB of sys/proc.h.
const statZombie = 5

func get(pid int) (Info, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		if errors.Is(unix.Kill(pid, 0), unix.ESRCH) {
			err = ErrNotFound
		}
		return Info{}, fmt.Errorf("pid %d: %w", pid, err)
	}
	if kp == nil || int(kp.Proc.P_pid) != pid {
		return Info{}, fmt.Errorf("pid %d: %w", pid, ErrNotFound)
	}
	i := fromKinfo(kp)
	exe, args, err := procArgs(pid)
	if err != nil {
		// Another user's process, or one starting or ending: the process
		// exists, but what it runs is unknown.
		i.ArgsErr = fmt.Errorf("pid %d: command line: %w", pid, err)
		return i, nil
	}
	i.Exe, i.Args = exe, args
	return i, nil
}

func list() ([]Info, error) {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	out := make([]Info, 0, len(kps))
	for i := range kps {
		out = append(out, fromKinfo(&kps[i]))
	}
	return out, nil
}

// procArgs parses KERN_PROCARGS2: argc (int32), the executable path, NUL
// padding, then argc NUL-terminated arguments (and the environment, which is
// never read).
func procArgs(pid int) (string, []string, error) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return "", nil, err
	}
	if len(raw) < 4 {
		return "", nil, errors.New("short procargs2")
	}
	argc := int(binary.LittleEndian.Uint32(raw[:4]))
	rest := raw[4:]
	end := bytes.IndexByte(rest, 0)
	if end < 0 {
		return "", nil, errors.New("no executable path in procargs2")
	}
	exe := string(rest[:end])
	rest = bytes.TrimLeft(rest[end:], "\x00")
	args := make([]string, 0, argc)
	for len(args) < argc && len(rest) > 0 {
		e := bytes.IndexByte(rest, 0)
		if e < 0 {
			args = append(args, string(rest))
			break
		}
		args = append(args, string(rest[:e]))
		rest = rest[e+1:]
	}
	return exe, args, nil
}

// PeerCred returns the pid and user of the process at the other end of c.
func PeerCred(c *net.UnixConn) (pid, uid int, err error) {
	rc, err := c.SyscallConn()
	if err != nil {
		return 0, 0, err
	}
	var serr error
	cerr := rc.Control(func(fd uintptr) {
		pid, serr = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
		if serr != nil {
			return
		}
		var xu *unix.Xucred
		xu, serr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if serr == nil {
			uid = int(xu.Uid)
		}
	})
	if cerr != nil {
		return 0, 0, cerr
	}
	return pid, uid, serr
}

// lsofLimit ends a run of lsof that does not answer.
const lsofLimit = 10 * time.Second

// Cwd returns pid's working folder, read with lsof: the system call that
// gives it is not reachable without cgo.
func Cwd(pid int) (string, error) { return cwd(clock.Real(), "/usr/sbin/lsof", pid) }

func cwd(clk clock.Clock, lsof string, pid int) (string, error) {
	ran, err := Run(context.Background(), Command{Path: lsof, Args: []string{"-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn"},
		Stdout: Output{Keep: All}, Limit: lsofLimit, Clock: clk})
	switch {
	case err != nil:
	case ran.Why == AtLimit:
		err = fmt.Errorf("no answer within %s", lsofLimit)
	default:
		err = ran.Err()
	}
	if err != nil {
		return "", fmt.Errorf("lsof pid %d: %w", pid, err)
	}
	sc := bufio.NewScanner(bytes.NewReader(ran.Stdout))
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, "n") {
			return lsofEscape.ReplaceAllStringFunc(line[1:], unescaped), nil
		}
	}
	return "", fmt.Errorf("pid %d: no working folder reported", pid)
}

// lsofEscape is what lsof writes for a backslash, a control character and, where
// no UTF-8 locale is set, as for a service of launchd, for each byte of a letter
// that is not ASCII. A control character without a letter of its own is written
// as ^A, which a name can hold too and which is left as it is.
var lsofEscape = regexp.MustCompile(`\\(x[0-9a-f]{2}|[\\bfnrt])`)

func unescaped(s string) string {
	if n, err := strconv.ParseUint(strings.TrimPrefix(s, `\x`), 16, 8); err == nil && len(s) == 4 {
		return string([]byte{byte(n)})
	}
	return map[string]string{`\\`: `\`, `\b`: "\b", `\f`: "\f", `\n`: "\n", `\r`: "\r", `\t`: "\t"}[s]
}

// The requests that read and set a terminal's state.
const getTermios, setTermios = unix.TIOCGETA, unix.TIOCSETA

// IsTerminal reports whether fd is a terminal.
func IsTerminal(fd uintptr) bool {
	_, err := unix.IoctlGetTermios(int(fd), getTermios)
	return err == nil
}
