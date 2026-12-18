package sysinfo

import (
	"errors"
	"os"
	"testing"
)

func TestDiskFiguresOfTheDataLocationsPartition(t *testing.T) {
	d, err := Real().Disk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if d.Total == 0 || d.Free > d.Total {
		t.Fatalf("disk %+v", d)
	}
	if p := d.FreePct(); p < 0 || p > 100 {
		t.Fatalf("free share %.2f", p)
	}
	if _, err := Real().Disk("/no/such/folder/anywhere"); err == nil {
		t.Fatal("a missing folder read")
	}
}

func TestMemoryFiguresOfThisHost(t *testing.T) {
	m, err := Real().Memory()
	if err != nil {
		t.Fatal(err)
	}
	if m.Total == 0 || m.Available == 0 || m.Available > m.Total {
		t.Fatalf("memory %+v", m)
	}
}

func TestSharesOfEmptyFiguresAreZero(t *testing.T) {
	if (Disk{}).FreePct() != 0 || (Memory{}).AvailablePct() != 0 {
		t.Fatal("a share of nothing")
	}
	if p := (Disk{Total: 200, Free: 50}).FreePct(); p != 25 {
		t.Fatalf("disk share %v", p)
	}
	if p := (Memory{Total: 8, Available: 2}).AvailablePct(); p != 25 {
		t.Fatalf("memory share %v", p)
	}
}

const meminfo = `MemTotal:       16303428 kB
MemFree:          512000 kB
MemAvailable:    8151714 kB
Buffers:          102400 kB
`

func TestLinuxMemoryIsMemAvailableOfMemTotal(t *testing.T) {
	m, err := parseMeminfo([]byte(meminfo))
	if err != nil {
		t.Fatal(err)
	}
	if m.Total != 16303428*1024 || m.Available != 8151714*1024 {
		t.Fatalf("memory %+v", m)
	}
	if _, err := parseMeminfo([]byte("MemTotal: 100 kB\n")); err == nil {
		t.Fatal("a reading without MemAvailable accepted")
	}
	if _, err := parseMeminfo([]byte("MemAvailable: 100 kB\n")); err == nil {
		t.Fatal("a reading without MemTotal accepted")
	}
}

const vmStat = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                               10000.
Pages active:                            500000.
Pages inactive:                          200000.
Pages speculative:                         3000.
Pages throttled:                              0.
Pages wired down:                        150000.
Pages purgeable:                           7000.
"Translation faults":                 123456789.
`

func TestMacOSMemoryIsFreeInactiveSpeculativeAndPurgeablePages(t *testing.T) {
	avail, err := parseVMStat([]byte(vmStat))
	if err != nil {
		t.Fatal(err)
	}
	if want := uint64(10000+200000+3000+7000) * 16384; avail != want {
		t.Fatalf("available %d, want %d", avail, want)
	}
	old := "Mach Virtual Memory Statistics: (page size of 4096 bytes)\nPages free: 10.\n"
	if avail, _ := parseVMStat([]byte(old)); avail != 10*4096 {
		t.Fatalf("available with 4 KiB pages %d", avail)
	}
	if _, err := parseVMStat([]byte("nothing here\n")); err == nil {
		t.Fatal("a reading without pages accepted")
	}
}

func TestFixedFiguresStandInForTheHostInOtherPackagesTests(t *testing.T) {
	f := &Fixed{}
	var s Sysinfo = f
	f.SetDisk(Disk{Total: 100, Free: 5})
	f.SetMemory(Memory{Total: 10, Available: 9})
	if d, err := s.Disk("/any"); err != nil || d.FreePct() != 5 {
		t.Fatalf("disk %+v %v", d, err)
	}
	if m, err := s.Memory(); err != nil || m.Available != 9 {
		t.Fatalf("memory %+v %v", m, err)
	}
	boom := errors.New("unreadable")
	f.SetErr(boom)
	if _, err := s.Disk("/any"); !errors.Is(err, boom) {
		t.Fatalf("disk error %v", err)
	}
	if _, err := s.Memory(); !errors.Is(err, boom) {
		t.Fatalf("memory error %v", err)
	}
}

func TestResidentMemoryOfThisProcessAndNoneForAMissingOne(t *testing.T) {
	self := os.Getpid()
	got, err := Real().Resident([]int{self, 99998})
	if err != nil {
		t.Fatal(err)
	}
	if got[self] <= 0 {
		t.Fatalf("resident memory of this process: %d", got[self])
	}
	if _, ok := got[99998]; ok {
		t.Fatal("a process that does not exist has a figure")
	}
	if none, err := Real().Resident(nil); err != nil || len(none) != 0 {
		t.Fatalf("no pids: %v %v", none, err)
	}
}

func TestFixedGivesSetResidentFigures(t *testing.T) {
	var f Fixed
	f.SetResident(map[int]int64{7: 1 << 20})
	got, err := f.Resident([]int{7, 8})
	if err != nil || got[7] != 1<<20 || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	f.SetErr(errors.New("no"))
	if _, err := f.Resident([]int{7}); err == nil {
		t.Fatal("no error")
	}
}
