package switchlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// ListSchema is the form of a set's list that this program writes and the
// highest it reads.
const ListSchema = 1

const (
	setPrefix = "set-"
	listName  = "manifest.json"
)

// List is the list of a backup set: the copy of the stored data made before a
// conversion. It is written last, so a set with a list is complete, and it
// alone says how the set is put back.
type List struct {
	Schema    int            `json:"schema"`
	ID        string         `json:"id"`         // the set's name
	WrittenBy string         `json:"written_by"` // the version that made the copy
	At        Time           `json:"at"`
	Versions  Versions       `json:"versions"` // those in use when the copy was made
	Formats   map[string]int `json:"formats"`  // the form of each long-kept format in the copy
	Files     []File         `json:"files"`
	Absent    []string       `json:"absent"` // what was not there, and goes when the set is put back

	unknown extra
}

// Versions are the versions a set was made beside.
type Versions struct {
	Nestbox    string            `json:"nestbox"`
	ClaudeCode string            `json:"claude_code,omitempty"`
	Extensions map[string]string `json:"extensions,omitempty"`

	unknown extra
}

// File is one copied file: Path is its place in the data location, Stored
// that of the copy in the set's folder, both with "/".
type File struct {
	Path   string `json:"path"`
	Stored string `json:"stored"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Mode   string `json:"mode"` // four octal digits

	unknown extra
}

func (l *List) UnmarshalJSON(b []byte) error {
	type plain List
	return decodeOpen(b, (*plain)(l), &l.unknown)
}
func (l List) MarshalJSON() ([]byte, error) {
	type plain List
	if l.Files == nil {
		l.Files = []File{}
	}
	if l.Absent == nil {
		l.Absent = []string{}
	}
	return encodeOpen(plain(l), l.unknown)
}
func (v *Versions) UnmarshalJSON(b []byte) error {
	type plain Versions
	return decodeOpen(b, (*plain)(v), &v.unknown)
}
func (v Versions) MarshalJSON() ([]byte, error) {
	type plain Versions
	return encodeOpen(plain(v), v.unknown)
}
func (f *File) UnmarshalJSON(b []byte) error {
	type plain File
	return decodeOpen(b, (*plain)(f), &f.unknown)
}
func (f File) MarshalJSON() ([]byte, error) {
	type plain File
	return encodeOpen(plain(f), f.unknown)
}

// ModeText is a file's mode as the list holds it.
func ModeText(m fs.FileMode) string { return fmt.Sprintf("%04o", m.Perm()) }

// fileMode reads a mode of the list.
func fileMode(s string) (fs.FileMode, error) {
	n, err := strconv.ParseUint(s, 8, 32)
	if err != nil || len(s) != 4 || n > 0o777 {
		return 0, fmt.Errorf("mode %q is not four octal digits", s)
	}
	return fs.FileMode(n), nil
}

// checkSetName refuses a name that is not one folder of the sets.
func checkSetName(name string) error {
	if !strings.HasPrefix(name, setPrefix) || strings.ContainsAny(name, "/\x00") {
		return fmt.Errorf("%q is not the name of a backup set", name)
	}
	return nil
}

// checkPath refuses a path that is absolute, leaves its folder or names it.
func checkPath(p string) error {
	if p == "" || p == "." || path.IsAbs(p) || strings.ContainsRune(p, 0) {
		return fmt.Errorf("path %q is not one inside the data location", p)
	}
	for _, e := range strings.Split(p, "/") {
		if e == ".." {
			return fmt.Errorf("path %q leaves the data location", p)
		}
	}
	return nil
}

// check refuses a list that cannot be put back as a whole: one unusable entry
// makes the whole list unusable, before anything is moved.
func (l *List) check() error {
	for _, f := range l.Files {
		if err := errors.Join(checkPath(f.Path), checkPath(f.Stored)); err != nil {
			return err
		}
		if _, err := fileMode(f.Mode); err != nil {
			return fmt.Errorf("%s: %w", f.Path, err)
		}
	}
	for _, p := range l.Absent {
		if err := checkPath(p); err != nil {
			return err
		}
	}
	return nil
}

// ReadList reads the list of the set in dir; nil without an error when it has
// none, and then the set is unfinished.
func ReadList(dir string) (*List, error) {
	file := filepath.Join(dir, listName)
	b, ok, err := fsx.ReadIfExists(file)
	if err != nil || !ok {
		return nil, err
	}
	var l List
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if err := checkSchema(file, l.Schema, ListSchema); err != nil {
		return nil, err
	}
	if err := l.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return &l, nil
}

// WriteList writes the list of the set in dir, which makes the set complete.
func WriteList(dir string, l *List) error {
	if l.Schema == 0 {
		l.Schema = ListSchema
	}
	if err := l.check(); err != nil {
		return err
	}
	return write(filepath.Join(dir, listName), l)
}

// PutBack puts the set name back into the data location: each file whose copy
// is still in the set is moved to its place, what was absent goes, and then the
// set's folder. An unfinished set (one without its list) changes nothing and is
// deleted; so is a set that is gone. The caller holds the lock and has ended
// the warden. It needs no free space, and after an interruption it goes on
// where it stopped. An error leaves the data in part: PutBack is to be called
// again before anything reads it.
func PutBack(lay layout.Layout, name string) error {
	if err := checkSetName(name); err != nil {
		return err
	}
	dir := lay.BackupSet(name)
	l, err := ReadList(dir)
	if err != nil {
		return err
	}
	if l != nil {
		if err := l.putBack(lay, dir); err != nil {
			return err
		}
		// The list goes first: a folder without it is an unfinished set,
		// which is deleted and never put back.
		if err := os.Remove(filepath.Join(dir, listName)); err != nil {
			return err
		}
	}
	return os.RemoveAll(dir)
}

func (l *List) putBack(lay layout.Layout, dir string) error {
	place := func(p string) string { return filepath.Join(lay.Data, filepath.FromSlash(p)) }
	for _, f := range l.Files {
		stored := filepath.Join(dir, filepath.FromSlash(f.Stored))
		if _, err := os.Lstat(stored); errors.Is(err, fs.ErrNotExist) {
			continue // moved before an interruption
		} else if err != nil {
			return err
		}
		if place(f.Path) == lay.DB() {
			// What the database's write-ahead log holds belongs to the file that
			// is replaced.
			for _, side := range []string{"-wal", "-shm"} {
				if err := os.Remove(lay.DB() + side); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			}
		}
		mode, err := fileMode(f.Mode)
		if err != nil {
			return err
		}
		if err := fsx.MoveOver(stored, place(f.Path), mode); err != nil {
			return fmt.Errorf("putting %s back: %w", f.Path, err)
		}
	}
	for _, p := range l.Absent {
		if err := os.RemoveAll(place(p)); err != nil {
			return fmt.Errorf("removing %s: %w", p, err)
		}
	}
	return nil
}

// Set is one complete backup set on the disk.
type Set struct {
	Name string
	List *List
}

// Sets are the complete sets of the data location, the newest first. One whose
// list cannot be read is passed over.
func Sets(lay layout.Layout) ([]Set, error) {
	names, err := setNames(lay)
	var out []Set
	for _, n := range names {
		if l, err := ReadList(lay.BackupSet(n)); err == nil && l != nil {
			out = append(out, Set{Name: n, List: l})
		}
	}
	return out, err
}

// DropSets deletes every set but keep, unfinished ones too, once the switch
// that made keep is done.
func DropSets(lay layout.Layout, keep string) error {
	names, err := setNames(lay)
	for _, n := range names {
		if n != keep {
			err = errors.Join(err, os.RemoveAll(lay.BackupSet(n)))
		}
	}
	return err
}

// setNames are the folders of the sets, the newest first by their names.
func setNames(lay layout.Layout) ([]string, error) {
	entries, err := os.ReadDir(lay.DBBackups())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), setPrefix) {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	return names, err
}
