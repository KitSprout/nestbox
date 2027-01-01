// Package settingsfile reads and writes nestbox's three settings files in the
// data location against the registry of declared keys. With a keeper of the
// confirmed copies, the reading in force is made from those copies, not from
// the files as they are, so a direct edit that waits for confirmation is not
// taken up by a reload.
package settingsfile

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// Keeper is the module that keeps the last confirmed copy of each of
// nestbox's settings files.
type Keeper interface {
	// Confirmed is the confirmed copy of a file; false when there is none
	// yet, and the file on disk counts.
	Confirmed(f settings.File) ([]byte, bool)
	// Written learns the new confirmed content of a file a module wrote
	// after the user confirmed the change, or that applies at once.
	Written(f settings.File, content []byte)
}

// Files is nestbox's settings files in one data location.
type Files struct {
	Layout   layout.Layout
	Registry *settings.Registry
	// Keeper keeps the confirmed copies; nil until a module registers.
	Keeper Keeper
	// Log and Unknown log each settings key this version does not know once
	// per run, on a reading by Read or Edit; with Unknown nil nothing is
	// logged.
	Log     *logx.Logger
	Unknown *UnknownKeys
}

// UnknownKeys remembers the unknown settings keys already logged in this
// run, so a key is logged once and again only when it is new.
type UnknownKeys struct{ seen map[string]bool }

// Note logs the keys of rep that this run has not logged yet. Nil is safe
// and logs nothing.
func (u *UnknownKeys) Note(log *logx.Logger, rep settings.Report) {
	if u == nil {
		return
	}
	if u.seen == nil {
		u.seen = map[string]bool{}
	}
	for _, k := range rep.Unknown {
		if u.seen[k.String()] {
			continue
		}
		u.seen[k.String()] = true
		l := log
		if k.Folder != "" {
			l = l.WithFolder(k.Folder)
		}
		l.Warn("settings.load", "unknown_key", "a settings key this version does not know is ignored",
			"file", k.File.Name(), "key", k.Path)
	}
}

// Path is where a settings file lives in the data location.
func Path(l layout.Layout, f settings.File) string {
	switch f {
	case settings.FoldersFile:
		return l.FolderSettings()
	case settings.RulesFile:
		return l.RulesSettings()
	}
	return l.HostSettings()
}

// read reads one settings file; absent, it is the content of a new file.
func (s *Files) read(f settings.File) ([]byte, bool, error) {
	b, ok, err := fsx.ReadIfExists(Path(s.Layout, f))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, false, err
	}
	return b, ok, nil
}

// confirmedRaw is the content of the three files the reading in force is
// made from: each confirmed copy, or the file where there is none.
func (s *Files) confirmedRaw() (map[settings.File][]byte, error) {
	raw := map[settings.File][]byte{}
	for _, f := range []settings.File{settings.HostFile, settings.FoldersFile, settings.RulesFile} {
		if s.Keeper != nil {
			if b, ok := s.Keeper.Confirmed(f); ok {
				raw[f] = b
				continue
			}
		}
		b, ok, err := s.read(f)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", f.Name(), err)
		}
		if ok {
			raw[f] = b
		}
	}
	return raw, nil
}

// inForce is the content of the confirmed copies alone.
func (s *Files) inForce() map[settings.File][]byte {
	raw := map[settings.File][]byte{}
	if s.Keeper == nil {
		return raw
	}
	for _, f := range []settings.File{settings.HostFile, settings.FoldersFile, settings.RulesFile} {
		if b, ok := s.Keeper.Confirmed(f); ok {
			raw[f] = b
		}
	}
	return raw
}

// Read reads the three files again, the confirmed copies where the keeper
// has them, so a direct edit waiting for confirmation is left out. A value
// of a confirmed copy this version cannot use counts as not set and the rest
// applies (settings.Registry.ParseOver); a file that does not parse otherwise
// is the error.
func (s *Files) Read() (*settings.Set, error) {
	raw, err := s.confirmedRaw()
	if err != nil {
		return nil, err
	}
	set, rep := s.Registry.ParseOver(s.inForce(), raw)
	if set == nil {
		return nil, fmt.Errorf("the settings files do not read: %v", rep.Problems)
	}
	s.Unknown.Note(s.Log, rep)
	return set, nil
}

// Unreadable says why the settings file of that name does not read as it stands, with
// its path and, where it is known, the line; "" when it does, or when no settings file
// has the name. A file that the system does not give now says nothing of what it holds.
func (s *Files) Unreadable(name string) string {
	for _, f := range []settings.File{settings.HostFile, settings.FoldersFile, settings.RulesFile} {
		if f.Name() != name {
			continue
		}
		var why []string
		now, ok, err := s.read(f)
		raw, errConfirmed := s.confirmedRaw()
		if ok && err == nil && errConfirmed == nil {
			raw[f] = now
			_, rep := s.Registry.ParseOver(s.inForce(), raw)
			for _, p := range rep.Problems {
				if p.File == f {
					why = append(why, strings.TrimPrefix(p.String(), name+": "))
				}
			}
		}
		if len(why) == 0 {
			return ""
		}
		return textfmt.HomePath(Path(s.Layout, f), s.Layout.Home) + " cannot be read (" + strings.Join(why, "; ") + ")"
	}
	return ""
}

// Edit is the one write of nestbox's settings files by a module, for a
// change that was confirmed or applies at once. edit gets the file's content
// and returns the new one. The file on disk gets the edit; so does the
// confirmed copy, which may lack a direct edit still waiting for
// confirmation, so that edit stays waiting and is not confirmed by this
// write. It returns the new reading.
func (s *Files) Edit(f settings.File, edit func(src []byte) ([]byte, error)) (*settings.Set, error) {
	cur, ok, err := s.read(f)
	if err != nil {
		return nil, err
	}
	if !ok {
		cur = settings.NewFile(f)
	}
	out, err := edit(cur)
	if err != nil {
		return nil, err
	}
	conf := out
	if k := s.Keeper; k != nil {
		if base, has := k.Confirmed(f); has && !bytes.Equal(base, cur) {
			if conf, err = edit(base); err != nil {
				return nil, err
			}
		}
	}
	raw, err := s.confirmedRaw()
	if err != nil {
		return nil, err
	}
	raw[f] = conf
	set, rep := s.Registry.ParseOver(s.inForce(), raw)
	if set == nil {
		return nil, fmt.Errorf("the settings would not read after this change: %v", rep.Problems)
	}
	s.Unknown.Note(s.Log, rep)
	path := Path(s.Layout, f)
	if !ok || !bytes.Equal(cur, out) {
		if err := fsx.EnsureDir(filepath.Dir(path)); err != nil {
			return nil, err
		}
		if err := fsx.WriteFile(path, out, layout.FileMode); err != nil {
			return nil, err
		}
	}
	if k := s.Keeper; k != nil {
		k.Written(f, conf)
	}
	return set, nil
}
