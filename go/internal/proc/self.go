package proc

import (
	"os"
	"syscall"
	"time"
)

// SelfCPU is the processor time this process has used since its start, 0
// when it cannot be read.
func SelfCPU() time.Duration {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) != nil {
		return 0
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

// SelfFiles is how many files, sockets and pipes this process has open.
func SelfFiles() (int, error) {
	d, err := os.Open("/dev/fd")
	if err != nil {
		return 0, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	return len(names) - 1, err // without the one opened here
}
