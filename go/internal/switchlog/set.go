package switchlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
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

// CheckSet refuses a name that is not one folder of the sets.
func CheckSet(name string) error {
	if !strings.HasPrefix(name, setPrefix) || strings.ContainsAny(name, "/\x00") {
		return fmt.Errorf("%q is not the name of a backup set", name)
	}
	return nil
}

// checkPath refuses a path that is absolute, leaves its folder, names it, or
// is not written in its shortest form, by which two could name one place.
func checkPath(p string) error {
	switch {
	case p == "" || p == "." || path.IsAbs(p) || strings.ContainsRune(p, 0):
		return fmt.Errorf("path %q is not one inside the data location", p)
	case slices.Contains(strings.Split(p, "/"), ".."):
		return fmt.Errorf("path %q leaves the data location", p)
	case path.Clean(p) != p:
		return fmt.Errorf("path %q is not in its shortest form", p)
	}
	return nil
}

// kept are the places by which a set is put back, which none of its entries
// may name or hold.
func kept() []string {
	lay := layout.Layout{Data: "/"}
	var out []string
	for _, p := range []string{lay.DBBackups(), lay.SwitchJournal(), lay.SwitchLock()} {
		out = append(out, strings.TrimPrefix(filepath.ToSlash(p), "/"))
	}
	return out
}

// holds says whether the place p is q or a folder above it.
func holds(p, q string) bool { return p == q || strings.HasPrefix(q, p+"/") }

// check refuses a list that cannot be put back as a whole: one unusable entry
// makes the whole list unusable, before anything is moved. No two entries may
// be of one place, and nothing that goes may hold what is put back.
func (l *List) check(name string) error {
	if l.ID != name {
		return fmt.Errorf("it is the list of %q, not of %q", l.ID, name)
	}
	places, copies := map[string]bool{}, map[string]bool{}
	for _, f := range l.Files {
		if err := errors.Join(checkPath(f.Path), checkPath(f.Stored)); err != nil {
			return err
		}
		if _, err := fileMode(f.Mode); err != nil {
			return fmt.Errorf("%s: %w", f.Path, err)
		}
		if places[f.Path] || copies[f.Stored] || f.Stored == listName {
			return fmt.Errorf("%s stands in it twice", f.Path)
		}
		places[f.Path], copies[f.Stored] = true, true
	}
	for _, p := range l.Absent {
		if err := checkPath(p); err != nil {
			return err
		}
		for f := range places {
			if holds(p, f) {
				return fmt.Errorf("%s is to go and to be put back", f)
			}
		}
	}
	for _, k := range kept() {
		for _, f := range l.Files {
			if holds(k, f.Path) || holds(f.Path, k) {
				return fmt.Errorf("%s is no stored data", f.Path)
			}
		}
		for _, p := range l.Absent {
			if holds(p, k) || holds(k, p) {
				return fmt.Errorf("%s is no stored data", p)
			}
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
	if l.Files == nil { // an empty list is one of a host with nothing to save
		return nil, fmt.Errorf("%s names no files", file)
	}
	if err := l.check(filepath.Base(dir)); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return &l, nil
}

// WriteList writes the list of the set in dir, which makes the set complete.
func WriteList(dir string, l *List) error {
	if l.Schema == 0 {
		l.Schema = ListSchema
	}
	if err := l.check(filepath.Base(dir)); err != nil {
		return err
	}
	// The copies are on the disk before the list that says so.
	folders := map[string]bool{}
	for _, f := range l.Files {
		for d := path.Dir(f.Stored); d != "."; d = path.Dir(d) {
			folders[d] = true
		}
	}
	for d := range folders {
		fsx.SyncDir(filepath.Join(dir, filepath.FromSlash(d)))
	}
	if err := write(filepath.Join(dir, listName), l); err != nil {
		return err
	}
	fsx.SyncDir(filepath.Dir(dir))
	return nil
}

// PutBack puts the set name back into the data location: each file whose copy
// is still in the set is moved to its place, what was absent goes, and then the
// set's folder. The caller holds the lock and has ended the warden. It needs no
// free space, and after an interruption it goes on where it stopped. An error
// leaves the data in part: PutBack is to be called again before anything reads
// it.
//
// A set without its list changes nothing and is deleted: it is unfinished, or
// it was put back before an interruption. Who begins to go back to a set on
// purpose therefore looks for its list first. One on a volume that is away is an
// error.
func PutBack(lay layout.Layout, name string) error {
	if err := CheckSet(name); err != nil {
		return err
	}
	if err := fsx.LeadsNowhere(lay.DBBackups()); err != nil {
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
	}
	return DropSet(lay, name)
}

// DropSet deletes the set name, if it is there. The list goes first: a folder
// without it is an unfinished set, which is never put back. What cannot be
// deleted of such a folder does no harm and is left.
func DropSet(lay layout.Layout, name string) error {
	if err := CheckSet(name); err != nil {
		return err
	}
	dir := lay.BackupSet(name)
	if err := os.Remove(filepath.Join(dir, listName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	fsx.SyncDir(dir)
	_ = os.RemoveAll(dir)
	fsx.SyncDir(filepath.Dir(dir))
	return nil
}

// databaseSides end the names of the files that SQLite keeps beside the
// database: what its write-ahead log holds belongs to that one file.
var databaseSides = []string{"-wal", "-shm"}

// Place is where the file stands that a list names by path. The files that
// SQLite keeps beside the database lie where the database itself does: beside
// the file it leads to where it is a link.
func Place(lay layout.Layout, path string) string {
	at := filepath.Join(lay.Data, filepath.FromSlash(path))
	for _, side := range databaseSides {
		if at != lay.DB()+side {
			continue
		}
		if db, err := fsx.Resolve(lay.DB()); err == nil {
			return db + side
		}
	}
	return at
}

func (l *List) putBack(lay layout.Layout, dir string) error {
	inPlace := func(p string) string { return filepath.Join(lay.Data, filepath.FromSlash(p)) }
	place := func(p string) string { return Place(lay, p) }
	if slices.ContainsFunc(l.Absent, func(p string) bool { return inPlace(p) == lay.DB() }) {
		// There was no database: a link in its place is from after the copy was
		// made, and only the link goes, with nothing of what it leads to.
		place = inPlace
	}
	stored := func(f File) string { return filepath.Join(dir, filepath.FromSlash(f.Stored)) }
	left := map[string]bool{} // the places whose copy is still in the set
	database := false
	for _, f := range l.Files {
		database = database || place(f.Path) == lay.DB()
		fi, err := os.Lstat(stored(f))
		switch {
		case errors.Is(err, fs.ErrNotExist): // moved before an interruption
		case err != nil:
			return err
		case !fi.Mode().IsRegular():
			return fmt.Errorf("the copy of %s is not a file", f.Path)
		default:
			left[f.Path] = true
		}
	}
	for _, p := range l.Absent {
		database = database || place(p) == lay.DB()
	}
	if database {
		// What the database's write-ahead log holds belongs to the file that is
		// replaced or goes. Beside a link one lies from before the link was made.
		for _, side := range databaseSides {
			link := lay.DB() + side
			rel, err := filepath.Rel(lay.Data, link)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			at := place(rel)
			var goes []string
			if !l.names(rel) || left[rel] { // else put back before an interruption
				goes = append(goes, at)
			}
			if at != link {
				goes = append(goes, link)
			}
			for _, p := range goes {
				if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			}
		}
	}
	for _, f := range l.Files {
		if !left[f.Path] {
			fsx.SyncDir(filepath.Dir(place(f.Path)))
			continue
		}
		mode, err := fileMode(f.Mode)
		if err != nil {
			return err
		}
		if err := fsx.MoveOver(stored(f), place(f.Path), mode); err != nil {
			return fmt.Errorf("putting %s back: %w", f.Path, err)
		}
	}
	for _, p := range l.Absent {
		if err := os.RemoveAll(place(p)); err != nil {
			return fmt.Errorf("removing %s: %w", p, err)
		}
		fsx.SyncDir(filepath.Dir(place(p)))
	}
	return nil
}

// names says whether the list has a file at path.
func (l *List) names(path string) bool {
	return slices.ContainsFunc(l.Files, func(f File) bool { return f.Path == path })
}

// Set is one complete backup set on the disk.
type Set struct {
	Name string
	List *List
}

// Sets are the complete sets of the data location, the newest first. The error
// names those whose list cannot be read; the others are given all the same.
func Sets(lay layout.Layout) ([]Set, error) {
	names, err := setNames(lay)
	var out []Set
	for _, n := range names {
		l, lerr := ReadList(lay.BackupSet(n))
		if lerr != nil {
			err = errors.Join(err, lerr)
		} else if l != nil {
			out = append(out, Set{Name: n, List: l})
		}
	}
	return out, err
}

// DropSets deletes the sets older than keep, unfinished ones too, once the
// switch that made keep is done. Without a complete set keep it deletes none.
func DropSets(lay layout.Layout, keep string) error {
	if keep == "" {
		return nil
	}
	if l, err := ReadList(lay.BackupSet(keep)); err != nil || l == nil {
		return err
	}
	names, err := setNames(lay)
	for _, n := range names {
		if n < keep {
			err = errors.Join(err, DropSet(lay, n))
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
