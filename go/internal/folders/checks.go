package folders

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/fsx"
	"nestbox/internal/proc"
)

// refuse is a refusal of a change for its content.
func refuse(code, format string, a ...any) error {
	return change.Refuse(code, fmt.Sprintf(format, a...))
}

// resolveLoose is a path with links followed as far as it exists; the rest,
// which does not exist yet, is kept as it is.
func resolveLoose(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for d := p; ; {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(d)
		if parent == d {
			return p
		}
		rest = filepath.Join(filepath.Base(d), rest)
		d = parent
	}
}

// within reports whether child lies inside parent (and is not parent).
func within(child, parent string) bool {
	return child != parent && strings.HasPrefix(child, strings.TrimSuffix(parent, "/")+"/")
}

// sameFolder reports whether path leads to the folder real: by its resolved path,
// or on macOS because the system says so, which takes the two ways of writing a
// letter with an accent for one name.
func sameFolder(path, real string) bool {
	if resolveLoose(path) == real {
		return true
	}
	same, err := fsx.SameFile(path, real)
	return runtime.GOOS == "darwin" && err == nil && same
}

// home is the home directory as the warden gives it to services: the layout's,
// with links resolved.
func (m *Module) home() string { return resolveLoose(m.c.Layout().Home) }

// absolute makes a path the caller typed absolute: a relative one is taken
// from the working folder of the command that asked.
func (m *Module) absolute(p string, caller core.Caller) (string, error) {
	if filepath.IsAbs(p) {
		return p, nil
	}
	if caller.PID > 0 {
		if cwd, err := proc.Cwd(caller.PID); err == nil && cwd != "" {
			return filepath.Join(cwd, p), nil
		}
	}
	return "", refuse("relative_path", "%q is not an absolute path, and the folder it is relative to is not known; give the full path.", p)
}

// checkAddPath runs the checks before adding a folder and returns its
// resolved path, spelled as it is on disk.
func (m *Module) checkAddPath(raw string, caller core.Caller) (string, error) {
	p, err := m.absolute(raw, caller)
	if err != nil {
		return "", err
	}
	real, err := realPath(p)
	if err != nil {
		if os.IsNotExist(err) {
			return "", refuse("path_missing", "%s does not exist; give an existing folder.", p)
		}
		return "", refuse("not_a_folder", "%s cannot be used as a folder (%v); give another folder.", p, err)
	}
	lay := m.c.Layout()
	home := m.home()
	data, entryDir := resolveLoose(lay.Data), resolveLoose(lay.Entry)
	switch {
	case real == "/":
		return "", refuse("root_folder", "The file system root cannot be a folder; give a project folder.")
	case real == resolveLoose(lay.ConfigDir):
		return "", refuse("config_folder", "%s is Claude Code's config folder, not a project folder; give a project folder.", real)
	case real == data || within(real, data):
		return "", refuse("data_location", "%s is nestbox's data location; give a project folder.", real)
	case real == entryDir || within(real, entryDir):
		return "", refuse("entry_folder", "%s is the host entry's working folder, which nestbox keeps; give another folder.", real)
	case real != home && (within(data, real) || within(entryDir, real)):
		return "", refuse("contains_data", "%s contains nestbox's data location or the host entry's working folder; give a folder inside neither.", real)
	}
	for _, e := range m.list() {
		if sameFolder(e.Path, real) {
			return "", refuse("already_listed", "%s is already on the list as %s; nestbox folders shows it.", real, e.Short)
		}
	}
	if m.opts.served(real) {
		return "", refuse("already_served", "A Claude Code service already serves %s; a second one is refused; stop it, or give another folder.", real)
	}
	if real == home {
		if _, err := os.ReadDir(real); err != nil {
			return "", refuse("home_not_listable", "The home directory %s cannot be listed (%v), so it cannot be a folder; give a project folder.", real, err)
		}
	}
	return real, nil
}

// parseWhen reads a time with its zone, a date and time in the host's
// zone, or a duration from now (3h, 2d, 1w) as a time.
func parseWhen(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, fmt.Errorf("no time given")
	}
	if d, ok := parseSpan(s); ok {
		return now.Add(d), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	for _, l := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(l, s, now.Location()); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a time in the host's zone, such as 2026-12-20 09:00, or a duration, such as 3h, 2d or 1w", s)
}

// parseSpan reads a duration; days and weeks are accepted beside Go's units.
func parseSpan(s string) (time.Duration, bool) {
	if d, err := time.ParseDuration(s); err == nil {
		return d, true
	}
	var n int
	var unit string
	if _, err := fmt.Sscanf(s, "%d%s", &n, &unit); err == nil && n > 0 {
		switch unit {
		case "d":
			return time.Duration(n) * 24 * time.Hour, true
		case "w":
			return time.Duration(n) * 7 * 24 * time.Hour, true
		}
	}
	return 0, false
}

// whenText is a time as the confirmations and events show it.
func whenText(t time.Time) string { return t.Format("2006-01-02 15:04") }
