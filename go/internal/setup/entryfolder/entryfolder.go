// Package entryfolder makes the entry's working folder and records it, and leaves or
// deletes it at an uninstall.
package entryfolder

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/setup/prompt"
	"nestbox/internal/setup/records"
)

// Folder is the entry's working folder as install sets it up and records it, and as
// an uninstall leaves or deletes it.
type Folder struct {
	Layout    layout.Layout
	Rec       records.Table
	Own       func([]byte) bool // whether a text is one of the entry's own
	Text      []byte            // the entry's own text
	Terminal  bool
	Lines     *prompt.Lines
	Out, Warn io.Writer
	Log       *logx.Logger
	Tilde     func(path string) string // a path as a person types it
}

// SetUp records the place chosen, makes the folder, notes a folder that
// is not empty and asks about a CLAUDE.md already there. A place already
// recorded is left as it is: nothing is asked or written again.
func (f Folder) SetUp(ctx context.Context, c entryplace.Choice) error {
	if !c.Record {
		return nil
	}
	p := c.Place
	if c.Exists && !p.Created && !c.InUse {
		if c.NonEmpty {
			fmt.Fprintf(f.Warn, "%s is not empty.\n", f.Tilde(p.Path))
		}
		if p.ClaudeMD == "" && entryplace.FileThere(filepath.Join(p.Path, entryplace.ClaudeMDFile)) && !entryplace.OwnText(p.Path, f.Own) {
			var err error
			if p.ClaudeMD, err = f.askClaudeMD(ctx, p.Path); err != nil {
				return err
			}
		}
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := f.Rec.Put(ctx, entryplace.RowEntryDir, string(b)); err != nil {
		return err
	}
	if value, ok, err := f.Rec.Get(ctx, entryplace.RowEntryMade); err != nil {
		return err
	} else if left, _ := entryplace.LeftOf(value); ok && entryplace.SamePlace(left.Path, p.Path) {
		// The place is recorded again, which says more.
		if err := f.Rec.Delete(ctx, entryplace.RowEntryMade); err != nil {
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
func (f Folder) askClaudeMD(ctx context.Context, dir string) (string, error) {
	file := filepath.Join(dir, entryplace.ClaudeMDFile)
	answer := ""
	if f.Terminal {
		fmt.Fprintf(f.Out, "Overwrite %s with nestbox's entry text? [y/N] ", f.Tilde(file))
		line, err := f.Lines.Line(ctx)
		f.Lines.End(f.Out)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err == nil {
			answer = strings.ToLower(strings.TrimSpace(line))
		}
	}
	if answer == "y" || answer == "yes" {
		if err := fsx.WriteFile(file, f.Text, layout.FileMode); err != nil {
			return "", fmt.Errorf("writing %s: %w", file, err)
		}
		fmt.Fprintf(f.Out, "Wrote nestbox's entry text to %s.\n", f.Tilde(file))
		return entryplace.ClaudeMDOverwritten, nil
	}
	fmt.Fprintln(f.Out, "Kept your CLAUDE.md; the entry runs without nestbox's text.")
	return entryplace.ClaudeMDKept, nil
}

// Leave records, for after an uninstall that keeps the data, that nestbox made the
// entry's folder, where only a record can tell it.
func (f Folder) Leave(ctx context.Context, p entryplace.Place) error {
	if left, ok := entryplace.Leave(p, f.Layout, f.Own); ok {
		b, err := json.Marshal(left)
		if err != nil {
			return err
		}
		return f.Rec.Put(ctx, entryplace.RowEntryMade, string(b))
	}
	return f.Rec.Delete(ctx, entryplace.RowEntryMade) // of an entry before this one
}

// Purge deletes what the purge said of the entry's folder. What was not so when
// the user was asked stays, and the next purge says it.
func (f Folder) Purge(ctx context.Context, p entryplace.Place) error {
	own := f.Own
	switch text := filepath.Join(p.Path, entryplace.ClaudeMDFile); {
	case p.Created && !p.Whole(f.Layout, own):
		return fmt.Errorf("%s now, which was not so when you were asked", p.NotWhole())
	case !p.Created && p.ClaudeMD != entryplace.ClaudeMDKept && entryplace.FileThere(text) && !entryplace.OwnText(p.Path, own):
		return fmt.Errorf("%s is not nestbox's text now, as it was when you were asked", f.Tilde(text))
	}
	// The record that an uninstall left holds for a folder that nobody touched. A purge
	// that is cut off is finished by the entry's own record.
	if _, left, err := f.Rec.Get(ctx, entryplace.RowEntryMade); err == nil && left && p.Created {
		b, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if err := f.Rec.Put(ctx, entryplace.RowEntryDir, string(b)); err != nil {
			f.Log.WarnErr("uninstall.entry", logx.Code(err, "not_recorded"), "the entry's folder could not be recorded; a purge that is cut off now may leave it")
		}
	}
	return entryplace.Purge(p)
}

// Place is the recorded place of an open database, the folder that an earlier
// uninstall left there, or the default when neither is recorded, with whether it is known that nestbox made the folder or
// not: without a record it did if the folder is empty or holds its own text.
func (f Folder) Place(ctx context.Context) (p entryplace.Place, known bool, err error) {
	v, ok, err := f.Rec.Get(ctx, entryplace.RowEntryDir)
	if err != nil {
		return p, false, err
	}
	if ok {
		if err := json.Unmarshal([]byte(v), &p); err != nil || !filepath.IsAbs(p.Path) {
			return p, false, fmt.Errorf("the recorded place of the entry %q cannot be read", v)
		}
		return p, true, nil
	}
	if v, _, err = f.Rec.Get(ctx, entryplace.RowEntryMade); err != nil {
		return p, false, err
	}
	if left, ok := entryplace.LeftOf(v); ok && left.Is(left.Path) {
		return entryplace.Place{Path: left.Path, Created: true}, true, nil
	}
	p.Path = f.Layout.DefaultEntry()
	p.Created = entryplace.FileThere(p.Path) && (entryplace.OnlyOwn(p.Path, f.Own) || entryplace.OwnText(p.Path, f.Own))
	return p, p.Created, nil
}
