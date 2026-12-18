package backup

// Restoring from the backups: the files a request covers (a session's
// transcripts, or a folder's project and memory folders), each from its
// newest copy among this host's runs, put back to their place or under
// another path. Every copy is checked against its manifest's SHA-256 before
// anything is written; a file already at a target with the copy's content is
// left alone, any other is renamed <name>.pre-restore-<time> first, never
// overwritten.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/layout"
)

// preRestore is what a file found at a restore's target is renamed with, the
// restore's time after it.
const preRestore = ".pre-restore-"

// errForbidden: a restore never writes into the data location, login data or
// Claude Code's global state file.
var errForbidden = errors.New("a restore never writes into the data location, login data or Claude Code's global state file")

// errLink: a symbolic link on the way below --to.
var errLink = errors.New("a restore does not write through a symbolic link")

// mismatchError is a copy that is not what its manifest records.
type mismatchError struct{ Rel, Run string }

func (e *mismatchError) Error() string {
	return fmt.Sprintf("the copy of %s in %s is missing or does not match its manifest", e.Rel, e.Run)
}

// selection says which files of the backup set a restore covers, by the
// path each file was at.
type selection struct {
	// Locals are sessions' local ids: projects/<any>/<id>.jsonl and
	// every file under projects/<any>/<id>/ (its subagents' transcripts).
	Locals []string
	// Transcripts are recorded transcript paths: the file and every file
	// under the folder of its name without .jsonl.
	Transcripts []string
	// Projects tells which project folders are covered whole.
	Projects func(name string) bool
	// Dirs are folders covered whole (memory folders).
	Dirs []string
}

// covers tells whether the file that was at path is one s covers.
func (s selection) covers(l layout.Layout, path string) bool {
	path = filepath.Clean(path)
	for _, t := range s.Transcripts {
		if t != "" && (path == filepath.Clean(t) || within(path, strings.TrimSuffix(filepath.Clean(t), ".jsonl"))) {
			return true
		}
	}
	for _, d := range s.Dirs {
		if d != "" && within(path, d) {
			return true
		}
	}
	rel, err := filepath.Rel(filepath.Join(l.ConfigDir, "projects"), path)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 2 {
		return false
	}
	if s.Projects != nil && s.Projects(parts[0]) {
		return true
	}
	for _, id := range s.Locals {
		if id != "" && (len(parts) == 2 && parts[1] == id+".jsonl" || len(parts) > 2 && parts[1] == id) {
			return true
		}
	}
	return false
}

// item is one file a restore writes.
type item struct {
	Rel     string    `json:"rel"`
	Path    string    `json:"path"`   // where the file was
	Target  string    `json:"target"` // where it is written
	Run     string    `json:"run"`
	SHA256  string    `json:"sha256"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mtime"`
	Exists  bool      `json:"exists"` // something was at Target when planned: it is renamed first
	Same    bool      `json:"same,omitempty"`
}

// plan is what a restore writes.
type plan struct {
	Items      []item
	Unreadable []string // runs whose manifests could not be read
	Missing    []string // files covered whose every copy is missing or of the wrong size
	// Held are the local ids of every session record the readable runs
	// hold, covered or not: what a restore by name can find.
	Held []string
}

// checkTo refuses a --to that is not absolute, or lies inside, is or holds
// the backup destination or the data location, as written or with its links
// followed.
func checkTo(l layout.Layout, dest, to string) error {
	if !filepath.IsAbs(to) {
		return fmt.Errorf("--to needs an absolute path: %q", to)
	}
	to = filepath.Clean(to)
	for _, c := range []struct{ dir, name string }{{dest, "the backup destination"}, {l.Data, "the data location"}} {
		for _, d := range []string{filepath.Clean(c.dir), resolved(c.dir)} {
			for _, p := range []string{to, resolved(to)} {
				if p == d || within(p, d) || within(d, p) {
					return fmt.Errorf("--to %s overlaps %s; choose a folder that is neither inside it nor holds it", to, c.name)
				}
			}
		}
	}
	return nil
}

// linkBelow tells whether an existing component of path below root (root
// itself not included) is a symbolic link. --to is taken with its own links
// followed (on macOS /tmp is one); what lies below it is what a restore
// creates or writes through.
func linkBelow(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return true
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		if err != nil {
			return false
		}
		if st.Mode()&fs.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// makePlan finds, for every file sel covers, its newest intact copy among
// the runs under names: a copy that is missing or of the wrong size gives
// way to the same file's copy in an older run, and a file with no intact
// copy is listed in Missing while the rest is restored. Each goes back to
// its place, or with to under to at its name in the backup set.
func makePlan(l layout.Layout, dest string, names []string, sel selection, to string) (plan, error) {
	if to != "" {
		if err := checkTo(l, dest, to); err != nil {
			return plan{}, err
		}
		to = resolved(to)
	}
	if err := checkDestination(dest); err != nil {
		return plan{}, err
	}
	sn := takeSnapshot(dest, names)
	var p plan
	for _, d := range sn.damaged {
		p.Unreadable = append(p.Unreadable, d.Run)
	}
	seen := map[string]bool{}
	bad := map[string]string{} // rel -> path, of files whose copies seen so far were not intact
	held := map[string]bool{}
	for _, r := range sn.readable {
		for _, e := range r.m.Files {
			path := filepath.Clean(e.Path)
			if id := transcriptID(l, path); id != "" && !held[id] {
				held[id] = true
				p.Held = append(p.Held, id)
			}
			if seen[e.Rel] || !filepath.IsAbs(e.Path) || !filepath.IsLocal(filepath.FromSlash(e.Run)) ||
				!filepath.IsLocal(filepath.FromSlash(e.Rel)) || !sel.covers(l, path) {
				continue
			}
			if !copyIntact(dest, e) {
				bad[e.Rel] = path
				continue
			}
			seen[e.Rel] = true
			delete(bad, e.Rel)
			target := path
			if to != "" {
				target = filepath.Join(to, filepath.FromSlash(e.Rel))
				if linkBelow(to, target) {
					return plan{}, fmt.Errorf("%s: %w", target, errLink)
				}
			}
			if forbidden(l, target) {
				return plan{}, fmt.Errorf("%s: %w", target, errForbidden)
			}
			_, err := os.Lstat(target)
			it := item{Rel: e.Rel, Path: path, Target: target, Run: e.Run, SHA256: e.SHA256, Size: e.Size,
				ModTime: e.ModTime, Exists: err == nil}
			it.Same = it.Exists && sameAs(target, it)
			p.Items = append(p.Items, it)
		}
	}
	for _, path := range bad {
		p.Missing = append(p.Missing, path)
	}
	slices.Sort(p.Missing)
	slices.Sort(p.Held)
	slices.SortFunc(p.Items, func(a, b item) int { return strings.Compare(a.Target, b.Target) })
	return p, nil
}

// transcriptID is the local id of a session record,
// projects/<any>/<id>.jsonl under the config folder; "" for any other file.
func transcriptID(l layout.Layout, path string) string {
	rel, err := filepath.Rel(filepath.Join(l.ConfigDir, "projects"), path)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) != 2 || !strings.HasSuffix(parts[1], ".jsonl") {
		return ""
	}
	return strings.TrimSuffix(parts[1], ".jsonl")
}

// forbidden: a restore never writes target, also when a link leads there.
func forbidden(l layout.Layout, target string) bool {
	for _, p := range []string{target, resolved(target)} {
		if filepath.Base(p) == credentialsName || p == l.GlobalConfig() {
			return true
		}
		for _, d := range []string{l.Data, resolved(l.Data)} {
			if d != "" && (p == d || within(p, d)) {
				return true
			}
		}
	}
	return false
}

// renamed is a file a restore found at a target and kept under another name.
type renamed struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// outcome is what a restore did.
type outcome struct {
	Written []string  `json:"written"`
	Renamed []renamed `json:"renamed"`
	Same    []string  `json:"same"`
}

// applyRestore restores items. First every copy is checked against its
// manifest: one that differs refuses the whole restore before anything is
// written. A target already holding its copy's content is left alone. Each
// other copy is staged in a temporary file beside its target; only once all
// are staged is anything at a target renamed <target>.pre-restore-<at> and
// the staged file renamed to the target.
func applyRestore(ctx context.Context, l layout.Layout, dest, to string, items []item, at time.Time) (outcome, error) {
	var out outcome
	if to != "" {
		if err := checkTo(l, dest, to); err != nil {
			return out, err
		}
		to = resolved(to)
	}
	var todo []item
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if forbidden(l, it.Target) {
			return out, fmt.Errorf("%s: %w", it.Target, errForbidden)
		}
		if to != "" && linkBelow(to, it.Target) {
			return out, fmt.Errorf("%s: %w", it.Target, errLink)
		}
		if err := verifyCopy(dest, it); err != nil {
			return out, err
		}
		if sameAs(it.Target, it) {
			out.Same = append(out.Same, it.Target)
		} else {
			todo = append(todo, it)
		}
	}
	temps := make([]string, 0, len(todo))
	defer func() {
		for _, t := range temps {
			if t != "" {
				_ = os.Remove(t)
			}
		}
	}()
	for _, it := range todo {
		tmp, err := stage(dest, it)
		if err != nil {
			return out, err
		}
		temps = append(temps, tmp)
	}
	stamp := preRestore + at.UTC().Format(runDirLayout)
	for i, it := range todo {
		kept := ""
		if _, err := os.Lstat(it.Target); err == nil {
			if kept, err = keepAside(it.Target, stamp); err != nil {
				return out, fmt.Errorf("keeping %s aside: %w", it.Target, err)
			}
			out.Renamed = append(out.Renamed, renamed{From: it.Target, To: kept})
		}
		if err := os.Rename(temps[i], it.Target); err != nil {
			if kept != "" && os.Rename(kept, it.Target) == nil {
				out.Renamed = out.Renamed[:len(out.Renamed)-1]
			}
			return out, err
		}
		temps[i] = ""
		out.Written = append(out.Written, it.Target)
	}
	return out, nil
}

// verifyCopy checks the copy of it against its manifest's SHA-256 and size.
func verifyCopy(dest string, it item) error {
	f, err := os.Open(copyPathOf(dest, it.Run, it.Rel))
	if err != nil {
		return &mismatchError{Rel: it.Rel, Run: it.Run}
	}
	defer f.Close()
	sum, n, err := hashOf(f)
	if err != nil || n != it.Size || sum != it.SHA256 {
		return &mismatchError{Rel: it.Rel, Run: it.Run}
	}
	return nil
}

// sameAs: the regular file at path holds the copy's content.
func sameAs(path string, it item) bool {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() != it.Size {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sum, n, err := hashOf(f)
	return err == nil && n == it.Size && sum == it.SHA256
}

func hashOf(r io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, r)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

// stage copies it into a temporary file beside its target, checked against
// the manifest, with the manifest's time.
func stage(dest string, it item) (string, error) {
	dir := filepath.Dir(it.Target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	in, err := os.Open(copyPathOf(dest, it.Run, it.Rel))
	if err != nil {
		return "", &mismatchError{Rel: it.Rel, Run: it.Run}
	}
	defer in.Close()
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(it.Target)+".restore-*")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(name)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), in)
	if err != nil {
		return "", err
	}
	if n != it.Size || hex.EncodeToString(h.Sum(nil)) != it.SHA256 {
		return "", &mismatchError{Rel: it.Rel, Run: it.Run}
	}
	if err := tmp.Chmod(0o600); err != nil {
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Chtimes(name, it.ModTime, it.ModTime); err != nil {
		return "", err
	}
	ok = true
	return name, nil
}

// keepAside renames what is at target to target+stamp, or with -2, -3 ...
// when that name is taken, and returns the new name.
func keepAside(target, stamp string) (string, error) {
	for i := 1; ; i++ {
		name := target + stamp
		if i > 1 {
			name += "-" + strconv.Itoa(i)
		}
		if _, err := os.Lstat(name); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		return name, os.Rename(target, name)
	}
}
