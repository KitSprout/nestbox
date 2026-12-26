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

	"nestbox/internal/claudever"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

const (
	databasePath = "state/nestbox.db"
	// storedIn is the folder of the copies inside a set.
	storedIn = "files/"
)

// notCopied are the names in an extension's folder that a set leaves out: the
// code of its versions and its data, which no conversion touches, and its lock.
var notCopied = map[string]bool{"versions": true, "data": true, "data.prev": true, "data.swap": true, "lock": true}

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
	for _, p := range s.mayMake(j.Set) {
		if !slices.Contains(paths, p) {
			l.Absent = append(l.Absent, p)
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
	inUse := func(tx *sql.Tx) (err error) {
		l.Versions.ClaudeCode, err = claudever.InUse(tx)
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

// databaseSides are the contents of the files SQLite keeps beside the
// database, by their paths.
func (s *switching) databaseSides() (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, suffix := range []string{"-wal", "-shm"} {
		b, ok, err := fsx.ReadIfExists(s.lay.DB() + suffix)
		if err != nil {
			return nil, err
		}
		if ok {
			out[databasePath+suffix] = b
		}
	}
	return out, nil
}

func (s *switching) place(p string) string { return filepath.Join(s.lay.Data, filepath.FromSlash(p)) }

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
			case e.IsDir():
				return nil
			}
			// A link counts as the file it points to, whose content is what is
			// converted and put back; one that points to none is passed over.
			if fi, err := os.Stat(at); err != nil || !fi.Mode().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(s.lay.Data, at)
			found[filepath.ToSlash(rel)] = true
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
				at, err := filepath.Glob(s.place(p))
				errs = append(errs, err)
				for _, a := range at {
					if fi, err := os.Stat(a); err == nil && fi.Mode().IsRegular() {
						rel, err := filepath.Rel(s.lay.Data, a)
						errs = append(errs, err)
						found[filepath.ToSlash(rel)] = true
					}
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(found)), errors.Join(errs...)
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
