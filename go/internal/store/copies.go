package store

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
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
// stay, and the one from when the tables last changed: before what only adds to
// them, after a conversion. Each name carries the UTC
// time it was written, which orders them. The folders beside them, each the
// copy of all stored data that a switch of versions made before a conversion,
// are none of the store's.
const (
	// dbBackupsKept is how many of the daily copies stay.
	//
	//nestbox:fixed db_backups_kept
	dbBackupsKept = 3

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
	if m, _ := fsx.Match(d.backups, dailyPrefix+today+"-*"+copySuffix); len(m) > 0 {
		return nil
	}
	name := dailyPrefix + d.stamp() + copySuffix
	if err := d.vacuumInto(filepath.Join(d.backups, name)); err != nil {
		return err
	}
	d.opts.Log.Info("store.copy", "the daily copy of the database was written", "file", name)
	return pruneCopies(d.backups, dailyPrefix, dbBackupsKept)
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
	m, err := fsx.Match(dir, prefix+"*"+copySuffix)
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
	m, err := fsx.Match(dir, "*"+copySuffix)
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

// copiesUnread refuses to go by the folder of the copies where it is there and
// cannot be read: whether one could take the place of a lost database is not known.
func copiesUnread(dir string) *OlderError {
	if _, err := os.ReadDir(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &OlderError{Copies: dir}
	}
	return nil
}

// AllowCopies is what lets this program read the folder of the copies.
func (e *OlderError) AllowCopies() string {
	return "allow your account to read it (chmod u+rwx '" + strings.ReplaceAll(e.Copies, "'", `'\''`) +
		"', after sudo chown where it belongs to another account)"
}

// CopiesUnread is an *OlderError that names the folder of the copies (Copies) where
// the database is lost and that folder cannot be read; else nil. It changes nothing.
func CopiesUnread(lay layout.Layout) error {
	_, err := look(lay.Data)
	if !errors.As(err, new(*OlderError)) {
		return nil
	}
	return err
}

// NothingLeft says that there is neither a database nor a copy of one.
func NothingLeft(lay layout.Layout) bool {
	copies, _ := listCopies(lay.DBBackups())
	_, err := os.Stat(lay.DB())
	return err != nil && len(copies) == 0 && copiesUnread(lay.DBBackups()) == nil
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

// restore puts the newest whole copy in place of a damaged or missing
// database, or leaves no file, so a new one is made. A copy of an earlier form
// is not put in place unless that is accepted: it is an *OlderError, and what
// is there stays; so it does where older says that the settings are of an earlier
// form. A damaged file is moved
// aside first, with its -wal and -shm under the same time, so what was
// committed but not yet checkpointed is kept with it; a file that cannot be
// moved aside is an error and nothing is written over it.
func restore(path, dir string, o Options, cause Cause, side map[string]string, older *OlderError) (Recovery, error) {
	rec := Recovery{Kind: StartedEmpty, Cause: cause}
	c, found := newestCopy(dir, o.Reader)
	if found && !o.AcceptOlder {
		if err := guard(c.rows, o.Reader); err != nil {
			putSideLinksBack(path, side, cause)
			return rec, err
		}
	}
	if older != nil {
		putSideLinksBack(path, side, cause)
		return rec, older
	}
	if cause == Corrupt {
		kept := path + ".corrupt-" + o.Clock.Now().UTC().Format(stampFormat)
		if err := os.Rename(path, kept); err != nil {
			dropSideLinks(side)
			return rec, fmt.Errorf("moving the damaged database aside: %w", err)
		}
		for _, suffix := range sideSuffixes {
			from := path + suffix
			if l := side[suffix]; l != "" { // the file as it was before SQLite opened it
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
	if !found {
		return rec, nil
	}
	b, err := os.ReadFile(c.path)
	if err != nil {
		return rec, err
	}
	if err := fsx.WriteFile(path, b, layout.FileMode); err != nil {
		return rec, err
	}
	rec.Kind, rec.From = Restored, filepath.Base(c.path)
	return rec, nil
}

// wholeCopy is a copy that reads and passes the integrity check, with its
// schema rows.
type wholeCopy struct {
	path string
	rows map[string]schemaRow
}

// newestCopy finds the newest whole copy that is of no later form than reader.
func newestCopy(dir string, reader int) (wholeCopy, bool) {
	copies, _ := listCopies(dir)
	for _, p := range copies {
		if rows, ok := readCopy(p); ok && formOf(rows) <= reader {
			return wholeCopy{p, rows}, true
		}
	}
	return wholeCopy{}, false
}

// readCopy reads a copy's schema rows; ok is false for one that is not whole.
func readCopy(p string) (rows map[string]schemaRow, ok bool) {
	if fi, err := os.Stat(p); err != nil || fi.Size() == 0 { // SQLite takes an empty file for a database
		return nil, false
	}
	s, err := openSQL(p, "mode=ro&immutable=1")
	if err != nil {
		return nil, false
	}
	defer s.Close()
	if quickCheck(s) != nil {
		return nil, false
	}
	rows, err = readSchema(s)
	return rows, err == nil && len(rows) > 0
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
// and <path>.open-shm and returns the links made, by suffix; "" stands for a
// file that is there and could not be linked. Such a file is not kept, and the
// open goes on.
func linkSideFiles(path string) map[string]string {
	out := map[string]string{}
	for _, suffix := range sideSuffixes {
		l := path + ".open" + suffix
		_ = os.Remove(l)
		if err := os.Link(path+suffix, l); err == nil {
			out[suffix] = l
		} else if !errors.Is(err, fs.ErrNotExist) {
			out[suffix] = ""
		}
	}
	return out
}

func dropSideLinks(side map[string]string) {
	for _, l := range side {
		if l != "" {
			_ = os.Remove(l)
		}
	}
}

// putSideLinksBack leaves a damaged database's -wal and -shm as they were
// before SQLite opened it.
func putSideLinksBack(path string, side map[string]string, cause Cause) {
	if cause != Corrupt {
		return
	}
	for _, suffix := range sideSuffixes {
		if l, was := side[suffix]; l != "" {
			_ = os.Rename(l, path+suffix)
			_ = os.Remove(l) // still there where both are the same file
		} else if !was {
			_ = os.Remove(path + suffix)
		}
	}
}

// pruneCorrupt keeps the newest corruptKept damaged files of path, each
// time's file with its -wal and -shm. The times sort in order.
func pruneCorrupt(path string) {
	m, _ := beside(path, setAside)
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

// DatabaseFiles are the files at path that are the database's: itself, which
// comes first, those that SQLite keeps beside it, the damaged ones set aside, and
// what a write or a start that was cut left. They go by their whole names, so
// that nothing else in the folder is taken for one of them.
func DatabaseFiles(path string) ([]string, error) {
	var out []string
	for _, rest := range databaseFiles {
		if fi, err := os.Lstat(path + rest); err == nil && fi.Mode().IsRegular() {
			out = append(out, path+rest)
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	more, err := beside(path, func(name, file string) bool { return setAside(name, file) || cutWrite(name, file) })
	return append(out, more...), err
}

// CutWrites are the files that writes of the database at path left which were
// cut. They lie where it does, also where path is a link.
func CutWrites(path string) ([]string, error) {
	at, err := fsx.Resolve(path)
	if err != nil {
		return nil, err
	}
	return beside(at, cutWrite)
}

// beside are the files in the folder of path that are of its name, as is says.
func beside(path string, is func(name, file string) bool) ([]string, error) {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.Type().IsRegular() && is(filepath.Base(path), e.Name()) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out, nil
}

// OfDatabase says whether file is one of those of the database name in the same
// folder (DatabaseFiles).
func OfDatabase(name, file string) bool {
	rest, ok := strings.CutPrefix(file, name)
	return ok && slices.Contains(databaseFiles, rest) || setAside(name, file) || cutWrite(name, file)
}

// databaseFiles end the names of the database and of those beside it that are
// always named alike.
var databaseFiles = []string{"", "-wal", "-shm", "-journal", ".open-wal", ".open-shm"}

// setAside says whether file is a damaged database name that was set aside, or
// one of the files beside it.
func setAside(name, file string) bool {
	stamp, ok := strings.CutPrefix(file, name+".corrupt-")
	for _, side := range sideSuffixes {
		stamp = strings.TrimSuffix(stamp, side)
	}
	_, err := time.Parse(stampFormat, stamp)
	return ok && err == nil
}

// cutWrite says whether file is what a write of the database name left that was
// cut (fsx.WriteFile).
func cutWrite(name, file string) bool {
	n, ok := strings.CutPrefix(file, "."+name+".tmp-")
	return ok && n != "" && strings.Trim(n, "0123456789") == ""
}
