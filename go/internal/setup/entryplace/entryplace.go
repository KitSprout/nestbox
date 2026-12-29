// Package entryplace holds where the entry's working folder is: the place
// install records, the reading of that record, the check of a place given,
// and what a purge removes there. It needs nothing of install's own state.
// Setup owns and creates the table setup_steps that holds the record; this
// package only reads it.
package entryplace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"nestbox/internal/layout"
	"nestbox/internal/store"
)

// The entry's working folder is nestbox-entry beside the data location, or
// the place given to install by --entry. Install records the place, and every
// nestbox process reads it from there (Recorded); it changes only by
// uninstall and a new install.
const (
	// StepsTable is the table of install's records, which holds the place.
	StepsTable = "setup_steps"
	// RowEntryDir holds the entry's place as JSON (Place).
	RowEntryDir = "entry_dir"
	// ClaudeMDFile is the name of the file that says what the entry is.
	ClaudeMDFile = "CLAUDE.md"
	// SettingsFile is the entry's shared Claude Code settings file, within
	// its folder.
	SettingsFile = ".claude/settings.json"
)

// What install did about a CLAUDE.md that was already in the given place.
const (
	ClaudeMDKept        = "kept"        // the user's file stays; the entry runs without nestbox's text
	ClaudeMDOverwritten = "overwritten" // the user said yes: it holds the entry's own text
)

// Place is the entry's place as install recorded it.
type Place struct {
	Path string `json:"path"`
	// Created: nestbox made the folder, or took it over at the default place, so a
	// purge deletes it whole (but see Whole).
	Created bool `json:"created"`
	// Made: install saw at the default place that nothing of anybody else's was in it. A
	// record of an earlier version says Created of whatever stood there.
	Made bool `json:"made,omitempty"`
	// ClaudeMD is what install did about a CLAUDE.md already there:
	// "kept", "overwritten", or "" when none was there.
	ClaudeMD string `json:"claude_md,omitempty"`
	// HadSettings: a .claude/settings.json was there before install, so it
	// is the user's and a purge leaves it.
	HadSettings bool `json:"had_settings,omitempty"`
}

// Recorded reads the entry's place install recorded, opening the
// database only for reading. ok is false when there is no record: before
// any install, and on an installation made before the place was recorded,
// which is at the default place.
func Recorded(lay layout.Layout, reader int) (p Place, ok bool, err error) {
	value, ok, err := Row(lay, reader, RowEntryDir)
	if err != nil || !ok {
		return Place{}, false, err
	}
	if err := json.Unmarshal([]byte(value), &p); err != nil || !filepath.IsAbs(p.Path) {
		return Place{}, false, fmt.Errorf("the recorded place of the entry %q cannot be read", value)
	}
	return p, true, nil
}

// Row reads what install recorded under name, opening the database only for
// reading; ok is false where there is no such record or no database.
func Row(lay layout.Layout, reader int, name string) (value string, ok bool, err error) {
	db, err := records(lay, reader)
	if NoDatabase(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer db.Close()
	err = db.Tx(context.Background(), func(tx *store.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, StepsTable).Scan(&n); err != nil || n == 0 {
			return err
		}
		e := tx.QueryRow(`SELECT value FROM setup_steps WHERE name = ?`, name).Scan(&value)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		ok = e == nil
		return e
	})
	return value, ok, err
}

// records opens what install recorded, only for reading: in the database, or where
// that is lost in the copy that will take its place. A copy that nobody can look
// for may hold them too, which is an error.
func records(lay layout.Layout, reader int) (*store.DB, error) {
	db, err := store.OpenReadOnly(lay.DB(), reader)
	if !NoDatabase(err) {
		return db, err
	}
	if unread := store.CopiesUnread(lay); unread != nil {
		return nil, unread
	}
	if c := store.NewestCopy(lay); c != "" {
		return store.OpenReadOnly(c, reader)
	}
	return nil, err
}

// NoDatabase: there is no database to read, so nothing is recorded; a data
// location that is not a folder is reported by the step that makes it.
func NoDatabase(err error) bool {
	return errors.Is(err, store.ErrMissing) || errors.Is(err, syscall.ENOTDIR)
}

// CheckPlace refuses a place install would make break: in the data
// location or containing it; a listed folder, one containing a listed
// folder, or one inside a listed folder other than the home directory; one
// nestbox cannot create or write.
func CheckPlace(p string, lay layout.Layout, listed []string) error {
	real, data := resolveLoose(p), resolveLoose(lay.Data)
	if real == data || within(real, data) || within(data, real) {
		return fmt.Errorf("the entry's working folder %s cannot be in nestbox's data location %s or contain it; give another place", p, lay.Data)
	}
	home := resolveLoose(lay.Home)
	for _, l := range listed {
		lr := resolveLoose(l)
		switch {
		case real == lr:
			return fmt.Errorf("the entry's working folder %s is a listed folder; give another place", p)
		case within(lr, real):
			return fmt.Errorf("the entry's working folder %s contains the listed folder %s; give another place", p, l)
		case within(real, lr) && lr != home:
			return fmt.Errorf("the entry's working folder %s is inside the listed folder %s; give another place", p, l)
		}
	}
	// The nearest part of the path that exists must be a folder nestbox can
	// write: the place itself, or where it would be created.
	dir := p
	for {
		info, err := os.Stat(dir)
		if err == nil {
			if !info.IsDir() {
				if dir == p {
					return fmt.Errorf("the entry's working folder %s is not a folder; give a folder", p)
				}
				return fmt.Errorf("nestbox cannot create or write the entry's working folder %s (%s is not a folder); give another place", p, dir)
			}
			if err := writable(dir); err != nil {
				return fmt.Errorf("nestbox cannot create or write the entry's working folder %s (%v); give another place", p, err)
			}
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("nestbox cannot create or write the entry's working folder %s (%v); give another place", p, err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return fmt.Errorf("nestbox cannot create or write the entry's working folder %s; give another place", p)
		}
		dir = parent
	}
}

// writable tries a file in dir and removes it again.
func writable(dir string) error {
	f, err := os.CreateTemp(dir, ".nestbox-check-*")
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(f.Name())
}

// OwnText says whether the CLAUDE.md of dir holds a text of nestbox's own, which
// own knows.
func OwnText(dir string, own func([]byte) bool) bool {
	b, err := os.ReadFile(filepath.Join(dir, ClaudeMDFile))
	return err == nil && own(b)
}

// OnlyOwn says whether dir is not there, is empty, or holds nothing but what
// nestbox puts there: its own text and, beside that, the settings file. Without
// the text the settings can be anybody's. What Finder leaves counts for nothing.
func OnlyOwn(dir string, own func([]byte) bool) bool {
	ours := map[string]bool{}
	if OwnText(dir, own) {
		ours[ClaudeMDFile], ours[SettingsFile] = true, true
	}
	var only func(sub string) bool
	only = func(sub string) bool {
		entries, err := os.ReadDir(filepath.Join(dir, sub))
		if err != nil {
			return errors.Is(err, fs.ErrNotExist)
		}
		for _, e := range entries {
			name := filepath.Join(sub, e.Name())
			switch {
			case e.Name() == ".DS_Store" || ours[name] && e.Type().IsRegular():
			case name == filepath.Dir(SettingsFile) && e.IsDir() && only(name):
			default:
				return false
			}
		}
		return true
	}
	return only("")
}

// Whole says whether all of the folder is nestbox's. At the default place an install
// made sure of it (Made); where none has, and at a place that was given, what is in it
// now decides: a folder of the user's could stand there before nestbox did, or the user
// put something into it since. A link is not nestbox's, nor what it leads to.
func (p Place) Whole(lay layout.Layout, own func([]byte) bool) bool {
	return p.Created && !isLink(p.Path) && (p.Made && SamePlace(p.Path, lay.DefaultEntry()) || OnlyOwn(p.Path, own))
}

// NotWhole says why a folder that is recorded as nestbox's does not go.
func (p Place) NotWhole() string {
	if isLink(p.Path) {
		return "it is a link"
	}
	return "it holds more than nestbox's own files"
}

// Shared is the place where the folder holds more than nestbox's own files. The
// settings can be the user's as well; only nestbox's text is known.
func (p Place) Shared(own func([]byte) bool) Place {
	p.Created, p.HadSettings = false, true
	if !OwnText(p.Path, own) {
		p.ClaudeMD = ClaudeMDKept
	}
	return p
}

// Purge is what uninstall --purge does to the entry's folder: the
// folder goes whole if nestbox created it, which the caller has made sure of (Whole);
// otherwise only what nestbox put
// there goes (its CLAUDE.md, the settings file a confirmed write created, and
// the .claude folder once empty), and the folder and the rest stay.
func Purge(p Place) error {
	if p.Created {
		// The settings before the text: by the text a purge that failed or was cut off
		// is known to have been at work in a folder of nestbox's.
		if err := os.RemoveAll(filepath.Join(p.Path, filepath.Dir(SettingsFile))); err != nil {
			return err
		}
		return os.RemoveAll(p.Path)
	}
	var errs []error
	rm := func(name string) {
		if err := os.Remove(filepath.Join(p.Path, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	for _, name := range OwnFiles(p) {
		rm(name)
	}
	if entries, err := os.ReadDir(filepath.Join(p.Path, ".claude")); err == nil && len(entries) == 0 && !p.HadSettings {
		rm(".claude")
	}
	return errors.Join(errs...)
}

// OwnFiles are the files of a folder nestbox did not create that are
// its own: a CLAUDE.md unless the user's was kept, and the settings file
// unless it was there before.
func OwnFiles(p Place) []string {
	var out []string
	if p.ClaudeMD != ClaudeMDKept {
		out = append(out, ClaudeMDFile)
	}
	if !p.HadSettings {
		out = append(out, SettingsFile)
	}
	return out
}

// SamePlace compares two paths with links followed as far as they exist.
func SamePlace(a, b string) bool { return resolveLoose(a) == resolveLoose(b) }

// resolveLoose is a path with links followed as far as it exists; the rest,
// which does not exist yet, is kept as it is.
func resolveLoose(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for d := p; ; {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(d)
		if parent == d {
			return p
		}
		rest = filepath.Join(filepath.Base(d), rest)
		d = parent
	}
}

// within reports whether child lies inside parent (and is not parent).
func within(child, parent string) bool {
	return child != parent && strings.HasPrefix(child, strings.TrimSuffix(parent, "/")+"/")
}
