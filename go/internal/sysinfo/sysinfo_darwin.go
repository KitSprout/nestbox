package sysinfo

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// readMemory takes the total from hw.memsize and the available pages from
// vm_stat; the program is built without cgo, so the kernel's statistics
// call is not reached directly.
func readMemory() (Memory, error) {
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil || total == 0 {
		return Memory{}, errors.New("hw.memsize cannot be read")
	}
	out, err := exec.Command("/usr/bin/vm_stat").Output()
	if err != nil {
		return Memory{}, err
	}
	avail, err := parseVMStat(out)
	if err != nil {
		return Memory{}, err
	}
	return Memory{Total: total, Available: min(avail, total)}, nil
}

// readResident asks ps for the resident set size in KiB of each pid; ps exits
// 1 when none of the pids exists.
func readResident(pids []int) (map[int]int64, error) {
	out := map[int]int64{}
	if len(pids) == 0 {
		return out, nil
	}
	ids := make([]string, len(pids))
	for i, p := range pids {
		ids[i] = strconv.Itoa(p)
	}
	b, err := exec.Command("/bin/ps", "-o", "pid=,rss=", "-p", strings.Join(ids, ",")).Output()
	if err != nil && len(b) == 0 {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return out, nil
		}
		return nil, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		kb, err2 := strconv.ParseInt(f[1], 10, 64)
		if err1 == nil && err2 == nil {
			out[pid] = kb * 1024
		}
	}
	return out, nil
}
