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
	"strings"

	"nestbox/internal/clock"
	"nestbox/internal/extension"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/switching"
	"nestbox/internal/sysinfo"
	"nestbox/internal/textfmt"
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
func prepare(_ context.Context, in prepareIn) ([]resting, error) {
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

// resting is an extension that the target cannot run, and what makes it run
// again: another name where the target has a command of its name (taken), a
// change in the folder of its author's that it runs from, else an update of it.
type resting struct {
	switching.Extension
	taken  bool
	folder string // "" for one that was fetched
}

// line tells the user of it; to is the version switched to.
func (x resting) line(to string) string {
	what, problems := strings.TrimSpace(x.Name+" "+x.Version), oneLine(strings.Join(x.Problems, "; "))
	switch {
	case x.taken:
		return fmt.Sprintf("%s rests: nestbox %s has a command of this name. Run 'nestbox extensions remove %s', then add it again with --as <another name>.",
			what, to, x.Name)
	case x.folder != "":
		return fmt.Sprintf("%s rests until it is changed: %s. It runs in place from %s; change it there.", what, problems, x.folder)
	}
	return fmt.Sprintf("%s rests until it is updated: %s. Then run 'nestbox extensions update %s'; nestbox updates it after the switch where a version is out.",
		what, problems, x.Name)
}

// resting are the installed extensions that the target cannot run, one that
// has the name of a command of its own included, judged by the target itself.
func (in prepareIn) resting(words []string) []resting {
	exe := in.lay.NestboxExe(in.w.Target.Version)
	var out []resting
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
		const named = "nestbox has a command of this name"
		taken := slices.Contains(words, x.Name)
		if taken && !slices.Contains(problems, named) {
			problems = append(problems, named)
		}
		if len(problems) > 0 {
			r := resting{Extension: switching.Extension{Name: x.Name, Version: version, Problems: problems}, taken: taken}
			if x.Record.Source.Kind == extension.FromFolder {
				r.folder = textfmt.HomePath(x.Record.Source.Address, in.lay.Home)
			}
			out = append(out, r)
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
