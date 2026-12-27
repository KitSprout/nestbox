// Package purging deletes a data location in an order by which a purge that
// failed or was cut off can be run again: the database, whose records say what
// else is nestbox's, and the program stay until everything else is gone.
package purging

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/store"
)

// Target is the folder that the data location links to, "" where it is a folder
// itself.
func Target(lay layout.Layout) string {
	fi, err := os.Lstat(lay.Data)
	if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		return ""
	}
	target, err := os.Readlink(lay.Data)
	if err != nil || !fileExists(lay.Data) {
		return "" // it leads nowhere: there is nothing but the link
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(lay.Data), target)
	}
	return target
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Database is where a link leads that the database is: "" for a database that is
// none, or whose link leads on into the data location, with which it goes. There
// says whether anything of it is there, and Away that not even its folder is, as
// when a volume is not mounted.
type Database struct {
	Path        string
	There, Away bool
}

// Linked looks for the database that a link leads to.
func Linked(lay layout.Layout) Database {
	at, linked := follow(lay)
	if !linked {
		return Database{}
	}
	db := Database{Path: named(lay, at)}
	if _, err := os.Stat(filepath.Dir(at)); errors.Is(err, fs.ErrNotExist) {
		db.Away = true
		return db
	}
	if within(lay, at) != "" {
		return Database{}
	}
	files, err := store.DatabaseFiles(at)
	db.There = len(files) > 0 || err != nil
	return db
}

// follow is where the database lies, and whether its place in the data
// location is a link. One that leads in a circle counts as none.
func follow(lay layout.Layout) (at string, linked bool) {
	if fi, err := os.Lstat(lay.DB()); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		return lay.DB(), false
	}
	at, err := fsx.Resolve(lay.DB())
	if err != nil {
		return lay.DB(), false
	}
	return at, true
}

// named is the true path of the file at the path at, beginning with the home as
// that is spelled.
func named(lay layout.Layout, at string) string {
	if p := below(lay.Home, at); p != "" {
		return p
	}
	return real(at)
}

// real is the path at by its folder's true one, where that is there.
func real(at string) string {
	if dir, err := fsx.RealPath(filepath.Dir(at)); err == nil {
		return filepath.Join(dir, filepath.Base(at))
	}
	return at
}

// within is the path in the data location of the file at the path at, "" for one
// that lies elsewhere.
func within(lay layout.Layout, at string) string { return below(lay.Data, at) }

// below is the path in the folder dir, as that is spelled, of the file at the
// path at; "" for one that lies elsewhere.
func below(dir, at string) string {
	folder, err := fsx.RealPath(dir)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(folder, real(at))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.Join(dir, rel)
}

// lead makes the link of the database lead straight to the path at. The way it
// goes now can pass links in the data location, which go before the database
// does.
func lead(lay layout.Layout, at string) error {
	at = real(at)
	if to, err := os.Readlink(lay.DB()); err != nil || to == at {
		return err
	}
	tmp := lay.DB() + ".purge"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Symlink(at, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, lay.DB())
}

// records are the files of the database.
func records(lay layout.Layout) []string {
	return []string{lay.DB(), lay.DB() + "-wal", lay.DB() + "-shm"}
}

// Contents deletes what the data location holds but for the database and the
// program with its link in it. What cannot be deleted does not keep the rest.
func Contents(lay layout.Layout) error {
	keep := append(records(lay), filepath.Dir(lay.Bin()), lay.NestboxVersions())
	if at, linked := follow(lay); linked {
		if err := lead(lay, at); err != nil {
			return err
		}
		if p := within(lay, at); p != "" {
			keep = append(keep, p, p+"-wal", p+"-shm")
		}
	}
	return deleteBut(lay.Data, keep)
}

// deleteBut deletes what the folder dir holds but for the paths of keep and the
// folders that they lie in.
func deleteBut(dir string, keep []string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		switch {
		case slices.Contains(keep, p):
		case slices.ContainsFunc(keep, func(k string) bool { return strings.HasPrefix(k, p+string(filepath.Separator)) }):
			err = errors.Join(err, deleteBut(p, keep))
		default:
			err = errors.Join(err, os.RemoveAll(p))
		}
	}
	return err
}

// Rest deletes what Contents left, the database first, and then the data
// location: the folder, or the link. A folder that it links to stays, empty: it
// is not nestbox's. Where the database is a link, its files go from where it
// leads, and the link after them, by which the next purge finds what is left.
func Rest(lay layout.Layout) error {
	if at, linked := follow(lay); linked {
		files, err := store.DatabaseFiles(at)
		if err != nil {
			return err
		}
		for _, p := range files {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	for _, p := range records(lay) {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if Target(lay) != "" {
		if err := deleteBut(lay.Data, nil); err != nil {
			return err
		}
	}
	return os.RemoveAll(lay.Data)
}
