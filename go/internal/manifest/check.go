package manifest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/proc"
)

// Host is what an extension is checked against.
type Host struct {
	Version  string // the running nestbox's
	Platform string // linux or macos
	// LookPath finds a program in PATH.
	LookPath func(name string) (string, error)
	// MaxBodyKB is the host's messaging.max_body_kb, above which an inbox
	// extension's own limit may not be; 0: no limit, or not known.
	MaxBodyKB int
	// Words are the first words of nestbox's own commands, which no extension's name
	// may be; nil where that is not looked at.
	Words []string
}

// NameTaken is why an extension that has the name of a command of nestbox's own cannot
// be used.
const NameTaken = "nestbox has a command of this name"

// ThisHost is the host of this process.
func ThisHost(version string) Host {
	platform := runtime.GOOS
	if platform == "darwin" {
		platform = "macos"
	}
	return Host{Version: version, Platform: platform, LookPath: proc.LookPath}
}

// Load reads the manifest of the extension in dir. The error names what is
// wrong, each problem apart in a *ManifestError; one that asks for something
// this nestbox does not run yet is not given either, so that no part of the
// extension is run.
func Load(dir string, h Host) (*Manifest, error) {
	m, err := read(dir, h)
	if err == nil && len(m.NotRun) > 0 {
		return nil, &ManifestError{Problems: []string{m.NotRunText()}, Rests: true, Whole: m, Version: m.Version, Brief: m.Brief}
	}
	return m, err
}

// read is Load that also gives a manifest that asks for something this nestbox
// does not run yet.
func read(dir string, h Host) (*Manifest, error) {
	b, ok, err := fsx.ReadIfExists(filepath.Join(dir, File))
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return nil, &ManifestError{Problems: []string{fmt.Sprintf("%s cannot be read: %v", File, err)}}
	case !ok:
		return nil, &ManifestError{Problems: []string{fmt.Sprintf("there is no %s in %s", File, dir)}}
	}
	return Parse(b, h.Version)
}

// Report is what a check of an extension found.
type Report struct {
	Manifest *Manifest // nil when it cannot be read
	// Former says that it is written for an interface that is served no more, which is the
	// one problem then.
	Former bool
	// Problems keep it from being installed; Warnings do not.
	Problems []string
	Warnings []string
	// Missing is how many of the Problems, the last ones, are each of one program that
	// an extension that was prepared runs and that is not there (CheckPrepared).
	Missing int
	// Environment is the entry of the manifest's environment that is tried
	// first (Check) or that is used (CheckPrepared); nil when there is none.
	Environment *Environment
}

// OK says whether the extension can be installed.
func (r Report) OK() bool { return len(r.Problems) == 0 }

// Check checks the extension in dir before it is installed: its manifest,
// the files its commands run, the document it names and what it needs of the
// host. With an environment, the first entry whose programs are there is the
// one tried first; one without a setup is looked at with its path, and passed
// over when a command's program is not found. Nothing of it is run.
func Check(dir string, h Host) Report {
	r := load(dir, h)
	if r.Manifest == nil {
		return r
	}
	m := r.Manifest
	r.Warnings = append(r.Warnings, m.Notes...)
	if f, ok := strings.CutPrefix(m.Docs, "./"); ok {
		if fi, err := os.Stat(filepath.Join(dir, f)); err != nil || !fi.Mode().IsRegular() {
			r.Warnings = append(r.Warnings, "docs names "+f+", and there is no such file")
		}
	}
	if len(m.Environment) == 0 {
		r.Problems = append(r.Problems, m.Targets(dir, h, nil)...)
		return r
	}
	var why []string
	for i := range m.Environment {
		e := &m.Environment[i]
		if miss := e.Unmet(h); miss != "" {
			why = append(why, e.Name+": "+miss)
			continue
		}
		if len(e.Setup) == 0 {
			if t := m.Targets(dir, h, e.Dirs(dir)); len(t) > 0 {
				why = append(why, e.Name+": "+t[0])
				continue
			}
		}
		r.Environment = e
		return r
	}
	r.Problems = append(r.Problems, "no environment can be prepared: "+strings.Join(why, "; "))
	return r
}

// CheckPrepared checks the extension in dir as it was prepared with the
// entry env of its environment, as it is installed: the entry is still
// there, its folders too, and the commands' programs are found with it.
func CheckPrepared(dir string, h Host, env string) Report {
	r := load(dir, h)
	if r.Manifest == nil {
		return r
	}
	var dirs []string
	if len(r.Manifest.Environment) > 0 {
		if r.Environment = r.Manifest.Prepared(dir, env); r.Environment == nil {
			r.Problems = append(r.Problems, EnvMissing)
			return r
		}
		dirs = r.Environment.Dirs(dir)
	}
	missing := r.Manifest.Targets(dir, h, dirs)
	r.Problems, r.Missing = append(r.Problems, missing...), len(missing)
	return r
}

// EnvMissing is the problem of an extension whose environment is not
// prepared, or no longer whole.
const EnvMissing = "its environment is missing"

// Prepared is the entry env of the manifest's environment as it was
// prepared in dir; nil when the manifest no longer has it or a folder of its
// path is gone.
func (m *Manifest) Prepared(dir, env string) *Environment {
	e := m.Env(env)
	if e == nil {
		return nil
	}
	for _, d := range e.Dirs(dir) {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			return nil
		}
	}
	return e
}

// load reads the manifest in dir into a report, with what it needs of the
// host and the commands that are turned off.
func load(dir string, h Host) Report {
	m, err := read(dir, h)
	if err != nil {
		var me *ManifestError
		if errors.As(err, &me) {
			return Report{Problems: me.Problems, Former: me.Former}
		}
		return Report{Problems: []string{err.Error()}}
	}
	r := Report{Manifest: m, Problems: m.Unmet(h)}
	if why := m.NotRunText(); why != "" {
		r.Problems = append(r.Problems, why)
	}
	if p := m.InboxProblem(h.MaxBodyKB); p != "" {
		r.Problems = append(r.Problems, p)
	}
	for _, c := range m.Commands {
		if c.Disabled != "" {
			name := "a command"
			if c.Name != "" {
				name = fmt.Sprintf("%q", c.Name)
			}
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s is turned off: %s", name, c.Disabled))
		}
	}
	return r
}

// runs are the commands and, as commands, what is run for the items the
// extension takes and for the report.
func (m *Manifest) runs() []Command {
	out := slices.Clone(m.Commands)
	if m.Messages != nil {
		for _, t := range m.Messages.Subscribe {
			out = append(out, Command{Run: t.Run})
		}
	}
	if m.Fetch != nil {
		out = append(out, Command{Run: m.Fetch.Run})
	}
	if m.Report != nil {
		out = append(out, Command{Run: m.Report.Run})
	}
	if m.Health != nil {
		out = append(out, Command{Run: m.Health.Run})
	}
	if m.Service != nil {
		out = append(out, Command{Run: m.Service.Run})
	}
	return out
}

// Targets names the files the commands run that are missing or cannot be
// run, a program without a path looked up in dirs first, then in PATH.
func (m *Manifest) Targets(dir string, h Host, dirs []string) []string {
	var out []string
	for _, c := range m.runs() {
		if c.Disabled != "" {
			continue
		}
		for _, w := range FilesOf(c, dir, h, dirs) {
			if !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	return out
}

// Unmet is the first program the entry needs that is not in PATH, as it is
// told; "" when there is none.
func (e *Environment) Unmet(h Host) string {
	for _, p := range e.Needs {
		if _, err := h.LookPath(p); err != nil {
			return fmt.Sprintf("needs the program %q, which is not in PATH", p)
		}
	}
	return ""
}

// InDirs finds the program name in the first of dirs that has it as an
// executable file; "" when none does.
func InDirs(name string, dirs []string) string {
	for _, d := range dirs {
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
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

// FilesOf names the files a command runs that are missing or cannot be run.
func FilesOf(c Command, dir string, h Host, dirs []string) []string {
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
		case InDirs(w, dirs) != "":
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
	for _, c := range m.runs() {
		if len(c.Run) == 0 {
			continue
		}
		if p := strings.TrimPrefix(c.Run[0], "./"); !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}
