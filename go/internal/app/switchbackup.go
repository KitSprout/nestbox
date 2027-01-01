package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/extensions/tables"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/textfmt"
	"nestbox/internal/versions"
)

const (
	databasePath = "state/nestbox.db"
	// storedIn is the folder of the copies inside a set.
	storedIn = "files/"
)

// notCopied are the names in an extension's folder that a set leaves out: the
// code of its versions and its data, which no conversion touches, with what a change of
// it that was cut off left beside that, and its lock.
var notCopied = map[string]bool{"versions": true, "data": true, "data.prev": true, "data.copy": true, "data.swap": true, "data.prev.new": true, "data.prev.old": true, "lock": true}

// backup copies everything that a conversion can change into the set the
// journal names, and writes the set's list last, which makes it complete. An
// unfinished set of the same name is made anew. The stored data stays as it is.
func (s *switching) backup(ctx context.Context, j *switchlog.Journal) error {
	if err := switchlog.DropSet(s.lay, j.Set); err != nil {
		return err
	}
	if err := fsx.EnsureDir(s.lay.BackupSet(j.Set)); err != nil {
		return err
	}
	if err := s.clearCutWrites(); err != nil {
		return err
	}
	// What lies beside the database, read before anything opens it.
	sides, err := s.databaseSides()
	if err != nil {
		return err
	}
	l := &switchlog.List{ID: j.Set, WrittenBy: s.version, Formats: map[string]int{},
		Versions: switchlog.Versions{Nestbox: j.From, Extensions: map[string]string{}}}
	forms := formsIn(s.lay, s.decls)
	for _, f := range programFormats(s.decls) {
		i := slices.IndexFunc(forms, hostFormNamed(f.Name))
		if f.Copied && forms[i].Present {
			l.Formats[f.Name] = forms[i].Form
		}
	}
	paths, err := s.dataFiles()
	if err != nil {
		return err
	}
	for _, p := range s.mayMake(j.Set) {
		there, err := s.standsAt(p)
		if err != nil {
			return err
		}
		if !there {
			l.Absent = append(l.Absent, p)
		}
	}
	if err := s.point("copying the database"); err != nil {
		return err
	}
	if err := s.saveDatabase(ctx, l, sides); err != nil {
		return err
	}
	if err := s.point("copying the files"); err != nil {
		return err
	}
	for _, p := range paths {
		b, err := os.ReadFile(s.place(p))
		if errors.Is(err, fs.ErrPermission) {
			return fmt.Errorf("%s may not be read by your account; allow it (chmod u+r %s), then %s", s.place(p), textfmt.ShellQuoted(s.place(p)), startAgain)
		}
		if err != nil {
			return err
		}
		if err := s.save(l, p, b); err != nil {
			return err
		}
		if name, ok := strings.CutSuffix(p, "/record.json"); ok && path.Dir(name) == "extensions" {
			var r struct {
				Version string `json:"version"`
			}
			if json.Unmarshal(b, &r) == nil && r.Version != "" { // one in a folder of the user's has none
				l.Versions.Extensions[path.Base(name)] = r.Version
			}
		}
	}
	if err := s.point("writing the list"); err != nil {
		return err
	}
	l.At = switchlog.At(s.clk.Now())
	return switchlog.WriteList(s.lay.BackupSet(j.Set), l)
}

// saveDatabase saves the database as one file that holds its log. One that is
// damaged or missing is saved as it is, with the files beside it: the copy that
// takes its place in the conversion is gone when the set is put back.
func (s *switching) saveDatabase(ctx context.Context, l *switchlog.List, sides map[string][]byte) error {
	if _, err := s.standsAt(databasePath); err != nil {
		return err
	}
	inUse := func(tx *sql.Tx) (err error) {
		if l.Versions.ClaudeCode, err = versions.ClaudeInUse(tx); err != nil {
			return err
		}
		found, err := tables.InUse(tx)
		maps.Copy(l.Versions.Extensions, found)
		return err
	}
	db, err := store.Snapshot(ctx, s.lay.DB(), inUse)
	if err == nil {
		return s.save(l, databasePath, db)
	}
	if !errors.Is(err, store.ErrMissing) && !store.Damaged(err) {
		return err
	}
	l.Versions.ClaudeCode = ""
	if c := store.NewestCopy(s.lay); c != "" {
		if _, err := store.Snapshot(ctx, c, inUse); err != nil {
			return err
		}
	}
	db, ok, err := fsx.ReadIfExists(s.lay.DB())
	if err != nil {
		return err
	}
	if !ok {
		l.Absent = append(l.Absent, databasePath)
	} else if err := s.save(l, databasePath, db); err != nil {
		return err
	}
	for _, p := range slices.Sorted(maps.Keys(sides)) {
		if err := s.save(l, p, sides[p]); err != nil {
			return err
		}
	}
	return nil
}

const startAgain = "start the update or the install again"

// standsAt says whether a file stands at the path p. What is there and cannot
// be copied is an error that says what to do, a link whose target is away among
// it: taken for absent, it would be deleted when the set is put back.
func (s *switching) standsAt(p string) (bool, error) {
	at := s.lay.Data
	for _, name := range strings.Split(p, "/") {
		at = filepath.Join(at, name)
		fi, err := os.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			if _, err := os.Stat(at); errors.Is(err, fs.ErrNotExist) {
				to, _ := os.Readlink(at)
				return false, fmt.Errorf("%s is a link to %s, which is not there; make it reachable, by mounting its volume say, or remove the link, then %s",
					at, to, startAgain)
			}
		}
	}
	fi, err := os.Stat(at)
	switch {
	case err != nil:
		return false, err
	case fi.IsDir():
		return false, fmt.Errorf("%s is a folder, where nestbox keeps a file; move it away, then %s", at, startAgain)
	case !fi.Mode().IsRegular():
		return false, fmt.Errorf("%s is no file; move it away, then %s", at, startAgain)
	}
	return true, nil
}

// ofCutWrite says whether a file is what a write that was cut left behind: a
// file is replaced by one written beside it under such a name.
func ofCutWrite(name string) bool {
	return strings.HasPrefix(name, ".") && strings.Contains(name, ".tmp-")
}

// clearCutWrites deletes what cut writes of nestbox's own left where the
// conversion works; nobody writes there now.
func (s *switching) clearCutWrites() error {
	var own []string // the files, by their paths
	for _, f := range settings.AllFiles {
		own = append(own, settingsPath(f), copyPath(f.Name()))
		for form := 1; form < settings.FormatVersion; form++ {
			own = append(own, copyPath(settings.FormerCopy(f, form)))
		}
	}
	own = append(own, "logs/"+filepath.Base(s.lay.SwitchLog()))
	var patterns []string
	for _, p := range own {
		patterns = append(patterns, path.Join(path.Dir(p), "."+path.Base(p)+".tmp-*"))
	}
	for _, kind := range []string{"daily", "conversion"} {
		patterns = append(patterns, "state/backups/"+kind+"-*.db.tmp", "state/backups/"+kind+"-*.db.tmp-*")
	}
	left, err := store.CutWrites(s.lay.DB())
	if err != nil {
		return err
	}
	for _, p := range patterns {
		more, err := fsx.Match(s.lay.Data, p)
		if err != nil {
			return err
		}
		left = append(left, more...)
	}
	for _, f := range left {
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// databaseSides are the contents of the files SQLite keeps beside the
// database, by their paths.
func (s *switching) databaseSides() (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, suffix := range []string{"-wal", "-shm"} {
		b, ok, err := fsx.ReadIfExists(s.place(databasePath + suffix))
		if err != nil {
			return nil, err
		}
		if ok {
			out[databasePath+suffix] = b
		}
	}
	return out, nil
}

func (s *switching) place(p string) string { return switchlog.Place(s.lay, p) }

// save writes one copy into the set and enters it in the list.
func (s *switching) save(l *switchlog.List, p string, content []byte) error {
	fi, err := os.Stat(s.place(p))
	if err != nil {
		return err
	}
	stored := storedIn + p
	to := filepath.Join(s.lay.BackupSet(l.ID), filepath.FromSlash(stored))
	if err := os.MkdirAll(filepath.Dir(to), layout.DirMode); err != nil {
		return err
	}
	if err := s.write(to, content, layout.FileMode); err != nil {
		return fmt.Errorf("copying %s: %w", p, err)
	}
	// The time goes with the file when it is put back: it tells what was written first.
	if err := os.Chtimes(to, time.Time{}, fi.ModTime()); err != nil {
		return err
	}
	sum := sha256.Sum256(content)
	l.Files = append(l.Files, switchlog.File{Path: p, Stored: stored, SHA256: hex.EncodeToString(sum[:]),
		Size: int64(len(content)), Mode: switchlog.ModeText(fi.Mode())})
	return nil
}

// dataFiles are the files a set holds beside the database, by their paths in
// the data location: the settings files with all that is in their folder, the
// confirmed copies, what an extension's folder holds beside its versions and
// its data, and every other file that a converter names.
func (s *switching) dataFiles() ([]string, error) {
	found := map[string]bool{}
	walk := func(dir string, skip map[string]bool) error {
		root := s.place(dir)
		if real, err := filepath.EvalSymlinks(root); err == nil { // a walk does not go into a link
			root = real
		}
		return filepath.WalkDir(root, func(at string, e fs.DirEntry, err error) error {
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return nil
			case err != nil:
				return err
			case filepath.Dir(at) == root && skip[e.Name()]:
				if e.IsDir() {
					return fs.SkipDir
				}
				return nil
			case e.IsDir(), ofCutWrite(e.Name()):
				return nil
			}
			// A link counts as the file it points to, whose content is what is
			// converted and put back; one that points to none is passed over.
			if fi, err := os.Stat(at); err != nil || !fi.Mode().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(root, at)
			found[path.Join(dir, filepath.ToSlash(rel))] = true
			return err
		})
	}
	names, err := s.extensions()
	if err != nil {
		return nil, err
	}
	errs := []error{walk("config", nil), walk("state/confirmed", nil)}
	for _, n := range names {
		errs = append(errs, walk("extensions/"+n, notCopied))
	}
	for _, d := range s.decls {
		for _, c := range d.Converters() {
			for _, p := range c.Converts {
				if !isPath(p) {
					continue
				}
				at, err := s.matching(p)
				errs = append(errs, err)
				for _, m := range at {
					found[m] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(found)), errors.Join(errs...)
}

// matching are the files, by their paths, that a pattern names, in order; a
// link counts as the file it points to.
func (s *switching) matching(pattern string) ([]string, error) {
	at, err := fsx.Match(s.lay.Data, pattern)
	var out []string
	for _, a := range at {
		if fi, err := os.Stat(a); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		rel, err := filepath.Rel(s.lay.Data, a)
		if err != nil {
			return nil, err
		}
		out = append(out, filepath.ToSlash(rel))
	}
	return out, err
}

// mayMake are the files, by their paths, that a conversion after the set was
// made may write where there was none.
func (s *switching) mayMake(set string) []string {
	may := map[string]bool{}
	for _, f := range settings.AllFiles {
		may[settingsPath(f)], may[copyPath(f.Name())] = true, true
	}
	for _, d := range s.decls {
		for _, c := range d.Converters() {
			for _, p := range c.Converts {
				if isPath(p) && !strings.Contains(p, "*") {
					may[p] = true
				}
			}
			if c.Makes != nil {
				for _, p := range c.Makes(set) {
					may[p] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(may))
}
