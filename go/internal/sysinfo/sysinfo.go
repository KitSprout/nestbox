// Package sysinfo reads the host's disk and memory figures: the size and
// free space of a partition, and the total and available memory (on macOS
// the free, inactive, speculative and purgeable pages; on Linux
// MemAvailable). Callers take a Sysinfo, so tests give fixed figures.
package sysinfo

import (
	"bufio"
	"bytes"
	"errors"
	"strconv"
	"strings"
	"sync"

	"nestbox/internal/fsx"
)

// Sysinfo gives the host's figures.
type Sysinfo interface {
	// Disk is the partition holding path.
	Disk(path string) (Disk, error)
	Memory() (Memory, error)
	// Resident is the resident memory in bytes of each of the processes
	// that exist; one that does not exist has no entry.
	Resident(pids []int) (map[int]int64, error)
}

// Disk is a partition's size and the space available to this user, in bytes.
type Disk struct {
	Total uint64
	Free  uint64
}

// FreePct is the free share in percent; 0 for an empty reading.
func (d Disk) FreePct() float64 { return pct(d.Free, d.Total) }

// Memory is the host's memory and what is available at once, in bytes.
type Memory struct {
	Total     uint64
	Available uint64
}

// AvailablePct is the available share in percent; 0 for an empty reading.
func (m Memory) AvailablePct() float64 { return pct(m.Available, m.Total) }

func pct(part, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(part) * 100 / float64(total)
}

// Real reads this host.
func Real() Sysinfo { return real{} }

type real struct{}

func (real) Disk(path string) (Disk, error) {
	total, free, err := fsx.Space(path)
	if err != nil {
		return Disk{}, err
	}
	return Disk{Total: total, Free: free}, nil
}

func (real) Memory() (Memory, error) { return readMemory() }

func (real) Resident(pids []int) (map[int]int64, error) { return readResident(pids) }

// parseMeminfo reads MemTotal and MemAvailable of /proc/meminfo, given in
// KiB.
func parseMeminfo(b []byte) (Memory, error) {
	var m Memory
	var haveTotal, haveAvail bool
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 {
			continue
		}
		n, err := strconv.ParseUint(f[1], 10, 64)
		if err != nil {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			m.Total, haveTotal = n*1024, true
		case "MemAvailable:":
			m.Available, haveAvail = n*1024, true
		}
	}
	if !haveTotal || m.Total == 0 {
		return Memory{}, errors.New("/proc/meminfo has no MemTotal")
	}
	if !haveAvail {
		return Memory{}, errors.New("/proc/meminfo has no MemAvailable")
	}
	return m, nil
}

// macPageSize is vm_stat's page size when its header does not name one.
const macPageSize = 4096

// parseVMStat adds up the free, inactive, speculative and purgeable pages of
// vm_stat's output and returns them in bytes.
func parseVMStat(b []byte) (uint64, error) {
	page := uint64(macPageSize)
	var avail uint64
	found := false
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := sc.Text()
		if _, rest, ok := strings.Cut(line, "page size of "); ok {
			if n, err := strconv.ParseUint(strings.Fields(rest)[0], 10, 64); err == nil && n > 0 {
				page = n
			}
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "Pages free", "Pages inactive", "Pages speculative", "Pages purgeable":
			if n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(v), "."), 10, 64); err == nil {
				avail += n
				found = true
			}
		}
	}
	if !found {
		return 0, errors.New("vm_stat printed no page counts")
	}
	return avail * page, nil
}

// Fixed gives set figures, for the tests of the packages that take a
// Sysinfo. Its zero value reads as empty figures.
type Fixed struct {
	mu   sync.Mutex
	disk Disk
	mem  Memory
	res  map[int]int64
	err  error
}

func (f *Fixed) SetDisk(d Disk)     { f.mu.Lock(); f.disk = d; f.mu.Unlock() }
func (f *Fixed) SetMemory(m Memory) { f.mu.Lock(); f.mem = m; f.mu.Unlock() }

// SetResident gives the resident memory of processes by pid.
func (f *Fixed) SetResident(r map[int]int64) { f.mu.Lock(); f.res = r; f.mu.Unlock() }

// SetErr makes every reading fail with err; nil reads the figures again.
func (f *Fixed) SetErr(err error) { f.mu.Lock(); f.err = err; f.mu.Unlock() }

func (f *Fixed) Disk(string) (Disk, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.disk, f.err
}

func (f *Fixed) Memory() (Memory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mem, f.err
}

func (f *Fixed) Resident(pids []int) (map[int]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := map[int]int64{}
	for _, p := range pids {
		if n, ok := f.res[p]; ok {
			out[p] = n
		}
	}
	return out, nil
}
