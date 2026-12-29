package placing

import (
	"fmt"
	"math"
	"os"

	"nestbox/internal/layout"
	"nestbox/internal/releases"
	"nestbox/internal/sysinfo"
)

// Disk is what the free space of the disk is held against.
type Disk struct {
	Layout  layout.Layout
	Sys     sysinfo.Sysinfo
	SetSize func(layout.Layout) (int64, error) // how much the backup set will hold; nil: not known
	Claude  string                             // the Claude Code in use; "" when not known
	// ClaudeMinimum is the lowest Claude Code that the target takes; "" for none.
	ClaudeMinimum string
}

// NoSpace is a disk with less free than the switch needs.
type NoSpace struct{ Need, Free int64 }

func (e *NoSpace) Error() string { return fmt.Sprintf("%d bytes needed, %d free", e.Need, e.Free) }

// Figures are what is needed and what is free in the same unit, the one
// rounded up and the other down, so that they never read the same.
func (e *NoSpace) Figures() (need, free string) {
	unit, name := 1.0, "B"
	for _, n := range []string{"KB", "MB", "GB", "TB"} {
		if float64(e.Need) < unit*1024 {
			break
		}
		unit, name = unit*1024, n
	}
	return fmt.Sprintf("%.1f %s", math.Ceil(float64(e.Need)/unit*10)/10, name),
		fmt.Sprintf("%.1f %s", math.Floor(float64(e.Free)/unit*10)/10, name)
}

// Space compares the free disk with what the switch still needs: the
// executables of fetch that are not placed yet, twice what the backup set will
// hold (the set, and the data converted beside it), and once the Claude Code in
// use, which stays as long as the set does. While a newer Claude Code is still
// to be fetched, it counts as large as the one in use. What cannot be read
// holds nothing up.
func (d Disk) Space(fetch []releases.Contents) error {
	var need int64
	if d.SetSize != nil {
		if n, err := d.SetSize(d.Layout); err == nil {
			need = 2 * n
		}
	}
	if d.Claude != "" {
		n := sizeOf(d.Layout.ClaudeExe(d.Claude))
		need += n
		if low := d.ClaudeMinimum; low != "" && releases.Compare(d.Claude, low) < 0 {
			need += n
		}
	}
	for _, c := range fetch {
		if sum, err := FileSHA(d.Layout.NestboxExe(c.Version)); err != nil || sum != c.SHA {
			need += c.Size
		}
	}
	disk, err := d.Sys.Disk(d.Layout.Data)
	if err != nil || disk.Free >= uint64(need) {
		return nil
	}
	return &NoSpace{Need: need, Free: int64(disk.Free)}
}

// sizeOf is the size of a file, 0 when it cannot be read.
func sizeOf(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}
