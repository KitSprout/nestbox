package switching

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// ListName is the name of a set's list in the set's folder. It is written
// last, so a set without it is unfinished.
const ListName = "manifest.json"

// SetFile is one file of a set. Path is its place in the data location,
// Stored its copy in the set's folder, Mode the permissions it has at its
// place, in octal.
type SetFile struct {
	Path   string `json:"path"`
	Stored string `json:"stored"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Mode   string `json:"mode"`
}

// SetVersions are the versions in use when the set was made.
type SetVersions struct {
	Nestbox    string            `json:"nestbox"`
	ClaudeCode string            `json:"claude_code,omitempty"`
	Extensions map[string]string `json:"extensions,omitempty"`
}

// SetList is the list of a backup set: the data as it was before a
// conversion, and what was not there then.
type SetList struct {
	Schema    int            `json:"schema"`
	ID        string         `json:"id"`
	WrittenBy string         `json:"written_by"`
	At        Time           `json:"at"`
	Versions  SetVersions    `json:"versions"`
	Formats   map[string]int `json:"formats"`
	Files     []SetFile      `json:"files"`
	Absent    []string       `json:"absent"`
}

// ErrNoList: the set has no list, so it is unfinished or gone.
var ErrNoList = errors.New("the backup set has no list")

// setFolder is the folder of the set name, which is one path element.
func setFolder(lay layout.Layout, name string) (string, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return "", fmt.Errorf("%q is not the name of a backup set", name)
	}
	return lay.BackupSet(name), nil
}

// ReadSet reads and checks the list of the set name; ErrNoList when it has
// none.
func ReadSet(lay layout.Layout, name string) (SetList, error) {
	dir, err := setFolder(lay, name)
	if err != nil {
		return SetList{}, err
	}
	path := filepath.Join(dir, ListName)
	b, ok, err := fsx.ReadIfExists(path)
	if err != nil {
		return SetList{}, err
	}
	if !ok {
		return SetList{}, ErrNoList
	}
	var l SetList
	if err := json.Unmarshal(b, &l); err != nil {
		return SetList{}, fmt.Errorf("the list of the backup set %s cannot be read: %w", name, err)
	}
	if l.Schema != Schema || l.ID != name {
		return SetList{}, fmt.Errorf("the list of the backup set %s has the schema %d and the id %q", name, l.Schema, l.ID)
	}
	return l, l.check(lay)
}

// inside says whether p is a path relative to a folder and inside it. Any
// ".." makes it unusable, also one that leads back inside.
func inside(p string) bool {
	return filepath.IsLocal(p) && filepath.ToSlash(filepath.Clean(p)) == p && p != "."
}

// under says whether p is dir or lies in it, both relative with "/".
func under(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// check refuses the whole list when one entry of it cannot be used, so that
// nothing is moved by half.
func (l SetList) check(lay layout.Layout) error {
	if l.Files == nil { // an empty list is one of a host with nothing to save
		return errors.New("the list of the backup set names no files")
	}
	// What the switch itself works with is never put back or deleted.
	keep := []string{}
	for _, p := range []string{lay.DBBackups(), lay.SwitchJournal(), lay.SwitchLock()} {
		if rel, err := filepath.Rel(lay.Data, p); err == nil {
			keep = append(keep, filepath.ToSlash(rel))
		}
	}
	paths, stored := map[string]bool{}, map[string]bool{}
	for _, f := range l.Files {
		if paths[f.Path] || stored[f.Stored] {
			return fmt.Errorf("the list of the backup set names %q kept as %q twice", f.Path, f.Stored)
		}
		paths[f.Path], stored[f.Stored] = true, true
		if slices.ContainsFunc(keep, func(k string) bool { return under(f.Path, k) || under(k, f.Path) }) {
			return fmt.Errorf("the list of the backup set names %q, which the switch itself uses", f.Path)
		}
		if !inside(f.Path) || !inside(f.Stored) {
			return fmt.Errorf("the list of the backup set names %q kept as %q, which is not a path inside", f.Path, f.Stored)
		}
		if _, err := f.mode(); err != nil {
			return err
		}
	}
	for _, p := range l.Absent {
		if !inside(p) {
			return fmt.Errorf("the list of the backup set names %q, which is not a path inside", p)
		}
		if slices.ContainsFunc(keep, func(k string) bool { return under(k, p) || under(p, k) }) ||
			slices.ContainsFunc(l.Files, func(f SetFile) bool { return under(f.Path, p) }) {
			return fmt.Errorf("the list of the backup set names %q as absent, which holds what stays", p)
		}
	}
	return nil
}

func (f SetFile) mode() (fs.FileMode, error) {
	m, err := strconv.ParseUint(f.Mode, 8, 32)
	if err != nil || len(f.Mode) != 4 || m > 0o777 {
		return 0, fmt.Errorf("the list of the backup set gives %s the mode %q, not four octal digits", f.Path, f.Mode)
	}
	return fs.FileMode(m), nil
}

// PutBack puts the data back as the set name holds it: each file whose copy
// is still in the set is moved to its place, what was not there goes, then the
// set's folder. Moving needs no free space, and doing it again after a cut
// goes on where it stopped. The caller holds the lock (Lock) and no warden
// runs. ErrNoList when the set is unfinished, with nothing moved.
func PutBack(lay layout.Layout, name string) error {
	l, err := ReadSet(lay, name)
	if err != nil {
		return err
	}
	set, err := setFolder(lay, name)
	if err != nil {
		return err
	}
	place := func(p string) string { return filepath.Join(lay.Data, filepath.FromSlash(p)) }
	// The database's own side files belong to the database that is replaced or
	// goes, as long as it has not been replaced. SQLite keeps them beside the
	// file itself, also where the database's place is a symbolic link.
	removeSides := func() error {
		at := []string{lay.DB()}
		if file, err := filepath.EvalSymlinks(lay.DB()); err == nil && file != lay.DB() {
			at = append(at, file)
		}
		for _, db := range at {
			for _, side := range []string{"-wal", "-shm"} {
				if err := os.Remove(db + side); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			}
		}
		return nil
	}
	if slices.ContainsFunc(l.Absent, func(p string) bool { return place(p) == lay.DB() }) {
		if err := removeSides(); err != nil {
			return err
		}
	}
	for _, f := range l.Files {
		if place(f.Path) != lay.DB() {
			continue
		}
		if _, err := os.Lstat(filepath.Join(set, filepath.FromSlash(f.Stored))); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := removeSides(); err != nil {
			return err
		}
	}
	// Every folder is flushed at the end, those of files moved before a cut
	// too: after it the set is deleted.
	folders := map[string]bool{}
	for _, f := range l.Files {
		from, to := filepath.Join(set, filepath.FromSlash(f.Stored)), place(f.Path)
		folders[filepath.Dir(to)] = true
		fi, err := os.Lstat(from)
		if errors.Is(err, fs.ErrNotExist) {
			continue // moved before a cut
		}
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s in the backup set is not a regular file", f.Stored)
		}
		mode, err := f.mode()
		if err != nil {
			return err
		}
		if err := fsx.MoveFile(from, to, mode); err != nil {
			return err
		}
	}
	for _, p := range l.Absent {
		if err := os.RemoveAll(place(p)); err != nil {
			return err
		}
		folders[filepath.Dir(place(p))] = true
	}
	for dir := range folders {
		fsx.SyncDir(dir)
	}
	return DeleteSet(lay, name)
}

// DeleteSet deletes the set name, its list first, so that a cut leaves an
// unfinished set and never a list whose files are gone. Without its list the
// rest does no harm, and what cannot be deleted of it is left.
func DeleteSet(lay layout.Layout, name string) error {
	set, err := setFolder(lay, name)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(set, ListName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	fsx.SyncDir(set)
	_ = os.RemoveAll(set)
	fsx.SyncDir(filepath.Dir(set))
	return nil
}

// lockLook is how often a waiting Lock looks again.
const lockLook = 100 * time.Millisecond

// Lock takes the lock over the data that a switch converts and waits while
// another process holds it: a command of a driver that is gone ends by itself
// and lets it go.
func Lock(ctx context.Context, clk clock.Clock, lay layout.Layout) (release func(), err error) {
	for {
		release, err = fsx.TryLock(lay.SwitchLock())
		if !errors.Is(err, fsx.ErrLocked) {
			return release, err
		}
		if err := clock.Sleep(ctx, clk, lockLook); err != nil {
			return nil, err
		}
	}
}
