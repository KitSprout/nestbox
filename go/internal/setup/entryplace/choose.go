package entryplace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"nestbox/internal/layout"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// Question is what the choice of the entry's place goes by.
type Question struct {
	Layout layout.Layout
	Reader int      // this program's database reader version
	Given  string   // the place given by --entry, "" for none
	Listed []string // the paths of the listed folders
	// Own says whether a CLAUDE.md is a text of nestbox's own.
	Own func([]byte) bool
	// Steps are the records of the steps that make and use the entry's folder.
	Steps []string
}

// Choice is the place this install run works with.
type Choice struct {
	Place    Place
	Record   bool // the place is new to the records: it is recorded, and asked about
	Exists   bool // the folder was there before this run
	NonEmpty bool
	InUse    bool // by an install before the place was recorded: nothing is asked
}

// Unread: the database that holds the records cannot be read, which a
// switch of versions may change.
type Unread struct{ err error }

func (e *Unread) Error() string { return e.err.Error() }
func (e *Unread) Unwrap() error { return e.err }

// Choose decides the entry's place before anything is written: the
// recorded one (an installation without the record is at the default
// place), else the one given, else the default. A place given that differs
// from the recorded one, or that install would make break, stops install
// with the reason.
func Choose(q Question) (Choice, error) {
	lay := q.Layout
	rec, recorded, err := Recorded(lay, q.Reader)
	if err != nil {
		return Choice{}, &Unread{err}
	}
	if !recorded {
		installed, err := installedBefore(lay, q.Reader, q.Steps)
		if err != nil {
			return Choice{}, &Unread{err}
		}
		if installed {
			// made before the place was recorded, so at the default
			rec, recorded = foundAtDefault(q), true
			if q.Given == "" || SamePlace(q.Given, rec.Path) {
				return Choice{Place: rec, Record: true, Exists: true, InUse: true}, nil
			}
		}
	}
	given := q.Given
	if given != "" && !filepath.IsAbs(given) {
		// A relative place is taken from the current folder and recorded
		// whole.
		abs, err := filepath.Abs(given)
		if err != nil {
			return Choice{}, fmt.Errorf("the entry's working folder %q cannot be read from the current folder: %v", given, err)
		}
		given = abs
	}
	if recorded {
		if given != "" && !SamePlace(given, rec.Path) {
			return Choice{}, fmt.Errorf("the entry is already at %s; run 'nestbox uninstall', then 'nestbox install --entry %s', to move it",
				rec.Path, textfmt.ShellPath(filepath.Clean(given)))
		}
		return Choice{Place: rec}, nil
	}
	// The default place is nestbox's own where nothing is there but what an
	// earlier install put there. A folder of the user's is taken as a given one.
	isDefault := given == "" || SamePlace(given, lay.DefaultEntry())
	if isDefault {
		given = lay.DefaultEntry()
	}
	given = filepath.Clean(given)
	if err := CheckPlace(given, lay, q.Listed); err != nil {
		return Choice{}, err
	}
	c := Choice{Place: Place{Path: given}, Record: true}
	entries, err := os.ReadDir(given)
	switch {
	case err == nil && isDefault && (OnlyOwn(given, q.Own) || OwnText(given, q.Own)):
		c.Exists, c.Place.Created, c.Place.Made = true, true, OnlyOwn(given, q.Own)
	case err == nil:
		c.Exists = true
		for _, e := range entries {
			c.NonEmpty = c.NonEmpty || e.Name() != ClaudeMDFile
		}
	case errors.Is(err, fs.ErrNotExist):
		c.Place.Created, c.Place.Made = true, true
	default:
		return Choice{}, fmt.Errorf("nestbox cannot create or write the entry's working folder %s (%v); give another place", given, err)
	}
	c.Place.HadSettings = !c.Place.Created && fileThere(filepath.Join(given, SettingsFile))
	return c, nil
}

// foundAtDefault is the entry's place where nothing records it: the default. The
// folder there counts as nestbox's if it holds nestbox's own text or nothing;
// else what is in it stays.
func foundAtDefault(q Question) Place {
	p := Place{Path: q.Layout.DefaultEntry()}
	if p.Made = OnlyOwn(p.Path, q.Own); p.Made || OwnText(p.Path, q.Own) {
		p.Created = true
		return p
	}
	p.HadSettings = true
	if fileThere(filepath.Join(p.Path, ClaudeMDFile)) {
		p.ClaudeMD = ClaudeMDKept
	}
	return p
}

// installedBefore says whether an install already set this host up: a
// row of the steps that make and use the entry's folder.
func installedBefore(lay layout.Layout, reader int, steps []string) (bool, error) {
	db, err := records(lay, reader)
	if NoDatabase(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer db.Close()
	var n int
	err = db.Tx(context.Background(), func(tx *store.Tx) error {
		var t int
		if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, StepsTable).Scan(&t); err != nil || t == 0 {
			return err
		}
		for _, step := range steps {
			var one int
			if err := tx.QueryRow(`SELECT count(*) FROM setup_steps WHERE name = ?`, step).Scan(&one); err != nil {
				return err
			}
			n += one
		}
		return nil
	})
	return n > 0, err
}

func fileThere(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}
