// Package confirmed keeps the last confirmed copy of each of nestbox's
// settings files, in state/confirmed/, with a row in changes_snapshots for
// each confirmed version. The settings in force are made from these copies.
package confirmed

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/settingsfile"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// Files are nestbox's settings files.
var Files = []settings.File{settings.HostFile, settings.FoldersFile, settings.RulesFile}

// FileNamed is the settings file of a name.
func FileNamed(name string) (settings.File, bool) {
	for _, f := range Files {
		if f.Name() == name {
			return f, true
		}
	}
	return 0, false
}

// Copies are the confirmed copies: the core's settings keeper.
type Copies struct {
	c       core.Core
	content map[settings.File][]byte
	left    []settings.Problem
	unfit   []settings.Problem
	// ChangeID is the change whose apply writes the copy next, for its
	// snapshot row.
	ChangeID string
}

// New returns the copies, not read yet.
func New(c core.Core) *Copies {
	return &Copies{c: c, content: map[settings.File][]byte{}}
}

func (s *Copies) path(f settings.File) string {
	return filepath.Join(s.c.Layout().Confirmed(), f.Name())
}

// Load reads the confirmed copies, whatever they hold: Left and Unfit say what
// this version cannot use. For a copy that a newer version converted it reads
// the one kept from before. A file with no copy yet (the first start)
// is confirmed as it is when it reads, or as an empty file when there is
// none, a file written by hand for an earlier version brought to the present
// form first; one that does not read gets no copy, and the compare reports it.
func (s *Copies) Load() error {
	raw := map[settings.File][]byte{}
	for _, f := range Files {
		b, ok, err := settings.ReadCopy(s.c.Layout(), f)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if ok {
			s.content[f] = b
			raw[f] = b
		}
	}
	for _, f := range Files {
		if _, ok := s.content[f]; ok {
			continue
		}
		b, ok, err := fsx.ReadIfExists(settingsfile.Path(s.c.Layout(), f))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if !ok {
			// No file yet: the confirmed state is an empty file, so a file
			// made by hand later is a direct edit like any other.
			s.Written(f, settings.NewFile(f))
			continue
		}
		if now, notes := settings.ByHand(f, b); !bytes.Equal(now, b) {
			if err := fsx.WriteFile(settingsfile.Path(s.c.Layout(), f), now, layout.FileMode); err != nil {
				return err
			}
			for _, n := range notes {
				s.c.Log().Warn("settings.load", "setting_not_kept", "a setting written for an earlier version could not be kept as it was",
					"file", f.Name(), "key", n.Key, "what", n.Bare)
			}
			b = now
		}
		trial := cloneRaw(raw)
		trial[f] = b
		if set, _ := s.c.SettingsFiles().Registry().Parse(trial); set != nil {
			raw[f] = b
			s.Written(f, b)
		}
	}
	s.publish()
	return nil
}

func cloneRaw(m map[settings.File][]byte) map[settings.File][]byte {
	out := map[settings.File][]byte{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Confirmed is the confirmed copy of a file.
func (s *Copies) Confirmed(f settings.File) ([]byte, bool) {
	b, ok := s.content[f]
	return b, ok
}

// Written keeps new confirmed content: the copy in state/confirmed/ and a
// snapshot row. A copy that cannot be written stays in memory and is tried
// again at the next write; the file itself has the content already.
func (s *Copies) Written(f settings.File, content []byte) {
	if old, ok := s.content[f]; ok && bytes.Equal(old, content) {
		return
	}
	s.content[f] = bytes.Clone(content)
	if err := fsx.EnsureDir(s.c.Layout().Confirmed()); err == nil {
		err = fsx.WriteFile(s.path(f), content, layout.FileMode)
		if err != nil {
			s.c.Log().Warn("changes", "copy_unwritable", "a confirmed copy could not be written", "file", f.Name(), "err", err)
		}
	}
	now := s.c.Now()
	id := s.ChangeID
	_ = s.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO changes_snapshots (file, confirmed_at, change_id, content) VALUES (?, ?, ?, ?)`,
			f.Name(), now.UTC().Format(time.RFC3339Nano), id, string(content))
		return err
	})
	s.publish()
}

// Read reads raw, what a change makes of the copies: what this version cannot
// use of the copies themselves does not refuse it
// (settings.Registry.ParseOver).
func (s *Copies) Read(raw map[settings.File][]byte) (*settings.Set, settings.Report) {
	return s.c.SettingsFiles().Registry().ParseOver(s.content, raw)
}

// Left are the values of the copies this version cannot use, which count as
// not set.
func (s *Copies) Left() []settings.Problem { return s.left }

// Unfit are the reasons the copies cannot be used at all; none when they can.
func (s *Copies) Unfit() []settings.Problem { return s.unfit }

// publish follows new content of the copies: what cannot be used, and
// the confirmed settings version fact, a digest of the three copies.
func (s *Copies) publish() {
	_, rep := s.Read(s.content)
	s.left, s.unfit = rep.Left, rep.Problems
	h := sha256.New()
	for _, f := range Files {
		fmt.Fprintf(h, "%s\x00%d\x00", f.Name(), len(s.content[f]))
		h.Write(s.content[f])
	}
	s.c.Publish(facts.SetSettingsVersion(hex.EncodeToString(h.Sum(nil))[:12]))
}

// With is the confirmed content of the three files with f replaced.
func (s *Copies) With(f settings.File, b []byte) map[settings.File][]byte {
	raw := map[settings.File][]byte{}
	for _, g := range Files {
		if v, ok := s.content[g]; ok {
			raw[g] = v
		}
	}
	raw[f] = b
	return raw
}

// Restore puts the confirmed copy back into the file, keeping the edited
// content in config/rejected/.
func (s *Copies) Restore(f settings.File, edited []byte, tag string) {
	l := s.c.Layout()
	if err := fsx.EnsureDir(l.Rejected()); err == nil {
		name := fmt.Sprintf("%s-%s-%s", s.c.Now().UTC().Format("20060102T150405Z"), tag, f.Name())
		_ = fsx.WriteFile(filepath.Join(l.Rejected(), name), edited, layout.FileMode)
	}
	conf, ok := s.content[f]
	if !ok {
		_ = os.Remove(settingsfile.Path(s.c.Layout(), f))
		return
	}
	if err := fsx.WriteFile(settingsfile.Path(s.c.Layout(), f), conf, layout.FileMode); err != nil {
		s.c.Log().Warn("changes", "restore_failed", "a rejected direct edit could not be put back", "file", f.Name(), "err", err)
	}
}

// Sweep deletes the snapshot rows of confirmed copies older than the log
// retention, in the pass of the sweep that sent the notification. The newest
// copy of each file is always kept, however old; nothing is deleted while the
// retention is off.
func (s *Copies) Sweep(data any) {
	sweep, ok := data.(core.Sweep)
	if !ok || sweep.LogRetention <= 0 {
		return
	}
	cutoff := sweep.At.Add(-sweep.LogRetention)
	err := s.c.Tx(func(tx *store.Tx) error {
		type row struct {
			rowid int64
			file  string
			at    time.Time
		}
		rows, err := tx.Query(`SELECT rowid, file, confirmed_at FROM changes_snapshots`)
		if err != nil {
			return err
		}
		var all []row
		newest := map[string]time.Time{}
		for rows.Next() {
			var r row
			var at string
			if err := rows.Scan(&r.rowid, &r.file, &at); err != nil {
				rows.Close()
				return err
			}
			t, err := time.Parse(time.RFC3339Nano, at)
			if err != nil {
				continue
			}
			r.at = t
			all = append(all, r)
			if t.After(newest[r.file]) {
				newest[r.file] = t
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, r := range all {
			if r.at.Before(cutoff) && r.at.Before(newest[r.file]) {
				if _, err := tx.Exec(`DELETE FROM changes_snapshots WHERE rowid = ?`, r.rowid); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		s.c.Log().WarnErr("changes.sweep", logx.Code(err, "db_write"), "old confirmed copies could not be deleted")
	}
}
