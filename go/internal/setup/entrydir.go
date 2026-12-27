package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/store"
)

// entryChoice is the place this install run works with.
type entryChoice struct {
	place    entryplace.Place
	record   bool // the place is new to the records: it is recorded, and asked about
	exists   bool // the folder was there before this run
	nonEmpty bool
	inUse    bool // by an install before the place was recorded: nothing is asked
}

// recordsUnread: the database that holds the records cannot be read, which a
// switch of versions may change.
type recordsUnread struct{ err error }

func (e *recordsUnread) Error() string { return e.err.Error() }
func (e *recordsUnread) Unwrap() error { return e.err }

// chooseEntry decides the entry's place before anything is written: the
// recorded one (an installation without the record is at the default
// place), else the one given, else the default. A place given that differs
// from the recorded one, or that install would make break, stops install
// with the reason.
func chooseEntry(cfg Config) (entryChoice, error) {
	lay := cfg.Layout
	rec, recorded, err := entryplace.Recorded(lay, cfg.Reader)
	if err != nil {
		return entryChoice{}, &recordsUnread{err}
	}
	if !recorded {
		installed, err := installedBefore(lay, cfg.Reader)
		if err != nil {
			return entryChoice{}, &recordsUnread{err}
		}
		if installed {
			// made before the place was recorded, so at the default
			rec, recorded = foundAtDefault(cfg), true
			if cfg.Entry == "" || entryplace.SamePlace(cfg.Entry, rec.Path) {
				return entryChoice{place: rec, record: true, exists: true, inUse: true}, nil
			}
		}
	}
	given := cfg.Entry
	if given != "" && !filepath.IsAbs(given) {
		// A relative place is taken from the current folder and recorded
		// whole.
		abs, err := filepath.Abs(given)
		if err != nil {
			return entryChoice{}, fmt.Errorf("the entry's working folder %q cannot be read from the current folder: %v", given, err)
		}
		given = abs
	}
	if recorded {
		if given != "" && !entryplace.SamePlace(given, rec.Path) {
			return entryChoice{}, fmt.Errorf("the entry is already at %s; run 'nestbox uninstall', then 'nestbox install --entry %s', to move it",
				rec.Path, filepath.Clean(given))
		}
		return entryChoice{place: rec}, nil
	}
	// The default place is nestbox's own where nothing is there but what an
	// earlier install put there. A folder of the user's is taken as a given one.
	isDefault := given == "" || entryplace.SamePlace(given, lay.DefaultEntry())
	if isDefault {
		given = lay.DefaultEntry()
	}
	given = filepath.Clean(given)
	if err := entryplace.CheckPlace(given, lay, cfg.Listed); err != nil {
		return entryChoice{}, err
	}
	c := entryChoice{place: entryplace.Place{Path: given}, record: true}
	entries, err := os.ReadDir(given)
	switch {
	case err == nil && isDefault && (entryplace.OnlyOwn(given, cfg.ownText) || entryplace.OwnText(given, cfg.ownText)):
		c.exists, c.place.Created, c.place.Made = true, true, entryplace.OnlyOwn(given, cfg.ownText)
	case err == nil:
		c.exists = true
		for _, e := range entries {
			c.nonEmpty = c.nonEmpty || e.Name() != entryplace.ClaudeMDFile
		}
	case errors.Is(err, fs.ErrNotExist):
		c.place.Created, c.place.Made = true, true
	default:
		return entryChoice{}, fmt.Errorf("nestbox cannot create or write the entry's working folder %s (%v); give another place", given, err)
	}
	c.place.HadSettings = !c.place.Created && fileThere(filepath.Join(given, entryplace.SettingsFile))
	return c, nil
}

// foundAtDefault is the entry's place where nothing records it: the default. The
// folder there counts as nestbox's if it holds nestbox's own text or nothing;
// else what is in it stays.
func foundAtDefault(cfg Config) entryplace.Place {
	p := entryplace.Place{Path: cfg.Layout.DefaultEntry()}
	if p.Made = entryplace.OnlyOwn(p.Path, cfg.ownText); p.Made || entryplace.OwnText(p.Path, cfg.ownText) {
		p.Created = true
		return p
	}
	p.HadSettings = true
	if fileThere(filepath.Join(p.Path, entryplace.ClaudeMDFile)) {
		p.ClaudeMD = entryplace.ClaudeMDKept
	}
	return p
}

// installedBefore says whether an install already set this host up: a
// row of the steps that make and use the entry's folder.
func installedBefore(lay layout.Layout, reader int) (bool, error) {
	db, err := store.OpenReadOnly(lay.DB(), reader)
	if entryplace.NoDatabase(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer db.Close()
	var n int
	err = db.Tx(context.Background(), func(tx *store.Tx) error {
		var t int
		if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, tableSteps).Scan(&t); err != nil || t == 0 {
			return err
		}
		return tx.QueryRow(`SELECT count(*) FROM setup_steps WHERE name IN (?, ?, ?)`, stepAnswers, stepEntry, rowSetupComplete).Scan(&n)
	})
	return n > 0, err
}

// setUpEntry records the place chosen, makes the folder, notes a folder that
// is not empty and asks about a CLAUDE.md already there. A place already
// recorded is left as it is: nothing is asked or written again.
func (st *state) setUpEntry(ctx context.Context, c entryChoice) error {
	st.cfg.Layout.Entry = c.place.Path
	if !c.record {
		return nil
	}
	p := c.place
	if c.exists && !p.Created && !c.inUse {
		if c.nonEmpty {
			fmt.Fprintf(st.warn, "%s is not empty.\n", st.tilde(p.Path))
		}
		if fileThere(filepath.Join(p.Path, entryplace.ClaudeMDFile)) {
			var err error
			if p.ClaudeMD, err = st.askClaudeMD(ctx, p.Path); err != nil {
				return err
			}
		}
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := st.rec.put(ctx, entryplace.RowEntryDir, string(b)); err != nil {
		return err
	}
	if err := fsx.EnsureDir(p.Path); err != nil {
		return fmt.Errorf("creating the entry's working folder %s: %w", p.Path, err)
	}
	return nil
}

// askClaudeMD asks whether to overwrite a CLAUDE.md already in the entry's
// folder with the entry's own text, default no; without a real terminal it
// is kept unasked.
func (st *state) askClaudeMD(ctx context.Context, dir string) (string, error) {
	f := filepath.Join(dir, entryplace.ClaudeMDFile)
	answer := ""
	if st.cfg.Terminal {
		fmt.Fprintf(st.out, "Overwrite %s with nestbox's entry text? [y/N] ", st.tilde(f))
		line, err := st.lines.line(ctx)
		st.endLine()
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err == nil {
			answer = strings.ToLower(strings.TrimSpace(line))
		}
	}
	if answer == "y" || answer == "yes" {
		if err := fsx.WriteFile(f, st.cfg.EntryText, layout.FileMode); err != nil {
			return "", fmt.Errorf("writing %s: %w", f, err)
		}
		fmt.Fprintf(st.out, "Wrote nestbox's entry text to %s.\n", st.tilde(f))
		return entryplace.ClaudeMDOverwritten, nil
	}
	fmt.Fprintln(st.out, "Kept your CLAUDE.md; the entry runs without nestbox's text.")
	return entryplace.ClaudeMDKept, nil
}

// entryPlaceOf is the recorded place of an open database, or the default when
// none is recorded, with whether it is known that nestbox made the folder or
// not: without a record it did if the folder is empty or holds its own text.
func (st *state) entryPlaceOf(ctx context.Context) (p entryplace.Place, known bool, err error) {
	v, ok, err := st.rec.get(ctx, entryplace.RowEntryDir)
	if err != nil {
		return p, false, err
	}
	if ok {
		if err := json.Unmarshal([]byte(v), &p); err != nil || !filepath.IsAbs(p.Path) {
			return p, false, fmt.Errorf("the recorded place of the entry %q cannot be read", v)
		}
		return p, true, nil
	}
	p.Path = st.cfg.Layout.DefaultEntry()
	p.Created = fileThere(p.Path) && (entryplace.OnlyOwn(p.Path, st.cfg.ownText) || entryplace.OwnText(p.Path, st.cfg.ownText))
	return p, p.Created, nil
}

func fileThere(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}
