// Package purging deletes a data location in an order by which a purge that
// failed or was cut off can be run again: the database, whose records say what
// else is nestbox's, and the program stay until everything else is gone, and
// the links by which another place was found go last.
//
// The data location, a folder in it and the database can be links. Where one
// leads, a person's files may lie beside nestbox's: there only what bears
// nestbox's own names goes (layout.Names), and the folder stays. No other link is
// passed: it goes, and what it leads to stays.
package purging

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/store"
)

// Place is where a link leads that the data location is, or that is in it.
type Place struct {
	Path string // the path in the data location, with "/"; "" for the data location itself
	Link string
	To   string // the true path of where it leads
	// Own says that something of nestbox's is there; Away that nothing is, not
	// even the folder; Whole that the folder has no names of nestbox's to go by.
	Own, Away, Whole bool
}

// Database is the Path of the place of a database that is a link.
var Database = filepath.ToSlash(layout.Layout{}.DB())

// Places are those of a data location. A person says yes to them, so what is
// deleted later is deleted in these alone.
type Places []Place

// Look finds the places that the links of the data location lead to.
func Look(lay layout.Layout) Places {
	var out Places
	if fi, err := os.Lstat(lay.Data); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		p := Place{Link: lay.Data, To: truePath(lay.Data)}
		p.Own = holdsOwn(p.To, "")
		return append(append(out, p), look(lay, p.To, "", true)...)
	}
	return look(lay, lay.Data, "", false)
}

// look finds them in the folder at, whose path in the data location is rel;
// shared says that a person's files lie there too.
func look(lay layout.Layout, at, rel string, shared bool) (out Places) {
	entries, _ := os.ReadDir(at) // one that cannot be read is told when it is deleted
	for _, e := range entries {
		link, r := filepath.Join(at, e.Name()), path.Join(rel, e.Name())
		_, passes := named(r, false)
		if e.IsDir() && passes {
			out = append(out, look(lay, link, r, shared)...)
		}
		if e.Type()&fs.ModeSymlink == 0 {
			continue
		}
		if own, _ := named(r, false); own && r != Database {
			continue // a link that nestbox makes, or a file that a person keeps elsewhere
		}
		p := Place{Path: r, Link: link, To: truePath(link)}
		fi, err := os.Stat(link)
		switch {
		case below(lay.Data, p.To) != "": // it goes with the rest
			continue
		case r == Database && (err != nil || !fi.IsDir()):
			files, err := store.DatabaseFiles(p.To)
			p.Own = len(files) > 0 || err != nil
			p.Away = !p.Own
		case err != nil && passes:
			p.Away = true
		case err != nil || !fi.IsDir():
			continue
		case passes:
			p.Own = holdsOwn(p.To, r)
		default:
			if own, _ := named(r, true); shared && !own && r != Database {
				continue // a person's
			}
			p.Whole = true
		}
		out = append(out, p)
		if passes && !p.Away {
			out = append(out, look(lay, p.To, r, true)...)
		}
	}
	return out
}

// named says of the path rel in the data location whether it is one that
// nestbox makes, a folder or a file as dir says, and whether it is a folder on
// the way to such.
func named(rel string, dir bool) (own, passes bool) {
	parts := strings.Split(rel, "/")
	for _, name := range names {
		tree := strings.HasSuffix(name, "/")
		want := strings.Split(strings.TrimSuffix(name, "/"), "/")
		if len(want) < len(parts) {
			continue
		}
		ok, _ := path.Match(strings.Join(want[:len(parts)], "/"), rel)
		passes = passes || ok && len(want) > len(parts)
		own = own || ok && len(want) == len(parts) && tree == dir
	}
	folder, file := path.Split(rel)
	if of := restOfWrite.FindStringSubmatch(file); of != nil && !own && !dir {
		own, _ = named(folder+of[1], false)
	}
	return own || !dir && path.Dir(rel) == path.Dir(Database) && store.OfDatabase(path.Base(Database), file), passes
}

// restOfWrite is the name of what a write that was cut left beside a file.
var restOfWrite = regexp.MustCompile(`^\.(.+)\.tmp-[0-9]+$`)

var names = func() (out []string) {
	for _, n := range layout.Names() {
		out = append(out, filepath.ToSlash(n))
	}
	return out
}()

// ownsFolder says whether the folder at, on the way to nestbox's names, is
// nestbox's in a place that holds other files: an extension has its record.
func ownsFolder(at, rel string) bool {
	if path.Dir(rel) != "extensions" {
		return true
	}
	_, err := os.Lstat(filepath.Join(at, "record.json"))
	return err == nil
}

// holdsOwn says whether the folder at, a place that a link of the path rel leads
// to, holds anything of nestbox's.
func holdsOwn(at, rel string) bool {
	entries, err := os.ReadDir(at)
	if err != nil {
		return true
	}
	return ownsFolder(at, rel) && slices.ContainsFunc(entries, func(e os.DirEntry) bool {
		p, r := filepath.Join(at, e.Name()), path.Join(rel, e.Name())
		own, passes := named(r, e.IsDir())
		return own || passes && (e.Type()&fs.ModeSymlink != 0 || e.IsDir() && holdsOwn(p, r))
	})
}

// truePath is where the link at leads, as far as that is there.
func truePath(at string) string {
	to, err := fsx.Resolve(at)
	if err != nil {
		return at
	}
	if dir, err := fsx.RealPath(to); err == nil {
		return dir
	}
	if dir, err := fsx.RealPath(filepath.Dir(to)); err == nil {
		return filepath.Join(dir, filepath.Base(to))
	}
	return to
}

// below is the path in the folder dir, as that is spelled, of what has the true
// path at; "" for what lies elsewhere.
func below(dir, at string) string {
	folder, err := fsx.RealPath(dir)
	if err != nil || !fsx.Holds(folder, at) {
		return ""
	}
	return filepath.Join(dir, strings.TrimPrefix(at, folder))
}

// check refuses to go on where a link leads elsewhere than it did when the
// places were named, or to something that was not there then.
func (ps Places) check(lay layout.Layout) error {
	for _, now := range Look(lay) {
		i := slices.IndexFunc(ps, func(p Place) bool { return p.Link == now.Link && p.To == now.To })
		if i < 0 || ps[i].Away && !now.Away || now.Own && !ps[i].Own {
			return fmt.Errorf("%s leads to %s now, which was not so when you were asked; nothing was deleted there", now.Link, now.To)
		}
	}
	return nil
}

// NoDatabase says that a link leads to where the database is to lie, and that
// there is none there: it is not begun anew, nor taken from a copy, for a purge.
func NoDatabase(lay layout.Layout) bool {
	at := truePath(lay.DB())
	fi, err := os.Lstat(at)
	return below(lay.Data, at) == "" && (err != nil || !fi.Mode().IsRegular())
}

func (ps Places) at(link string) *Place {
	if i := slices.IndexFunc(ps, func(p Place) bool { return p.Link == link }); i >= 0 {
		return &ps[i]
	}
	return nil
}

// work is one of the two parts of a purge.
type work struct {
	places   Places
	database []string // its files, by their true paths in the places
	all      bool     // the database, the program and the links go too
}

// databaseAt is where the database really lies.
func databaseAt(lay layout.Layout) string {
	at := truePath(lay.DB())
	if p := below(lay.Data, at); p != "" && Look(lay).at(lay.Data) == nil {
		return p
	}
	return at
}

// Contents deletes what the data location holds, and the places of its links
// have of nestbox's, but for the database, the program and those links. What
// cannot be deleted does not keep the rest.
func Contents(lay layout.Layout, places Places) error {
	if err := places.check(lay); err != nil {
		return err
	}
	at := databaseAt(lay)
	files, err := store.DatabaseFiles(at)
	if err != nil {
		return err
	}
	// The way a link goes can pass others in the data location, which go first.
	links := map[string]string{lay.DB(): at}
	for _, p := range places {
		if p.Own {
			links[p.Link] = p.To
		}
	}
	for link, to := range links {
		if err := lead(link, to); err != nil {
			return err
		}
	}
	return work{places: places, database: append(files, lay.DB(), truePlace(lay.DB()))}.clear(root(lay, places))
}

// Rest deletes what Contents left, the database first, and then the data
// location: the folder, or the link.
func Rest(lay layout.Layout, places Places) error {
	if err := places.check(lay); err != nil {
		return err
	}
	files, err := store.DatabaseFiles(databaseAt(lay))
	if err != nil {
		return err
	}
	for _, p := range files {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := (work{places: places, all: true}).clear(root(lay, places)); err != nil {
		return err
	}
	return os.RemoveAll(lay.Data)
}

// root is the folder that is the data location, and whether it is a place that a
// link leads to.
func root(lay layout.Layout, places Places) (at, rel string, shared bool) {
	if p := places.at(lay.Data); p != nil {
		return p.To, "", true
	}
	return lay.Data, "", false
}

// truePlace is the path at by the true path of its folder.
func truePlace(at string) string {
	if dir, err := fsx.RealPath(filepath.Dir(at)); err == nil {
		return filepath.Join(dir, filepath.Base(at))
	}
	return at
}

// clear deletes in the folder at, whose path in the data location is rel: all of
// it, or where it is shared with a person's files, what is nestbox's.
func (w work) clear(at, rel string, shared bool) error {
	entries, err := os.ReadDir(at)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, e := range entries {
		p, r := filepath.Join(at, e.Name()), path.Join(rel, e.Name())
		own, passes := named(r, e.IsDir())
		place := w.places.at(p)
		later := !w.all && (slices.Contains(w.database, p) || r == "bin/nestbox" || r == "versions/nestbox")
		var failed error
		switch {
		case later:
		case place != nil:
			if place.Own && r != Database {
				failed = w.clear(place.To, r, true)
			}
			if failed == nil && w.all {
				failed = os.Remove(p)
			}
		case e.IsDir() && (passes && (!shared || ownsFolder(p, r)) || w.holds(p)):
			if failed = w.clear(p, r, shared && path.Dir(r) != "extensions"); failed == nil { // an extension's goes whole
				_ = os.Remove(p) // it stays where something is left in it
			}
		case own || !shared:
			failed = os.RemoveAll(p)
		}
		err = errors.Join(err, failed)
	}
	return err
}

// holds says whether a file of the database lies below dir.
func (w work) holds(dir string) bool {
	return !w.all && slices.ContainsFunc(w.database, func(f string) bool { return fsx.Holds(dir, f) })
}

// lead makes the link at link lead straight to the path to.
func lead(link, to string) error {
	if now, err := os.Readlink(link); err != nil || now == to {
		return nil // no link, or it does
	}
	tmp := link + ".purge"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Symlink(to, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, link)
}
