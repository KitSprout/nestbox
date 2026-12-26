package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"modernc.org/sqlite"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// The copies in state/backups: one a day, of which the newest dbBackupsKept
// stay, and the one before the tables last changed. Each name carries the UTC
// time it was written, which orders them. The folders beside them, each the
// copy of all stored data that a switch of versions made before a conversion,
// are none of the store's.
const (
	dbBackupsKept    = 3
	dailyPrefix      = "daily-"
	conversionPrefix = "conversion-"
	copySuffix       = ".db"
	stampFormat      = "20060102-150405"
	dayFormat        = "20060102"
)

// corruptKept is how many damaged files (each with its -wal and -shm) stay
// beside the database after restores: the newest three.
const corruptKept = 3

func (d *DB) stamp() string { return d.opts.Clock.Now().UTC().Format(stampFormat) }

// BackupIfDue writes today's copy when there is none for today (UTC) and
// keeps the newest dbBackupsKept daily copies. The warden calls it at start,
// since a warden restarted more often than daily never reaches a daily
// timer, and then once a day.
func (d *DB) BackupIfDue() error {
	if d.readOnly {
		return errors.New("the database is open read-only")
	}
	today := d.opts.Clock.Now().UTC().Format(dayFormat)
	if m, _ := filepath.Glob(filepath.Join(d.backups, dailyPrefix+today+"-*"+copySuffix)); len(m) > 0 {
		return nil
	}
	name, err := d.dailyCopy()
	if err != nil {
		return err
	}
	d.opts.Log.Info("store.copy", "the daily copy of the database was written", "file", name)
	return pruneCopies(d.backups, dailyPrefix, dbBackupsKept)
}

func (d *DB) dailyCopy() (name string, err error) {
	name = dailyPrefix + d.stamp() + copySuffix
	return name, d.vacuumInto(filepath.Join(d.backups, name))
}

// conversionCopy writes the copy before the tables change and removes older
// ones.
func (d *DB) conversionCopy() error {
	name := conversionPrefix + d.stamp() + copySuffix
	if err := d.vacuumInto(filepath.Join(d.backups, name)); err != nil {
		return err
	}
	d.opts.Log.Info("store.copy", "a copy of the database was written before its tables change", "file", name)
	return pruneCopies(d.backups, conversionPrefix, 1)
}

// vacuumInto writes a consistent copy to a temporary name and renames it into
// place, so a copy that exists is whole.
func (d *DB) vacuumInto(dest string) error {
	tmp := dest + ".tmp"
	_ = os.Remove(tmp)
	if _, err := d.sql.Exec("VACUUM INTO ?", tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, layout.FileMode); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dest)
}

// pruneCopies keeps the newest keep copies whose names start with prefix.
func pruneCopies(dir, prefix string, keep int) error {
	m, err := filepath.Glob(filepath.Join(dir, prefix+"*"+copySuffix))
	if err != nil {
		return err
	}
	slices.Sort(m)
	for len(m) > keep {
		if err := os.Remove(m[0]); err != nil {
			return err
		}
		m = m[1:]
	}
	return nil
}

// listCopies lists the copies, newest first: by the time in the name, or the
// file's time for a copy named otherwise.
func listCopies(dir string) ([]string, error) {
	m, err := filepath.Glob(filepath.Join(dir, "*"+copySuffix))
	if err != nil {
		return nil, err
	}
	when := map[string]time.Time{}
	for _, p := range m {
		when[p] = copyTime(p)
	}
	slices.SortStableFunc(m, func(a, b string) int { return when[b].Compare(when[a]) })
	return m, nil
}

func copyTime(p string) time.Time {
	base := strings.TrimSuffix(filepath.Base(p), copySuffix)
	for _, prefix := range []string{dailyPrefix, conversionPrefix} {
		if s, ok := strings.CutPrefix(base, prefix); ok {
			if t, err := time.Parse(stampFormat, s); err == nil {
				return t
			}
		}
	}
	if fi, err := os.Stat(p); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}

// restore puts the newest copy it can read in place of a damaged or missing
// database, or leaves no file, so a new one is made. A damaged file is moved
// aside first, with its -wal and -shm under the same time, so what was
// committed but not yet checkpointed is kept with it; a file that cannot be
// moved aside is an error and nothing is written over it.
func restore(path, dir string, o Options, cause Cause, side map[string]string) (Recovery, error) {
	rec := Recovery{Kind: StartedEmpty, Cause: cause}
	if cause == Corrupt {
		kept := path + ".corrupt-" + o.Clock.Now().UTC().Format(stampFormat)
		if err := os.Rename(path, kept); err != nil {
			dropSideLinks(side)
			return rec, fmt.Errorf("moving the damaged database aside: %w", err)
		}
		for _, suffix := range sideSuffixes {
			from := path + suffix
			if l, ok := side[suffix]; ok { // the file as it was before SQLite opened it
				from = l
				_ = os.Remove(path + suffix)
			}
			if err := os.Rename(from, kept+suffix); err != nil {
				_ = os.Remove(from)
			}
		}
		pruneCorrupt(path)
	}
	for _, suffix := range sideSuffixes { // a stale -wal must not join the restored or new database
		_ = os.Remove(path + suffix)
	}
	copies, _ := listCopies(dir)
	for _, c := range copies {
		if !usableCopy(c, o.Reader) {
			continue
		}
		b, err := os.ReadFile(c)
		if err != nil {
			continue
		}
		if err := fsx.WriteFile(path, b, layout.FileMode); err != nil {
			return rec, err
		}
		rec.Kind, rec.From = Restored, filepath.Base(c)
		return rec, nil
	}
	return rec, nil
}

// usableCopy: the copy reads, passes the integrity check and is of the form
// of this program.
func usableCopy(p string, reader int) bool {
	if fi, err := os.Stat(p); err != nil || fi.Size() == 0 { // SQLite takes an empty file for a database
		return false
	}
	s, err := openSQL("file:" + p + "?mode=ro&immutable=1")
	if err != nil {
		return false
	}
	defer s.Close()
	var res string
	if err := s.QueryRow("PRAGMA quick_check").Scan(&res); err != nil || res != "ok" {
		return false
	}
	rows, err := readSchema(s)
	return err == nil && guard(rows, reader) == nil
}

// errIntegrity: the integrity check ran and found damage.
var errIntegrity = errors.New("the integrity check failed")

func quickCheck(s *sql.DB) error {
	var res string
	if err := s.QueryRow("PRAGMA quick_check").Scan(&res); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("%w: %s", errIntegrity, res)
	}
	return nil
}

// SQLite's primary result codes for a damaged file.
const (
	sqliteCorrupt = 11
	sqliteNotADB  = 26
)

// damaged reports whether err means the file itself is damaged, as opposed
// to a fault around it (permissions, a full disk, a busy file).
func damaged(err error) bool {
	if errors.Is(err, errIntegrity) {
		return true
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff {
		case sqliteCorrupt, sqliteNotADB:
			return true
		}
	}
	return false
}

var sideSuffixes = []string{"-wal", "-shm"}

// linkSideFiles hard-links the database's -wal and -shm to <path>.open-wal
// and <path>.open-shm and returns the links made, by suffix. Where links
// cannot be made the files are not kept, and the open goes on.
func linkSideFiles(path string) map[string]string {
	out := map[string]string{}
	for _, suffix := range sideSuffixes {
		l := path + ".open" + suffix
		_ = os.Remove(l)
		if os.Link(path+suffix, l) == nil {
			out[suffix] = l
		}
	}
	return out
}

func dropSideLinks(side map[string]string) {
	for _, l := range side {
		_ = os.Remove(l)
	}
}

// pruneCorrupt keeps the newest corruptKept damaged files of path, each
// time's file with its -wal and -shm. The times sort in order.
func pruneCorrupt(path string) {
	m, _ := filepath.Glob(path + ".corrupt-*")
	prefix := path + ".corrupt-"
	byStamp := map[string][]string{}
	for _, f := range m {
		s := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(f, prefix), "-wal"), "-shm")
		byStamp[s] = append(byStamp[s], f)
	}
	stamps := make([]string, 0, len(byStamp))
	for s := range byStamp {
		stamps = append(stamps, s)
	}
	slices.Sort(stamps)
	for len(stamps) > corruptKept {
		for _, f := range byStamp[stamps[0]] {
			_ = os.Remove(f)
		}
		stamps = stamps[1:]
	}
}
