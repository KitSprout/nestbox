package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"nestbox/internal/clock"
	"nestbox/internal/extension"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/switching"
	"nestbox/internal/sysinfo"
)

// prepareIn is what the worker that prepares a conversion needs.
type prepareIn struct {
	checkIn
	ctx    context.Context // ends when the update is cancelled
	w      *conversion
	sys    sysinfo.Sysinfo
	claude string // the Claude Code in use; "" when not known
}

// prepare fetches and verifies the target and the releases the data goes by
// way of, and gives the installed extensions that the target cannot run. The
// free disk is looked at before the first download.
func prepare(_ context.Context, in prepareIn) ([]switching.Extension, error) {
	all := append(slices.Clone(in.w.ByWay), in.w.Target)
	if err := in.space(all); err != nil {
		return nil, err
	}
	var words []string
	for _, c := range all {
		_, w, err := place(in.ctx, in.checkIn, c)
		if err != nil {
			return nil, err
		}
		words = w
	}
	return in.resting(words), nil
}

// resting are the installed extensions that the target cannot run, one that
// has the name of a command of its own included, judged by the target itself.
func (in prepareIn) resting(words []string) []switching.Extension {
	exe := in.lay.NestboxExe(in.w.Target.Version)
	var out []switching.Extension
	for _, x := range extension.List(in.lay, extension.ThisHost(in.running)) {
		version := x.Record.Version
		if x.Manifest != nil && x.Record.Source.Kind == extension.FromFolder {
			version = x.Manifest.Version
		}
		var problems []string
		if x.Dir == "" {
			problems = []string{x.Problem} // its record names no folder to check
		} else if p, err := in.checked(in.ctx, in.clk, exe, x.Dir); err != nil {
			problems = []string{"it could not be checked: " + err.Error()}
		} else {
			problems = p
		}
		const taken = "nestbox has a command of this name"
		if slices.Contains(words, x.Name) && !slices.Contains(problems, taken) {
			problems = append(problems, taken)
		}
		if len(problems) > 0 {
			out = append(out, switching.Extension{Name: x.Name, Version: version, Problems: problems})
		}
	}
	return out
}

// checkedBy has the nestbox exe check the extension in dir; every version
// answers with ok and problems.
func checkedBy(ctx context.Context, clk clock.Clock, exe, dir string) ([]string, error) {
	ctx, cancel := clock.WithTimeout(ctx, clk, versionRunTimeout)
	defer cancel()
	var out []byte
	err := proc.RetryBusy(ctx, clk, func() error {
		var err error
		out, err = exec.CommandContext(ctx, exe, "extensions", "check", dir, "--json").Output()
		return err
	})
	var r struct {
		OK       *bool    `json:"ok"`
		Problems []string `json:"problems"`
	}
	if bad := json.Unmarshal(out, &r); bad != nil || r.OK == nil { // exit 1 with an answer is one that is not ok
		if err == nil {
			err = errors.New("the check gave no answer")
		}
		return nil, err
	}
	if !*r.OK && len(r.Problems) == 0 {
		return []string{"it does not pass the check"}, nil
	}
	if *r.OK {
		return nil, nil
	}
	return r.Problems, nil
}

// noSpace is a disk with less free than the switch needs.
type noSpace struct{ need, free int64 }

func (e *noSpace) Error() string { return fmt.Sprintf("%d bytes needed, %d free", e.need, e.free) }

// figures are what is needed and what is free in the same unit, the one
// rounded up and the other down, so that they never read the same.
func (e *noSpace) figures() (need, free string) {
	unit, name := 1.0, "B"
	for _, n := range []string{"KB", "MB", "GB", "TB"} {
		if float64(e.need) < unit*1024 {
			break
		}
		unit, name = unit*1024, n
	}
	return fmt.Sprintf("%.1f %s", math.Ceil(float64(e.need)/unit*10)/10, name),
		fmt.Sprintf("%.1f %s", math.Floor(float64(e.free)/unit*10)/10, name)
}

// space compares the free disk with what the switch still needs: the
// executables of fetch that are not placed yet, twice what the backup set
// will hold (the set, and the data converted beside it), and once the Claude
// Code in use, which stays as long as the set does. While a newer Claude Code
// is still to be fetched, it counts as large as the one in use. A disk whose
// free space cannot be read holds nothing up.
func (in prepareIn) space(fetch []releases.Contents) error {
	need := 2 * in.setSize()
	if in.claude != "" {
		n := sizeOf(in.lay.ClaudeExe(in.claude))
		need += n
		if low := in.w.Target.Info.ClaudeMinimum; low != "" && releases.Compare(in.claude, low) < 0 {
			need += n
		}
	}
	for _, c := range fetch {
		if sum, err := fileSHA(in.lay.NestboxExe(c.Version)); err != nil || sum != c.SHA {
			need += c.Size
		}
	}
	d, err := in.sys.Disk(in.lay.Data)
	if err != nil || d.Free >= uint64(need) {
		return nil
	}
	return &noSpace{need: need, free: int64(d.Free)}
}

// setSize is about what the backup set of the data will hold: the database,
// the settings and their confirmed copies, and what an extension's folder has
// beside its versions and its data.
func (in prepareIn) setSize() int64 {
	l := in.lay
	n := sizeOf(l.DB()) + sizeOf(l.DB()+"-wal") + sizeOf(filepath.Dir(l.HostSettings())) + sizeOf(l.Confirmed())
	entries, err := os.ReadDir(l.Extensions())
	if err != nil {
		return n
	}
	for _, e := range entries {
		name := e.Name()
		if extension.CheckName(name) != nil {
			continue
		}
		held, _ := os.ReadDir(l.Extension(name))
		for _, h := range held {
			p := filepath.Join(l.Extension(name), h.Name())
			if p != filepath.Clean(l.ExtensionVersion(name, "")) && p != l.ExtensionData(name) {
				n += sizeOf(p)
			}
		}
	}
	return n
}

// sizeOf is the size of a file, or of every file under a folder; what cannot
// be read counts as nothing.
func sizeOf(path string) int64 {
	var n int64
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.Mode().IsRegular() {
			n += fi.Size()
		}
		return nil
	})
	return n
}
