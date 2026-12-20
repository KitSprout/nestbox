package extension

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"nestbox/internal/fsx"
)

// Host is what an extension is checked against.
type Host struct {
	Version  string // the running nestbox's
	Platform string // linux or macos
	// LookPath finds a program in PATH.
	LookPath func(name string) (string, error)
}

// ThisHost is the host of this process.
func ThisHost(version string) Host {
	platform := runtime.GOOS
	if platform == "darwin" {
		platform = "macos"
	}
	return Host{Version: version, Platform: platform, LookPath: exec.LookPath}
}

// Load reads the manifest of the extension in dir. The error names what is
// wrong, each problem apart in a *ManifestError.
func Load(dir string, h Host) (*Manifest, error) {
	b, ok, err := fsx.ReadIfExists(filepath.Join(dir, File))
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return nil, &ManifestError{[]string{fmt.Sprintf("%s cannot be read: %v", File, err)}}
	case !ok:
		return nil, &ManifestError{[]string{fmt.Sprintf("there is no %s in %s", File, dir)}}
	}
	return Parse(b, h.Version)
}

// Report is what a check of an extension found.
type Report struct {
	Manifest *Manifest // nil when it cannot be read
	// Problems keep it from being installed; Warnings do not.
	Problems []string
	Warnings []string
}

// OK says whether the extension can be installed.
func (r Report) OK() bool { return len(r.Problems) == 0 }

// Check checks the extension in dir: its manifest, the files its commands
// run and what it needs of the host. Nothing of it is run.
func Check(dir string, h Host) Report {
	m, err := Load(dir, h)
	if err != nil {
		var me *ManifestError
		if errors.As(err, &me) {
			return Report{Problems: me.Problems}
		}
		return Report{Problems: []string{err.Error()}}
	}
	r := Report{Manifest: m, Problems: m.Unmet(h)}
	for _, c := range m.Commands {
		if c.Disabled != "" {
			name := "a command"
			if c.Name != "" {
				name = fmt.Sprintf("%q", c.Name)
			}
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s is turned off: %s", name, c.Disabled))
			continue
		}
		for _, w := range filesOf(c, dir, h) {
			if !slices.Contains(r.Problems, w) {
				r.Problems = append(r.Problems, w)
			}
		}
	}
	return r
}

// Unmet is what the extension needs and this host does not have.
func (m *Manifest) Unmet(h Host) []string {
	var out []string
	if !enough(h.Version, m.Needs.Nestbox) {
		out = append(out, fmt.Sprintf("needs nestbox %s or newer; this is %s", m.Needs.Nestbox, h.Version))
	}
	if len(m.Needs.Platforms) > 0 && !slices.Contains(m.Needs.Platforms, h.Platform) {
		out = append(out, fmt.Sprintf("runs on %s, not on %s", strings.Join(m.Needs.Platforms, " and "), h.Platform))
	}
	for _, p := range m.Needs.Programs {
		if _, err := h.LookPath(p); err != nil {
			out = append(out, fmt.Sprintf("needs the program %q, which is not in PATH", p))
		}
	}
	return out
}

// filesOf names the files a command runs that are missing or cannot be run.
func filesOf(c Command, dir string, h Host) []string {
	var out []string
	for i, w := range c.Run {
		switch {
		case strings.HasPrefix(w, "./"):
			fi, err := os.Stat(filepath.Join(dir, w))
			switch {
			case err != nil:
				out = append(out, fmt.Sprintf("%s is missing", strings.TrimPrefix(w, "./")))
			case i == 0 && (!fi.Mode().IsRegular() || fi.Mode()&0o111 == 0):
				out = append(out, fmt.Sprintf("%s cannot be run: it is not an executable file", strings.TrimPrefix(w, "./")))
			}
		case i > 0:
		case strings.HasPrefix(w, "/"):
			if fi, err := os.Stat(w); err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
				out = append(out, fmt.Sprintf("%s is missing or cannot be run", w))
			}
		default:
			if _, err := h.LookPath(w); err != nil {
				out = append(out, fmt.Sprintf("the program %q is not in PATH", w))
			}
		}
	}
	return out
}

// Programs are the programs an extension's commands start, each once, as
// they are told to the user: a file of the extension by its name in it.
func (m *Manifest) Programs() []string {
	var out []string
	for _, c := range m.Commands {
		if len(c.Run) == 0 {
			continue
		}
		if p := strings.TrimPrefix(c.Run[0], "./"); !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}
