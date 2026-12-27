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

	"nestbox/internal/layout"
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

// records are the files of the database.
func records(lay layout.Layout) []string {
	return []string{lay.DB(), lay.DB() + "-wal", lay.DB() + "-shm"}
}

// Contents deletes what the data location holds but for the database and the
// program with its link in it. What cannot be deleted does not keep the rest.
func Contents(lay layout.Layout) error {
	return deleteBut(lay.Data, append(records(lay), filepath.Dir(lay.Bin()), lay.NestboxVersions()))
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
// is not nestbox's.
func Rest(lay layout.Layout) error {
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
