package sysinfo

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"nestbox/internal/clock"
	"nestbox/internal/proc"
)

// toolLimit ends a run of one of the system's tools that does not answer.
const toolLimit = 10 * time.Second

// run runs one of the system's tools; the error is that of one that did not
// start or gave no answer, whose figures cannot be read then.
func run(clk clock.Clock, tool string, args ...string) (proc.Ended, error) {
	e, err := proc.Run(context.Background(), proc.Command{Path: tool, Args: args,
		Stdout: proc.Output{Keep: proc.All}, Limit: toolLimit, Clock: clk})
	// Ended.KillErr is left: these tools start nothing, and a reading has no log.
	if err == nil && e.Why == proc.AtLimit {
		err = fmt.Errorf("%s: no answer within %s", tool, toolLimit)
	}
	return e, err
}

// readMemory takes the total from hw.memsize and the available pages from
// vm_stat; the program is built without cgo, so the kernel's statistics
// call is not reached directly.
func readMemory() (Memory, error) { return memory(clock.Real(), "/usr/bin/vm_stat") }

func memory(clk clock.Clock, vmStat string) (Memory, error) {
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil || total == 0 {
		return Memory{}, errors.New("hw.memsize cannot be read")
	}
	e, err := run(clk, vmStat)
	if err == nil {
		err = e.Err()
	}
	if err != nil {
		return Memory{}, err
	}
	avail, err := parseVMStat(e.Stdout)
	if err != nil {
		return Memory{}, err
	}
	return Memory{Total: total, Available: min(avail, total)}, nil
}

// readResident asks ps for the resident set size in KiB of each pid.
func readResident(pids []int) (map[int]int64, error) {
	return resident(clock.Real(), "/bin/ps", pids)
}

func resident(clk clock.Clock, ps string, pids []int) (map[int]int64, error) {
	out := map[int]int64{}
	if len(pids) == 0 {
		return out, nil
	}
	ids := make([]string, len(pids))
	for i, p := range pids {
		ids[i] = strconv.Itoa(p)
	}
	// How ps ended says nothing: it exits 1 when none of the pids exists.
	e, err := run(clk, ps, "-o", "pid=,rss=", "-p", strings.Join(ids, ","))
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(e.Stdout), "\n") {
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
