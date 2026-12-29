package backup

// Restoring from the backups: the files a request covers (a session's
// transcripts, or a folder's project and memory folders), each from its
// newest copy among this host's runs, put back to their place or under
// another path. Every copy is checked against its manifest's SHA-256 before
// anything is written; a file already at a target with the copy's content is
// left alone, any other is kept as <name>.pre-restore-<time>, never
// overwritten. Nothing is written over that is not as it was when the restore was
// planned: that is what the user said yes to.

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

	"nestbox/internal/fsx"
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

// there is what a restore found at a target when it was planned, by which the file
// is known again.
type there struct {
	Kind    string    `json:"kind"` // thereFile and so on
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mtime"`
}

// What stands at a target.
const (
	thereFile   = "file"
	thereFolder = "folder"
	thereLink   = "link"
	thereOther  = "other"
)

// lookAt is what is at path now; nil for nothing.
func lookAt(path string) *there {
	st, err := os.Lstat(path)
	if err != nil {
		return nil
	}
	t := there{Kind: thereOther, Size: st.Size(), ModTime: st.ModTime().UTC()}
	switch {
	case st.Mode().IsRegular():
		t.Kind = thereFile
	case st.IsDir():
		t.Kind = thereFolder
	case st.Mode()&fs.ModeSymlink != 0:
		t.Kind = thereLink
	}
	return &t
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
	Exists  bool      `json:"exists"` // something was at Target when planned: it is kept under another name
	Same    bool      `json:"same,omitempty"`
	There   *there    `json:"there,omitempty"` // what that was; nil too where a version before planned it
}

// replaces says that the restore puts the file in the place of another one.
func (it item) replaces() bool { return it.Exists && !it.Same }

// asPlanned says whether a restore may write the file: nothing is at its target, or
// what was there when it was planned and is replaced by it. What is the same as the
// backup is left alone and not asked about.
func (it item) asPlanned() bool {
	now := lookAt(it.Target)
	switch {
	case now == nil:
		return true
	case !it.replaces():
		return false
	case it.There == nil: // of one that a version before planned no more is known; it is kept, as any is
		return true
	}
	return now.Kind == it.There.Kind && now.Size == it.There.Size && now.ModTime.Equal(it.There.ModTime)
}

// changedError: what is at these targets is not what was there when the restore was
// planned.
type changedError struct{ targets []string }

func (e *changedError) Error() string {
	return strings.Join(e.targets, ", ") + " changed since the restore was planned"
}

// unwritableError: a file cannot be written at a target.
type unwritableError struct {
	target string
	err    error
}

func (e *unwritableError) Error() string { return e.target + " cannot be written: " + e.err.Error() }
func (e *unwritableError) Unwrap() error { return e.err }

// unwritable names the target in place of the file that the system refused, which
// is a temporary one beside it.
func unwritable(target string, err error) error {
	var pe *fs.PathError
	var le *os.LinkError
	switch {
	case errors.As(err, &pe):
		err = pe.Err
	case errors.As(err, &le):
		err = le.Err
	}
	return &unwritableError{target, err}
}

// plan is what a restore writes.
type plan struct {
	Items      []item
	Unreadable []string // runs whose manifests could not be read
	Clash      []string // files of older runs where a newer one has a folder, or below what is a file there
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
		return fmt.Errorf("%q is not an absolute path", to)
	}
	to = filepath.Clean(to)
	for _, c := range []struct{ dir, name string }{{dest, "the backup destination"}, {l.Data, "the data location"}} {
		for _, d := range []string{filepath.Clean(c.dir), resolved(c.dir)} {
			for _, p := range []string{to, resolved(to)} {
				if p == d || within(p, d) || within(d, p) {
					return fmt.Errorf("%s overlaps %s; choose a folder that is neither inside it nor holds it", to, c.name)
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
	files, folders := map[string]bool{}, map[string]bool{} // the targets taken, and every folder above one
	bad := map[string]string{}                             // rel -> path, of files whose copies seen so far were not intact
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
			if folders[target] || belowOne(files, target) { // the newer run counts
				p.Clash = append(p.Clash, path)
				continue
			}
			files[target] = true
			for dir := filepath.Dir(target); !folders[dir]; dir = filepath.Dir(dir) {
				folders[dir] = true
			}
			it := item{Rel: e.Rel, Path: path, Target: target, Run: e.Run, SHA256: e.SHA256, Size: e.Size,
				ModTime: e.ModTime, There: lookAt(target)}
			it.Exists = it.There != nil
			it.Same = it.Exists && sameAs(target, it)
			p.Items = append(p.Items, it)
		}
	}
	for _, path := range bad {
		p.Missing = append(p.Missing, path)
	}
	slices.Sort(p.Missing)
	slices.Sort(p.Clash)
	slices.Sort(p.Held)
	slices.SortFunc(p.Items, func(a, b item) int { return strings.Compare(a.Target, b.Target) })
	return p, nil
}

// belowOne says whether one of the files is above path.
func belowOne(files map[string]bool, path string) bool {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if files[dir] {
			return true
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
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
// written, and so does a target where something else is than when the restore was
// planned. A target already holding its copy's content is left alone. Each
// other copy is staged in a temporary file beside its target; only once all
// are staged is anything at a target kept as <target><stamp> and
// the staged file renamed to the target. An error with something in Written comes
// after a part of the files. at, when set, is told each point at which the world can
// have changed: a test changes it there.
func applyRestore(ctx context.Context, l layout.Layout, dest, to string, items []item, stamp string, at func(point string)) (out outcome, err error) {
	if at == nil {
		at = func(string) {}
	}
	if to != "" {
		if err := checkTo(l, dest, to); err != nil {
			return out, err
		}
		to = resolved(to)
	}
	var todo []item
	var changed []string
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
			continue
		}
		if !it.asPlanned() {
			changed = append(changed, it.Target)
		}
		todo = append(todo, it)
	}
	if len(changed) > 0 {
		return out, &changedError{changed}
	}
	temps := make([]string, 0, len(todo))
	var made []string // the folders made for them
	defer func() {
		for _, t := range temps {
			if t != "" {
				_ = os.Remove(t)
			}
		}
		for _, dir := range slices.Backward(made) {
			if err != nil {
				_ = os.Remove(dir) // it stays where something is in it
			}
		}
	}()
	for _, it := range todo {
		dirs, err := makeFolders(filepath.Dir(it.Target))
		made = append(made, dirs...)
		if err != nil {
			return out, unwritable(it.Target, err)
		}
		tmp, err := stage(dest, it, stamp)
		if err != nil {
			return out, err
		}
		temps = append(temps, tmp)
	}
	at("staged")
	for _, it := range todo { // staging took its time
		if !it.asPlanned() {
			changed = append(changed, it.Target)
		}
	}
	if len(changed) > 0 {
		return out, &changedError{changed}
	}
	for i, it := range todo {
		at("next")
		if !it.asPlanned() {
			return out, &changedError{[]string{it.Target}}
		}
		kept := ""
		there := lookAt(it.Target)
		if there != nil {
			if kept, err = keepAside(it.Target, stamp, there.Kind); err != nil {
				return out, unwritable(it.Target, err)
			}
		}
		at("kept")
		if err := place(temps[i], it.Target, there == nil); err != nil {
			if kept != "" {
				putBack(kept, it.Target)
			}
			return out, err
		}
		if kept != "" {
			out.Renamed = append(out.Renamed, renamed{From: it.Target, To: kept})
		}
		temps[i] = ""
		out.Written = append(out.Written, it.Target)
	}
	return out, nil
}

// stampOf is what the names of the files kept by a restore begun at the time end with.
func stampOf(at time.Time) string { return preRestore + at.UTC().Format(runDirLayout) }

// place gives a staged copy its target. Where nothing was there, what has come there
// since is not written over.
func place(staged, target string, free bool) error {
	if free {
		err := os.Link(staged, target)
		if err == nil {
			_ = os.Remove(staged)
			return nil
		}
		if errors.Is(err, fs.ErrExist) {
			return &changedError{[]string{target}}
		}
		// The file system has no hard links.
	}
	if err := os.Rename(staged, target); err != nil {
		return unwritable(target, err)
	}
	return nil
}

// makeFolders makes dir with those above it that are not there, and gives the ones
// it made, the uppermost first.
func makeFolders(dir string) (made []string, err error) {
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); !errors.Is(err, fs.ErrNotExist) || d == filepath.Dir(d) {
			break
		}
		made = append(made, d)
	}
	slices.Reverse(made)
	return made, os.MkdirAll(dir, 0o700)
}

// standing looks at a restore that the end of the warden cut off: what of its files
// was put in place, and which are kept beside them. What the restore left behind is
// cleared away: its staged copies, and the second name of a file not yet replaced.
// A file that was put in place can have been written on since; it counts too.
func standing(items []item, stamp string) (out outcome) {
	for _, it := range items {
		dir, base := filepath.Split(it.Target)
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			if e.Type().IsRegular() && isStaged(e.Name(), base, stamp) {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
		now, err := os.Lstat(it.Target)
		if stamp != "" && it.replaces() {
			kept := it.Target + stamp
			if was, kerr := os.Lstat(kept); kerr == nil {
				if err == nil && !os.SameFile(was, now) {
					out.Written = append(out.Written, it.Target)
					out.Renamed = append(out.Renamed, renamed{From: it.Target, To: kept})
				} else {
					putBack(kept, it.Target)
				}
				continue
			}
		}
		switch {
		case err != nil:
		case it.Same:
			if sameAs(it.Target, it) {
				out.Same = append(out.Same, it.Target)
			}
		case !it.Exists || sameAs(it.Target, it):
			out.Written = append(out.Written, it.Target)
		}
	}
	return out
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

// stagedPrefix begins the names of the copies that the restore with this stamp stages:
// no other file is named so, and a long name of the target does not count.
func stagedPrefix(stamp string) string {
	return ".nestbox-restore-" + strings.TrimPrefix(stamp, preRestore) + "-"
}

// isStaged says whether name is a copy that the restore staged for the file base. A
// version before, which has no stamp, named it after the file, with digits at the end.
func isStaged(name, base, stamp string) bool {
	prefix := stagedPrefix(stamp)
	if stamp == "" {
		prefix = "." + base + ".restore-"
	}
	tail, ok := strings.CutPrefix(name, prefix)
	return ok && tail != "" && strings.Trim(tail, "0123456789") == ""
}

// stage copies it into a temporary file beside its target, checked against
// the manifest, with the manifest's time.
func stage(dest string, it item, stamp string) (string, error) {
	dir := filepath.Dir(it.Target)
	in, err := os.Open(copyPathOf(dest, it.Run, it.Rel))
	if err != nil {
		return "", &mismatchError{Rel: it.Rel, Run: it.Run}
	}
	defer in.Close()
	tmp, err := os.CreateTemp(dir, stagedPrefix(stamp)+"*")
	if err != nil {
		return "", unwritable(it.Target, err)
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
		if pe := (*fs.PathError)(nil); errors.As(err, &pe) && pe.Path == in.Name() {
			return "", &mismatchError{Rel: it.Rel, Run: it.Run}
		}
		return "", unwritable(it.Target, err)
	}
	if n != it.Size || hex.EncodeToString(h.Sum(nil)) != it.SHA256 {
		return "", &mismatchError{Rel: it.Rel, Run: it.Run}
	}
	if err := tmp.Chmod(0o600); err != nil {
		return "", unwritable(it.Target, err)
	}
	if err := fsx.Flush(tmp); err != nil {
		return "", unwritable(it.Target, err)
	}
	if err := tmp.Close(); err != nil {
		return "", unwritable(it.Target, err)
	}
	if err := os.Chtimes(name, it.ModTime, it.ModTime); err != nil {
		return "", unwritable(it.Target, err)
	}
	ok = true
	return name, nil
}

// keepAside keeps what is at target as target+stamp, or with -2, -3 ... when that
// name is taken, and returns the new name. A file has both names from then on, where
// the file system can do that, so that at no moment none is at the target; it is what
// the staged copy then takes the place of. Anything else is renamed.
func keepAside(target, stamp, kind string) (string, error) {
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
		if kind == thereFile && os.Link(target, name) == nil {
			return name, nil
		}
		return name, os.Rename(target, name)
	}
}

// putBack undoes keepAside: the file has its name alone again.
func putBack(kept, target string) {
	now, err := os.Lstat(target)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		_ = os.Rename(kept, target)
	case err == nil:
		if was, err := os.Lstat(kept); err == nil && os.SameFile(was, now) {
			_ = os.Remove(kept)
		}
	}
}
