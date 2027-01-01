// Package purging deletes a data location in an order by which a purge that
// failed or was cut off can be run again: the database, whose records say what
// else is nestbox's, and the program stay until everything else is gone, and so
// do the links by which either is reached, but for one that lies in a folder
// where nothing else of them does.
//
// It never goes through a link in the data location: only the link goes, and the
// place it leads to stays as it is, nestbox's own data there too.
package purging

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
)

// Place is where a link leads that the data location is or holds, outside it.
type Place struct {
	Link, To string
	Settings bool // a settings file; else nestbox's data can lie there
}

// Places are those of the data location itself, of the folders that nestbox makes
// in it, of the database and of the settings files. Of an extension's folder only
// that itself is looked at.
func Places(lay layout.Layout) []Place {
	var out []Place
	root := truePath(lay.Data)
	add := func(link string, settings bool) {
		if !isLink(link) {
			return
		}
		if to := truePath(link); link == lay.Data || !lies(root, to) {
			out = append(out, Place{Link: link, To: to, Settings: settings})
		}
	}
	folders := append(lay.Dirs(), lay.SecretsBlocked(), lay.SecretsSources(), lay.ExtensionSecrets(""), lay.OlderServiceFiles(), lay.OlderServiceLogs(""))
	for _, dir := range []string{lay.Extensions(), lay.ExtensionSecrets(""), lay.DBBackups(), lay.ServiceFiles("", ""),
		lay.ServiceFiles(ipc.KindEntry, ""), lay.ServiceFiles(ipc.KindFolder, ""), lay.OlderServiceFiles(), lay.OlderServiceLogs(""), lay.ServiceLogs("", ""),
		lay.ServiceLogs(ipc.KindEntry, ""), lay.ServiceLogs(ipc.KindFolder, ""), lay.ServiceLogs(ipc.KindExtension, ""), lay.ClaudeVersions(), lay.NestboxVersions()} {
		if !lies(root, truePath(dir)) {
			continue // what lies at another place is not looked through
		}
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			if fi, err := os.Stat(p); err != nil || fi.IsDir() {
				folders = append(folders, p)
			}
		}
	}
	for _, p := range append(folders, lay.DB()) {
		add(p, false)
	}
	for _, p := range []string{lay.HostSettings(), lay.FolderSettings(), lay.RulesSettings()} {
		add(p, true)
	}
	return out
}

// Linked says whether the database or its copies are reached by a link in the data
// location.
func Linked(lay layout.Layout) bool {
	return slices.ContainsFunc([]string{lay.Data, filepath.Dir(lay.DB()), lay.DB(), lay.DBBackups()}, isLink)
}

// Allow gives this account its rights on the folders of the data location that lack
// them, so that each can go and shows what it holds, a link that leads out of it
// too. It goes through no link.
func Allow(lay layout.Layout) {
	if isLink(lay.Data) {
		return
	}
	_ = filepath.WalkDir(lay.Data, func(p string, e fs.DirEntry, _ error) error {
		if e == nil || !e.IsDir() {
			return nil
		}
		if fi, err := e.Info(); err == nil && fi.Mode()&0o700 != 0o700 {
			_ = os.Chmod(p, fi.Mode().Perm()|0o700) // where it cannot, the deletion says so
		}
		return nil // a folder is read after this
	})
}

// Contents deletes what the data location holds but for the database, the program
// and the links. What cannot be deleted does not keep the rest.
func Contents(lay layout.Layout) error {
	if isLink(lay.Data) {
		return nil
	}
	lay.Data = truePath(lay.Data)
	keep := databaseFiles(lay)
	for _, p := range []string{lay.DB(), filepath.Dir(lay.Bin()), lay.NestboxVersions()} {
		keep = append(keep, p, truePath(p)) // the link too, where it is one
	}
	return deleteBut(lay.Data, keep)
}

// deleteBut deletes what the folder dir, a true path, holds but for its links, the
// paths of keep and the folders that they lie in.
func deleteBut(dir string, keep []string) error {
	entries, err := os.ReadDir(dir)
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		switch {
		case e.Type()&fs.ModeSymlink != 0 || slices.ContainsFunc(keep, func(k string) bool { return lies(k, p) }):
		case slices.ContainsFunc(keep, func(k string) bool { return lies(p, k) }):
			err = errors.Join(err, deleteBut(p, keep))
		default:
			err = errors.Join(err, os.RemoveAll(p)) // which deletes a link, not what it leads to
		}
	}
	return err
}

// Rest deletes what Contents left, the database first, and then the data
// location: the folder, or the link.
func Rest(lay layout.Layout) error {
	if isLink(lay.Data) {
		return os.Remove(lay.Data)
	}
	for _, p := range databaseFiles(lay) {
		if !lies(lay.Data, p) {
			break // a link leads there
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return os.RemoveAll(lay.Data)
}

// databaseFiles are the files of the database, by their true paths.
func databaseFiles(lay layout.Layout) []string {
	at := truePath(lay.DB())
	return []string{at, at + "-wal", at + "-shm"}
}

// lies says whether the true path p is dir or lies below it, by the folders
// themselves: one can have several paths, as by the form of its letters or its
// volume on macOS.
func lies(dir, p string) bool {
	d, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for at := p; ; at = filepath.Dir(at) {
		if fi, err := os.Stat(at); err == nil && os.SameFile(d, fi) {
			return true
		}
		if at == filepath.Dir(at) {
			return false
		}
	}
}

func isLink(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode()&fs.ModeSymlink != 0
}

// truePath is p with every link followed, as far as that is there.
func truePath(p string) string {
	at, err := fsx.Resolve(p)
	if err != nil { // it cannot be followed to its end: what the link itself says
		if at, err = os.Readlink(p); err != nil {
			at = p
		} else if !filepath.IsAbs(at) {
			at = filepath.Join(filepath.Dir(p), at)
		}
	}
	for dir, rest := at, ""; ; dir = filepath.Dir(dir) {
		if real, err := fsx.RealPath(dir); err == nil {
			return filepath.Join(real, rest)
		}
		if dir == filepath.Dir(dir) {
			return at
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}
