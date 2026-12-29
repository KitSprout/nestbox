package setup

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/setup/entryplace"
)

// chooseEntry decides the entry's place before anything is written.
func (st *state) chooseEntry() (entryplace.Choice, error) {
	cfg := st.cfg
	return entryplace.Choose(entryplace.Question{Layout: cfg.Layout, Reader: cfg.Reader, Given: cfg.Entry, Listed: cfg.Listed, Own: cfg.ownText,
		LookAgain: !st.registered() && !cfg.Platform.Supervised(),
		Steps:     []string{stepAnswers, stepEntry, rowSetupComplete}})
}

// setUpEntry records the place chosen, makes the folder, notes a folder that
// is not empty and asks about a CLAUDE.md already there. A place already
// recorded is left as it is: nothing is asked or written again.
func (st *state) setUpEntry(ctx context.Context, c entryplace.Choice) error {
	st.cfg.Layout.Entry = c.Place.Path
	if !c.Record {
		return nil
	}
	p := c.Place
	if c.Exists && !p.Created && !c.InUse {
		if c.NonEmpty {
			fmt.Fprintf(st.warn, "%s is not empty.\n", st.tilde(p.Path))
		}
		if p.ClaudeMD == "" && fileThere(filepath.Join(p.Path, entryplace.ClaudeMDFile)) && !entryplace.OwnText(p.Path, st.cfg.ownText) {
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
	if err := st.rec.Put(ctx, entryplace.RowEntryDir, string(b)); err != nil {
		return err
	}
	if value, ok, err := st.rec.Get(ctx, entryplace.RowEntryMade); err != nil {
		return err
	} else if left, _ := entryplace.LeftOf(value); ok && entryplace.SamePlace(left.Path, p.Path) {
		// The place is recorded again, which says more.
		if err := st.rec.Delete(ctx, entryplace.RowEntryMade); err != nil {
			return err
		}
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
		line, err := st.lines.Line(ctx)
		st.lines.End(st.out)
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

// leaveEntry records, for after an uninstall that keeps the data, that nestbox made the
// entry's folder, where only a record can tell it.
func (st *state) leaveEntry(ctx context.Context, p entryplace.Place) error {
	if left, ok := entryplace.Leave(p, st.cfg.Layout, st.cfg.ownText); ok {
		b, err := json.Marshal(left)
		if err != nil {
			return err
		}
		return st.rec.Put(ctx, entryplace.RowEntryMade, string(b))
	}
	return st.rec.Delete(ctx, entryplace.RowEntryMade) // of an entry before this one
}

// purgeEntry deletes what the purge said of the entry's folder. What was not so when
// the user was asked stays, and the next purge says it.
func (st *state) purgeEntry(ctx context.Context, p entryplace.Place) error {
	own := st.cfg.ownText
	switch text := filepath.Join(p.Path, entryplace.ClaudeMDFile); {
	case p.Created && !p.Whole(st.cfg.Layout, own):
		return fmt.Errorf("%s now, which was not so when you were asked", p.NotWhole())
	case !p.Created && p.ClaudeMD != entryplace.ClaudeMDKept && fileThere(text) && !entryplace.OwnText(p.Path, own):
		return fmt.Errorf("%s is not nestbox's text now, as it was when you were asked", st.tilde(text))
	}
	// The record that an uninstall left holds for a folder that nobody touched. A purge
	// that is cut off is finished by the entry's own record.
	if _, left, err := st.rec.Get(ctx, entryplace.RowEntryMade); err == nil && left && p.Created {
		b, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if err := st.rec.Put(ctx, entryplace.RowEntryDir, string(b)); err != nil {
			st.cfg.Log.WarnErr("uninstall.entry", logx.Code(err, "not_recorded"), "the entry's folder could not be recorded; a purge that is cut off now may leave it")
		}
	}
	return entryplace.Purge(p)
}

// entryPlaceOf is the recorded place of an open database, the folder that an earlier
// uninstall left there, or the default when neither is recorded, with whether it is known that nestbox made the folder or
// not: without a record it did if the folder is empty or holds its own text.
func (st *state) entryPlaceOf(ctx context.Context) (p entryplace.Place, known bool, err error) {
	v, ok, err := st.rec.Get(ctx, entryplace.RowEntryDir)
	if err != nil {
		return p, false, err
	}
	if ok {
		if err := json.Unmarshal([]byte(v), &p); err != nil || !filepath.IsAbs(p.Path) {
			return p, false, fmt.Errorf("the recorded place of the entry %q cannot be read", v)
		}
		return p, true, nil
	}
	if v, _, err = st.rec.Get(ctx, entryplace.RowEntryMade); err != nil {
		return p, false, err
	}
	if left, ok := entryplace.LeftOf(v); ok && left.Is(left.Path) {
		return entryplace.Place{Path: left.Path, Created: true}, true, nil
	}
	p.Path = st.cfg.Layout.DefaultEntry()
	p.Created = fileThere(p.Path) && (entryplace.OnlyOwn(p.Path, st.cfg.ownText) || entryplace.OwnText(p.Path, st.cfg.ownText))
	return p, p.Created, nil
}

func fileThere(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}
