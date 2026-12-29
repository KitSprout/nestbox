package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Below these a failed test says nothing about the program: a full disk or a
// host out of memory fails any of them.
const (
	diskNeeded   = 2 << 30 // bytes free where the tests and the build write
	memoryNeeded = 1 << 30 // bytes of memory that programs can still get
)

// hostEvery is how often the host is looked at while the tests run.
const hostEvery = 2 * time.Second

// hostFree is what the host has free, in bytes; what cannot be read counts as
// enough.
type hostFree struct{ disk, memory uint64 }

// hostWatch looks at the host while the tests run and keeps the least it saw,
// since a disk that was full is often free again when the tests have ended.
type hostWatch struct {
	free func() hostFree
	end  chan struct{}
	done sync.WaitGroup

	least hostFree // the goroutine's until done
}

func (e *env) watchHost() *hostWatch {
	w := &hostWatch{free: e.free, end: make(chan struct{}), least: enough}
	if w.free == nil {
		w.free = e.systemFree()
	}
	w.look()
	w.done.Go(func() {
		tick := time.NewTicker(hostEvery)
		defer tick.Stop()
		for {
			select {
			case <-w.end:
				return
			case <-tick.C:
				w.look()
			}
		}
	})
	return w
}

// enough is more than any host has.
var enough = hostFree{math.MaxUint64, math.MaxUint64}

func (w *hostWatch) look() {
	now := w.free()
	w.least.disk, w.least.memory = min(w.least.disk, now.disk), min(w.least.memory, now.memory)
}

// stop ends the watch and says what the host was short of, or "".
func (w *hostWatch) stop() string {
	close(w.end)
	w.done.Wait()
	w.look()
	return w.least.short()
}

func (f hostFree) short() string {
	var out []string
	for _, x := range []struct {
		what       string
		free, need uint64
	}{{"disk", f.disk, diskNeeded}, {"memory", f.memory, memoryNeeded}} {
		if x.free < x.need {
			out = append(out, fmt.Sprintf("free %s (%.1f GB at the least, %.0f GB needed)", x.what, gigabytes(x.free), gigabytes(x.need)))
		}
	}
	return strings.Join(out, " and ")
}

func gigabytes(n uint64) float64 { return float64(n) / (1 << 30) }

// systemFree reads the host the gate runs on: the least free disk of the
// folders that the tests and the build write to, and its memory.
func (e *env) systemFree() func() hostFree {
	dirs := []string{e.root, os.TempDir()}
	if out, err := e.command(e.goDir, nil, "go", "env", "GOCACHE"); err == nil {
		dirs = append(dirs, strings.TrimSpace(out))
	}
	return func() hostFree {
		now := enough
		if disk, err := freeDisk(dirs); err == nil {
			now.disk = disk
		}
		memory, err := freeMemory(runtime.GOOS, commandOutput, func(path string) (string, error) {
			b, err := os.ReadFile(path)
			return string(b), err
		})
		if err == nil {
			now.memory = memory
		}
		return now
	}
}

func commandOutput(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).Output()
	return string(out), err
}

func freeDisk(dirs []string) (uint64, error) {
	least, seen := uint64(0), false
	for _, dir := range dirs {
		var st syscall.Statfs_t
		if syscall.Statfs(dir, &st) != nil {
			continue // a cache that is not there yet
		}
		if free := uint64(st.Bavail) * uint64(st.Bsize); !seen || free < least {
			least, seen = free, true
		}
	}
	if !seen {
		return 0, errors.New("no folder to read the free disk of")
	}
	return least, nil
}

// freeMemory is the memory that programs can still get on goos: MemAvailable
// of /proc/meminfo on Linux; on macOS the part that the system calls free
// (kern.memorystatus_level, in percent) of all of it.
func freeMemory(goos string, command func(string, ...string) (string, error), read func(string) (string, error)) (uint64, error) {
	switch goos {
	case "darwin":
		out, err := command("sysctl", "-n", "kern.memorystatus_level", "hw.memsize")
		if err != nil {
			return 0, err
		}
		var percent, all uint64
		if n, err := fmt.Sscan(out, &percent, &all); n != 2 || percent > 100 {
			return 0, fmt.Errorf("no free memory in %q: %v", out, err)
		}
		return all / 100 * percent, nil
	case "linux":
		out, err := read("/proc/meminfo")
		if err != nil {
			return 0, err
		}
		for line := range strings.Lines(out) {
			if rest, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
				kb, err := strconv.ParseUint(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "kB")), 10, 64)
				return kb << 10, err
			}
		}
		return 0, errors.New("no MemAvailable in /proc/meminfo")
	}
	return 0, fmt.Errorf("no memory reading on %s", goos)
}
