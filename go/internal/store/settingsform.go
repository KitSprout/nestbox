package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"

	"nestbox/internal/decl"
	"nestbox/internal/layout"
)

// SettingsForm finds the form of nestbox's settings files, for the look of
// their format and for a start, which makes no database beside settings of an
// earlier form. db is what was found of the database.
//
// The confirmed copies, which nestbox writes, say it: the lowest form any of
// them states, since a copy that is behind is still to be converted. The files,
// which anybody edits, count only where there are no such copies and no
// database of the present form; the highest form counts there, so that an old
// first line in one of them does not make the host's data old. Where nothing
// states a form, it is that of the database they were kept beside. Files alone
// on a host where nestbox was never placed were written by hand before the first
// install and are no stored data yet.
func SettingsForm(lay layout.Layout, db decl.Found) (decl.Found, error) {
	files := []string{lay.HostSettings(), lay.FolderSettings(), lay.RulesSettings()}
	var copies []string
	for _, f := range files {
		copies = append(copies, filepath.Join(lay.Confirmed(), filepath.Base(f)))
	}
	stated, kept, err := statedForms(copies)
	if err != nil {
		return decl.Found{}, err
	}
	out := decl.Found{Present: true, Form: decl.SettingsForm}
	if len(stated) > 0 {
		for _, f := range stated {
			out.Form = min(out.Form, f)
		}
		if top := stated[0]; out.Form == decl.SettingsForm { // none is behind; one may be ahead
			for _, f := range stated {
				top = max(top, f)
			}
			out.Form = top
		}
		return out, nil
	}
	stated, written, err := statedForms(files)
	switch {
	case err != nil:
		return decl.Found{}, err
	case !kept && !written:
		return decl.Found{}, nil
	case db.Present && db.Form >= Form:
		return out, nil
	case !db.Present && !kept && !placed(lay):
		return decl.Found{}, nil
	case len(stated) > 0:
		out.Form = 0
		for _, f := range stated {
			out.Form = max(out.Form, f)
		}
	case db.Present:
		out.Form = max(firstReader, db.Form)
	}
	return out, nil
}

// statedForms are the forms the files state, and whether any file is there.
// One that does not read says nothing.
func statedForms(paths []string) (stated []int, there bool, err error) {
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, there, err
		}
		there = true
		var doc struct {
			Schema any `toml:"schema"`
		}
		if _, err := toml.Decode(string(b), &doc); err == nil {
			if n, ok := doc.Schema.(int64); ok && n > 0 {
				stated = append(stated, int(n))
			}
		}
	}
	return stated, there, nil
}

// placed says whether an install ever placed nestbox on this host.
func placed(lay layout.Layout) bool {
	_, err := os.Lstat(lay.Bin())
	return err == nil
}

// earlierSettings is the refusal of a start beside settings of an earlier form;
// nil where there are none. Settings that cannot be read stop no start: their
// module reports them. A database asked for in an earlier form than this
// program's has settings of its own time beside it.
func (o Options) earlierSettings(lay layout.Layout, db decl.Found) *OlderError {
	if o.Reader < Form {
		return nil
	}
	f, err := SettingsForm(lay, db)
	if err != nil || !f.Present || f.Form >= decl.SettingsForm {
		return nil
	}
	return &OlderError{Form: f.Form, Reader: decl.SettingsForm}
}
