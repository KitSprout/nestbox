package setup

import (
	"bytes"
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

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/store"
)

// The entry's working folder is nestbox-entry beside the data location, or
// the place given to install by --entry. Install records the place, and every
// nestbox process reads it from there (RecordedEntry); it changes only by
// uninstall and a new install.
const (
	// rowEntryDir holds the entry's place as JSON (EntryPlace).
	rowEntryDir = "entry_dir"
	// entryClaudeMD is the name of the file that says what the entry is.
	entryClaudeMD = "CLAUDE.md"
	// entrySettings is the entry's shared Claude Code settings file, within
	// its folder.
	entrySettings = ".claude/settings.json"
)

// What install did about a CLAUDE.md that was already in the given place.
const (
	claudeMDKept        = "kept"        // the user's file stays; the entry runs without nestbox's text
	claudeMDOverwritten = "overwritten" // the user said yes: it holds the entry's own text
)

// EntryPlace is the entry's place as install recorded it.
type EntryPlace struct {
	Path string `json:"path"`
	// Created: nestbox made the folder, so a purge deletes it whole.
	Created bool `json:"created"`
	// ClaudeMD is what install did about a CLAUDE.md already there:
	// "kept", "overwritten", or "" when none was there.
	ClaudeMD string `json:"claude_md,omitempty"`
	// HadSettings: a .claude/settings.json was there before install, so it
	// is the user's and a purge leaves it.
	HadSettings bool `json:"had_settings,omitempty"`
}

// RecordedEntry reads the entry's place install recorded, opening the
// database only for reading. ok is false when there is no record: before
// any install, and on an installation made before the place was recorded,
// which is at the default place.
func RecordedEntry(lay layout.Layout, reader int) (p EntryPlace, ok bool, err error) {
	db, err := store.OpenReadOnly(lay.DB(), reader)
	if noDatabase(err) {
		return EntryPlace{}, false, nil
	}
	if err != nil {
		return EntryPlace{}, false, err
	}
	defer db.Close()
	var value string
	err = db.Tx(context.Background(), func(tx *store.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, tableSteps).Scan(&n); err != nil || n == 0 {
			return err
		}
		e := tx.QueryRow(`SELECT value FROM setup_steps WHERE name = ?`, rowEntryDir).Scan(&value)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		ok = e == nil
		return e
	})
	if err != nil || !ok {
		return EntryPlace{}, false, err
	}
	if err := json.Unmarshal([]byte(value), &p); err != nil || !filepath.IsAbs(p.Path) {
		return EntryPlace{}, false, fmt.Errorf("the recorded place of the entry %q cannot be read", value)
	}
	return p, true, nil
}

// noDatabase: there is no database to read, so nothing is recorded; a data
// location that is not a folder is reported by the step that makes it.
func noDatabase(err error) bool {
	return errors.Is(err, store.ErrMissing) || errors.Is(err, syscall.ENOTDIR)
}

// entryChoice is the place this install run works with.
type entryChoice struct {
	place    EntryPlace
	record   bool // the place is new to the records: it is recorded, and asked about
	exists   bool // the folder was there before this run
	nonEmpty bool
}

// chooseEntry decides the entry's place before anything is written: the
// recorded one (an installation without the record is at the default
// place), else the one given, else the default. A place given that differs
// from the recorded one, or that install would make break, stops install
// with the reason.
func chooseEntry(cfg Config) (entryChoice, error) {
	lay := cfg.Layout
	rec, recorded, err := RecordedEntry(lay, cfg.Reader)
	if err != nil {
		return entryChoice{}, err
	}
	if !recorded {
		installed, err := installedBefore(lay, cfg.Reader)
		if err != nil {
			return entryChoice{}, err
		}
		if installed {
			// made before the place was recorded: nestbox made the default
			rec, recorded = EntryPlace{Path: lay.DefaultEntry(), Created: true}, true
			if cfg.Entry == "" || samePlace(cfg.Entry, rec.Path) {
				return entryChoice{place: rec, record: true, exists: true}, nil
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
		if given != "" && !samePlace(given, rec.Path) {
			return entryChoice{}, fmt.Errorf("the entry is already at %s; run 'nestbox uninstall', then 'nestbox install --entry %s', to move it",
				rec.Path, filepath.Clean(given))
		}
		return entryChoice{place: rec}, nil
	}
	// The default place is nestbox's own, whatever is there from an earlier
	// install: it is never asked about and a purge deletes it.
	isDefault := given == "" || samePlace(given, lay.DefaultEntry())
	if isDefault {
		given = lay.DefaultEntry()
	}
	given = filepath.Clean(given)
	if err := checkEntryPlace(given, lay, cfg.Listed); err != nil {
		return entryChoice{}, err
	}
	c := entryChoice{place: EntryPlace{Path: given, Created: isDefault}, record: true}
	entries, err := os.ReadDir(given)
	switch {
	case err == nil:
		c.exists = true
		for _, e := range entries {
			c.nonEmpty = c.nonEmpty || e.Name() != entryClaudeMD
		}
	case errors.Is(err, fs.ErrNotExist):
		c.place.Created, c.nonEmpty = true, false
	default:
		return entryChoice{}, fmt.Errorf("nestbox cannot create or write the entry's working folder %s (%v); give another place", given, err)
	}
	c.place.HadSettings = !c.place.Created && fileThere(filepath.Join(given, entrySettings))
	return c, nil
}

// installedBefore says whether an install already set this host up: a
// row of the steps that make and use the entry's folder.
func installedBefore(lay layout.Layout, reader int) (bool, error) {
	db, err := store.OpenReadOnly(lay.DB(), reader)
	if noDatabase(err) {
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

// checkEntryPlace refuses a place install would make break: in the data
// location or containing it; a listed folder, one containing a listed
// folder, or one inside a listed folder other than the home directory; one
// nestbox cannot create or write.
func checkEntryPlace(p string, lay layout.Layout, listed []string) error {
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

// setUpEntry records the place chosen, makes the folder, notes a folder that
// is not empty and asks about a CLAUDE.md already there. A place already
// recorded is left as it is: nothing is asked or written again.
func (st *state) setUpEntry(ctx context.Context, c entryChoice) error {
	st.cfg.Layout.Entry = c.place.Path
	if !c.record {
		return nil
	}
	p := c.place
	if c.exists && !p.Created {
		if c.nonEmpty {
			fmt.Fprintf(st.warn, "%s is not empty.\n", st.tilde(p.Path))
		}
		if fileThere(filepath.Join(p.Path, entryClaudeMD)) {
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
	if err := st.rec.put(ctx, rowEntryDir, string(b)); err != nil {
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
	f := filepath.Join(dir, entryClaudeMD)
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
		return claudeMDOverwritten, nil
	}
	fmt.Fprintln(st.out, "Kept your CLAUDE.md; the entry runs without nestbox's text.")
	return claudeMDKept, nil
}

// purgeEntry is what uninstall --purge does to the entry's folder: the
// folder goes whole if nestbox created it; otherwise only what nestbox put
// there goes (its CLAUDE.md, the settings file a confirmed write created, and
// the .claude folder once empty), and the folder and the rest stay.
func purgeEntry(p EntryPlace) error {
	if p.Created {
		return os.RemoveAll(p.Path)
	}
	var errs []error
	rm := func(name string) {
		if err := os.Remove(filepath.Join(p.Path, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	for _, name := range ownEntryFiles(p) {
		rm(name)
	}
	if entries, err := os.ReadDir(filepath.Join(p.Path, ".claude")); err == nil && len(entries) == 0 {
		rm(".claude")
	}
	return errors.Join(errs...)
}

// ownEntryFiles are the files of a folder nestbox did not create that are
// its own: a CLAUDE.md unless the user's was kept, and the settings file
// unless it was there before.
func ownEntryFiles(p EntryPlace) []string {
	var out []string
	if p.ClaudeMD != claudeMDKept {
		out = append(out, entryClaudeMD)
	}
	if !p.HadSettings {
		out = append(out, entrySettings)
	}
	return out
}

// entryPlaceOf is the recorded place of an open database, or the default
// where nothing names one: the records cannot be read, an earlier purge that
// did not get through has deleted them, or the installation is older than the
// record. The default then counts as created by nestbox only if it holds
// nestbox's own text; named says whether a record says it.
func (st *state) entryPlaceOf(ctx context.Context) (place EntryPlace, named bool, err error) {
	v, ok := "", false
	if !st.unread {
		if v, ok, err = st.rec.get(ctx, rowEntryDir); err != nil {
			return EntryPlace{}, false, err
		}
	}
	if !ok {
		p := st.cfg.Layout.DefaultEntry()
		b, err := os.ReadFile(filepath.Join(p, entryClaudeMD))
		return EntryPlace{Path: p, Created: err == nil && len(b) > 0 && bytes.Equal(b, st.cfg.EntryText)}, false, nil
	}
	var p EntryPlace
	if err := json.Unmarshal([]byte(v), &p); err != nil || !filepath.IsAbs(p.Path) {
		return EntryPlace{}, false, fmt.Errorf("the recorded place of the entry %q cannot be read", v)
	}
	return p, true, nil
}

func fileThere(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// samePlace compares two paths with links followed as far as they exist.
func samePlace(a, b string) bool { return resolveLoose(a) == resolveLoose(b) }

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
