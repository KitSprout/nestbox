package backup

// One backup run: the files of the backup set that changed since this
// host's previous run (size or modification time) are copied into the
// run's own folder <destination>/<host>/<date-time>/, and its manifest
// names every file of the set with its SHA-256, size, modification time and
// the run folder holding its copy. Retention then keeps the runs that are
// among the newest keep_count or younger than keep_age, and deletes only the
// copies no kept run's manifest names. Nothing here starts a process.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/fsx"
)

const (
	// manifestName is the manifest's file name in each run's folder.
	manifestName = "manifest.json"
	// manifestSchema is the manifest's format; a reader of a lower one does
	// not guess.
	manifestSchema = 1
	// recheckTries is how many times a file that changed while it was
	// copied is copied.
	recheckTries = 3
	// runDirLayout is the UTC time a run folder is named after.
	runDirLayout = "20060102T150405Z"
)

// file is one file of the backup set: where it is, and its name under a
// run's folder (relative to Claude Code's config folder when it lies in it,
// else under "external/").
type file struct {
	Rel  string
	Path string
}

// manifest is a run's record of the backup set.
type manifest struct {
	Schema int       `json:"schema"`
	Host   string    `json:"host"`
	At     time.Time `json:"at"`
	Dir    string    `json:"dir"` // <host>/<date-time>, relative to the destination
	Files  []entry   `json:"files"`
}

// entry is one file of a manifest. Run is the run folder holding the copy:
// the manifest's own for a file this run copied, an earlier one's for a file
// that had not changed.
type entry struct {
	Rel     string    `json:"rel"`
	Path    string    `json:"path"`
	SHA256  string    `json:"sha256"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mtime"`
	Run     string    `json:"run"`
}

// runOptions are the inputs of one run.
type runOptions struct {
	Destination string
	Host        string   // the host's name now: the run goes under it
	Names       []string // every name the host has had, Host among them
	KeepCount   int
	KeepAge     time.Duration
	Now         time.Time
	// HadRuns: a run into this destination was recorded as done, so its
	// host folder must be there (an unmounted share's mount point is an
	// empty folder).
	HadRuns bool
	// afterRead, when set, runs after each read of a file (tests change the
	// file here).
	afterRead func(path string, attempt int)
}

// runResult is what a run did.
type runResult struct {
	Dir            string
	Files          int
	Copied         int
	Bytes          int64
	Skipped        int
	ManifestSHA256 string
	Retention      retention
}

// retention is what retention found and did.
type retention struct {
	// Damaged are runs whose manifest is there but cannot be read: no restore
	// point, and their folders are left as they are (newer runs may name
	// copies in them).
	Damaged []*manifestError
	Removed []string // run folders removed whole
	Err     error    // why it ended early; the runs stay for now
}

// errUnusable: the destination cannot be used.
var errUnusable = errors.New("the backup destination cannot be used")

type unusableError struct{ err error }

func (e unusableError) Error() string   { return errUnusable.Error() + ": " + e.err.Error() }
func (e unusableError) Unwrap() []error { return []error{errUnusable, e.err} }

func unusable(err error) error { return unusableError{err} }

// runDirPattern is a run folder's name: the UTC time, with a counter when two
// runs start in the same second.
var runDirPattern = regexp.MustCompile(`^\d{8}T\d{6}Z(-\d+)?$`)

// checkDestination says whether the destination is a folder that can be
// used. A missing destination is a share that is not mounted: it is never
// created, or the backup would fill the local disk instead.
func checkDestination(dest string) error {
	if dest == "" || !filepath.IsAbs(dest) {
		return unusable(fmt.Errorf("%q is not an absolute path", dest))
	}
	st, err := os.Stat(dest)
	if err == nil && !st.IsDir() {
		err = errors.New("not a folder")
	}
	if err != nil {
		return unusable(err)
	}
	return nil
}

// checkRuns is checkDestination, and for a destination that held this
// host's runs, that a folder of one of its names is still there: one
// that is gone means a share not mounted over its empty mount point, where
// a run would fill the local disk.
func (o runOptions) checkRuns() error {
	if err := checkDestination(o.Destination); err != nil {
		return err
	}
	if !o.HadRuns {
		return nil
	}
	for _, n := range o.Names {
		if st, err := os.Stat(filepath.Join(o.Destination, n)); err == nil && st.IsDir() {
			return nil
		}
	}
	return unusable(errors.New("it holds none of this host's earlier backups; is the share mounted?"))
}

// makeRun makes one backup of files.
func makeRun(ctx context.Context, o runOptions, files []file) (runResult, error) {
	if err := o.checkRuns(); err != nil {
		return runResult{}, err
	}
	dir, err := newRunDir(o.Destination, o.Host, o.Now)
	if err != nil {
		return runResult{}, unusable(err)
	}
	prev := map[string]entry{}
	if sn := takeSnapshot(o.Destination, o.Names); len(sn.readable) > 0 {
		for _, e := range sn.readable[0].m.Files {
			prev[e.Rel] = e
		}
	}
	res := runResult{Dir: dir}
	m := manifest{Schema: manifestSchema, Host: o.Host, At: o.Now.UTC(), Dir: dir, Files: []entry{}}
	done := map[string]bool{}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if !filepath.IsLocal(filepath.FromSlash(f.Rel)) || done[f.Rel] {
			continue
		}
		done[f.Rel] = true
		info, err := os.Lstat(f.Path)
		if err != nil || !info.Mode().IsRegular() {
			res.Skipped++
			continue
		}
		if p, ok := prev[f.Rel]; ok && p.Size == info.Size() && p.ModTime.Equal(info.ModTime().UTC()) && copyIntact(o.Destination, p) {
			p.Path = f.Path
			m.Files = append(m.Files, p)
			continue
		}
		e, ok, err := o.copyFile(f, dir)
		switch {
		case err != nil:
			return res, err
		case !ok:
			res.Skipped++
		default:
			m.Files = append(m.Files, e)
			res.Copied++
			res.Bytes += e.Size
		}
	}
	res.Files = len(m.Files)
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return res, err
	}
	b = append(b, '\n')
	if err := fsx.WriteFile(filepath.Join(o.Destination, filepath.FromSlash(dir), manifestName), b, 0o600); err != nil {
		return res, unusable(err)
	}
	h := sha256.Sum256(b)
	res.ManifestSHA256 = hex.EncodeToString(h[:])
	res.Retention = retain(o)
	return res, nil
}

// newRunDir makes the run's folder <host>/<date-time> under the destination.
func newRunDir(dest, host string, now time.Time) (string, error) {
	if err := os.MkdirAll(filepath.Join(dest, host), 0o700); err != nil {
		return "", err
	}
	base := now.UTC().Format(runDirLayout)
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name += "-" + strconv.Itoa(i)
		}
		err := os.Mkdir(filepath.Join(dest, host, name), 0o700)
		if err == nil {
			return host + "/" + name, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
}

// copyPathOf is where the copy a manifest entry names lies.
func copyPathOf(dest, run, rel string) string {
	return filepath.Join(dest, filepath.FromSlash(run), filepath.FromSlash(rel))
}

// copyIntact: the copy an entry names is there with the entry's size.
func copyIntact(dest string, e entry) bool {
	st, err := os.Stat(copyPathOf(dest, e.Run, e.Rel))
	return err == nil && st.Mode().IsRegular() && st.Size() == e.Size
}

// destWriter marks write errors as the destination's.
type destWriter struct{ w io.Writer }

func (d destWriter) Write(p []byte) (int, error) {
	n, err := d.w.Write(p)
	if err != nil {
		err = unusable(err)
	}
	return n, err
}

// copyFile copies f into the run's folder, hashing what it copies. A file
// whose size or time changed during the copy is copied again, up to
// recheckTries times; the entry records the values read before the last
// copy, so a file still changing is found changed by the next run. ok is
// false for a file that vanished or could not be read.
func (o runOptions) copyFile(f file, dir string) (e entry, ok bool, err error) {
	dst := copyPathOf(o.Destination, dir, f.Rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return e, false, unusable(err)
	}
	for attempt := 1; ; attempt++ {
		before, err := os.Lstat(f.Path)
		if err != nil || !before.Mode().IsRegular() {
			return e, false, nil
		}
		sum, n, err := copyHashed(f.Path, dst)
		var ue unusableError
		if errors.As(err, &ue) {
			return e, false, err
		}
		if err != nil {
			return e, false, nil
		}
		if o.afterRead != nil {
			o.afterRead(f.Path, attempt)
		}
		after, err := os.Lstat(f.Path)
		if err != nil {
			return e, false, nil
		}
		if attempt >= recheckTries || after.Size() == before.Size() && after.ModTime().Equal(before.ModTime()) {
			return entry{Rel: f.Rel, Path: f.Path, SHA256: sum, Size: n, ModTime: before.ModTime().UTC(), Run: dir}, true, nil
		}
	}
}

func copyHashed(src, dst string) (sum string, n int64, err error) {
	in, err := os.Open(src)
	if err != nil {
		return "", 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", 0, unusable(err)
	}
	h := sha256.New()
	n, err = io.Copy(io.MultiWriter(destWriter{out}, h), in)
	if err == nil {
		if e := out.Sync(); e != nil {
			err = unusable(e)
		}
	}
	if e := out.Close(); e != nil && err == nil {
		err = unusable(e)
	}
	return hex.EncodeToString(h.Sum(nil)), n, err
}

// manifestError is a run's manifest that is there but cannot be read.
type manifestError struct {
	Run string // the run folder, relative to the destination
	Err error
}

func (e *manifestError) Error() string { return e.Run + ": " + e.Err.Error() }
func (e *manifestError) Unwrap() error { return e.Err }

// snapshot is one reading of the runs under the destination: readable ones
// (newest first, their manifests kept), damaged ones and those without a
// manifest (unfinished).
type snapshot struct {
	readable []snapRun
	damaged  []*manifestError
	absent   []string
	ids      map[string]fileID
}

type snapRun struct {
	Dir string
	At  time.Time
	m   manifest
}

// fileID is a directory's device and inode: retention removes only a folder
// that is still the one it read.
type fileID struct{ dev, ino uint64 }

func dirID(path string) (fileID, bool) {
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() {
		return fileID{}, false
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, false
	}
	return fileID{dev: uint64(sys.Dev), ino: uint64(sys.Ino)}, true
}

// takeSnapshot reads the runs under any of names.
func takeSnapshot(dest string, names []string) snapshot {
	sn := snapshot{ids: map[string]fileID{}}
	for _, name := range names {
		ents, err := os.ReadDir(filepath.Join(dest, name))
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !e.IsDir() || !runDirPattern.MatchString(e.Name()) {
				continue
			}
			dir := name + "/" + e.Name()
			if id, ok := dirID(filepath.Join(dest, name, e.Name())); ok {
				sn.ids[dir] = id
			}
			if _, err := os.Lstat(filepath.Join(dest, name, e.Name(), manifestName)); errors.Is(err, fs.ErrNotExist) {
				sn.absent = append(sn.absent, dir)
				continue
			}
			m, err := readManifest(dest, dir)
			if err != nil {
				sn.damaged = append(sn.damaged, &manifestError{Run: dir, Err: err})
				continue
			}
			sn.readable = append(sn.readable, snapRun{Dir: dir, At: m.At, m: m})
		}
	}
	slices.SortFunc(sn.readable, func(a, b snapRun) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return strings.Compare(b.Dir, a.Dir)
	})
	return sn
}

// readManifest reads the manifest of run dir; one of a higher schema is an
// error, since a restore must not guess its meaning.
func readManifest(dest, dir string) (manifest, error) {
	b, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(dir), manifestName))
	if err != nil {
		return manifest{}, err
	}
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return manifest{}, fmt.Errorf("manifest of %s: %w", dir, err)
	}
	if m.Schema < 1 || m.Schema > manifestSchema {
		return manifest{}, fmt.Errorf("manifest of %s: schema %d, this version reads up to %d", dir, m.Schema, manifestSchema)
	}
	return m, nil
}

// keeps says whether the readable run at position i (newest first) is kept:
// the newest always, then each among the newest KeepCount or younger than
// KeepAge; a run is deleted only when it is beyond both.
func (o runOptions) keeps(i int, at time.Time) bool {
	return i == 0 || i < o.KeepCount || o.KeepAge > 0 && o.Now.Sub(at) <= o.KeepAge
}

// retain applies retention under every name of the host: every file in a
// readable or unfinished run's folder that no kept run's manifest names is
// deleted, then the folders left empty. A damaged run's folder is never
// touched.
func retain(o runOptions) retention {
	sn := takeSnapshot(o.Destination, o.Names)
	needed := map[string]bool{}
	for i, r := range sn.readable {
		if !o.keeps(i, r.At) {
			continue
		}
		needed[r.Dir+"/"+manifestName] = true
		for _, f := range r.m.Files {
			needed[f.Run+"/"+f.Rel] = true
		}
	}
	// A kept run's folder holds only copies its own manifest names, so
	// only the unfinished runs and those beyond retention are walked.
	candidates := append([]string(nil), sn.absent...)
	for i, r := range sn.readable {
		if !o.keeps(i, r.At) {
			candidates = append(candidates, r.Dir)
		}
	}
	out := retention{Damaged: sn.damaged}
	var errs []error
	for _, dir := range candidates {
		path := filepath.Join(o.Destination, filepath.FromSlash(dir))
		if id, ok := dirID(path); !ok || id != sn.ids[dir] {
			continue // replaced or gone since it was read
		}
		errs = append(errs, prune(o.Destination, dir, needed))
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			out.Removed = append(out.Removed, dir)
		}
	}
	out.Err = errors.Join(errs...)
	return out
}

// prune deletes what in run folder dir is not needed, then the folders left
// empty, the run folder too.
func prune(dest, dir string, needed map[string]bool) error {
	root := filepath.Join(dest, filepath.FromSlash(dir))
	var dirs []string
	var errs []error
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			errs = append(errs, err)
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		rel, _ := filepath.Rel(dest, p)
		if !needed[filepath.ToSlash(rel)] {
			if err := os.Remove(p); err != nil {
				errs = append(errs, err)
			}
		}
		return nil
	})
	for _, d := range slices.Backward(dirs) {
		_ = os.Remove(d) // only an empty folder goes
	}
	return errors.Join(errs...)
}

// parseSchedule reads a daily time "HH:MM".
func parseSchedule(s string) (hour, minute int, err error) {
	h, m, ok := strings.Cut(s, ":")
	hour, err1 := strconv.Atoi(h)
	minute, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || len(h) != 2 || len(m) != 2 || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, 0, fmt.Errorf("%q is not a time of day HH:MM", s)
	}
	return hour, minute, nil
}

// lastSlot is the latest scheduled time at or before now, in now's zone.
func lastSlot(now time.Time, hour, minute int) time.Time {
	slot := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if now.Before(slot) {
		slot = time.Date(now.Year(), now.Month(), now.Day()-1, hour, minute, 0, 0, now.Location())
	}
	return slot
}

// nextSlot is the first scheduled time after now.
func nextSlot(now time.Time, hour, minute int) time.Time {
	s := lastSlot(now, hour, minute)
	return time.Date(s.Year(), s.Month(), s.Day()+1, hour, minute, 0, 0, s.Location())
}

// due says whether the scheduled backup is due: the latest scheduled time
// at or before now has no run at or after it. A host that was off at the
// time catches up.
func due(now, last time.Time, hour, minute int) bool {
	return last.Before(lastSlot(now, hour, minute))
}
