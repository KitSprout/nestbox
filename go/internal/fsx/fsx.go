// Package fsx is nestbox's one way of writing files. nestbox's own files are
// replaced in one step: written to a temporary file in the same folder,
// flushed, then renamed over the original. Files Claude Code also writes
// (~/.claude.json, its settings files) are changed by the shared-file rule:
// read whole, change only the value, write a temporary file, check the
// original is unchanged since the read, replace it keeping its permissions,
// and read it back, retrying a bounded number of times when the original
// changed meanwhile. It also holds file locks, hard links and disk space.
package fsx

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

const (
	// writeRetryCount is how many times a shared-file write whose original
	// changed meanwhile is retried within writeRetryWindow, spaced evenly.
	//
	//nestbox:fixed write_retry_count
	writeRetryCount = 5
	// writeRetryWindow is the time of those retries.
	//
	//nestbox:fixed write_retry_window
	writeRetryWindow = 2 * time.Second
)

// afterReplace runs between a shared file's replace and its read-back; tests
// set it to stand for a writer that races nestbox there.
var afterReplace = func(target string) {}

// lockRetry is how often LockWithin tries a held lock again.
const lockRetry = 10 * time.Millisecond

var (
	// ErrChanged: the original kept changing while it was written; the
	// last attempt may have been written and then replaced, so nestbox's
	// value may or may not be in the file.
	ErrChanged = errors.New("the file kept changing; nestbox's value may not be in it")
	// ErrNotJSON: the file, or the change, does not parse as JSON; nothing
	// was written.
	ErrNotJSON = errors.New("the file does not parse as JSON")
	// ErrLocked: another process holds the lock.
	ErrLocked = errors.New("the lock is held by another process")
)

// noFlush: this is a test binary. Its files need not outlast a power loss, and
// waiting for the disk is most of the time of many tests.
var noFlush = testing.Testing()

// Flushes says whether files, and the database, wait until the disk has what
// was written. Every built program does; only a test binary does not, except
// in the tests that are about it.
func Flushes() bool { return !noFlush }

// Flush waits until the disk has what was written to f, in every built program (Flushes).
func Flush(f interface{ Sync() error }) error {
	if !Flushes() {
		return nil
	}
	return f.Sync()
}

// WriteFile replaces path's content with data in one step and gives it mode.
// Through a symbolic link the file it points to is replaced and the link
// stays.
func WriteFile(path string, data []byte, mode fs.FileMode) error {
	target, err := Resolve(path)
	if err != nil {
		return err
	}
	return replace(target, data, mode)
}

// replace writes data to a temporary file beside target, flushes it, gives it
// mode and renames it over target.
func replace(target string, data []byte, mode fs.FileMode) error {
	tmp, err := writeTemp(target, data, mode)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	syncDir(filepath.Dir(target))
	return nil
}

// writeTemp writes data to a new flushed temporary file in target's folder
// and returns its name.
func writeTemp(target string, data []byte, mode fs.FileMode) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".tmp-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	err = func() error {
		if _, err := f.Write(data); err != nil {
			return err
		}
		if Flushes() {
			if err := f.Sync(); err != nil {
				return err
			}
		}
		return f.Chmod(mode)
	}()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// Resolve follows symbolic links at path to the file they lead to, which may not
// exist yet.
func Resolve(path string) (string, error) {
	for range 40 {
		fi, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return path, nil
		}
		if err != nil {
			return "", err
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			return path, nil
		}
		dest, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(dest) || slices.Contains(strings.Split(dest, "/"), "..") {
			if dest, err = leadsTo(filepath.Dir(path), dest); err != nil {
				return "", fmt.Errorf("the link %s: %w", path, err)
			}
		}
		path = dest
	}
	return "", fmt.Errorf("%s: too many levels of symbolic links", path)
}

// leadsTo is where a link in the folder dir leads whose text is dest: from one
// true folder to the next, since ".." leads up from there. Only the last name is
// not followed. What is not there may still be made, but nothing leads up from
// it.
func leadsTo(dir, dest string) (string, error) {
	at := "/"
	if !filepath.IsAbs(dest) {
		at = dir
	}
	at, err := filepath.EvalSymlinks(at)
	if err != nil {
		return "", err
	}
	names := slices.DeleteFunc(strings.Split(dest, "/"), func(n string) bool { return n == "" || n == "." })
	there := true
	for i, name := range names {
		switch {
		case name == ".." && !there:
			return "", fmt.Errorf("%s: %w", at, fs.ErrNotExist)
		case name == "..":
			at = filepath.Dir(at)
			continue
		}
		at = filepath.Join(at, name)
		if i == len(names)-1 || !there {
			continue
		}
		to, err := filepath.EvalSymlinks(at)
		if there = !errors.Is(err, fs.ErrNotExist); !there {
			continue
		}
		if err != nil {
			return "", err
		}
		at = to
	}
	return at, nil
}

// syncDir flushes a folder after a rename; some file systems refuse it, and
// the rename is done either way.
func syncDir(dir string) {
	if !Flushes() {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// MoveOver moves the file src over path in one step, gives it mode and
// flushes the folder. Through a symbolic link at path the file it points to is
// replaced and the link stays; one on another file system gets a copy, and src
// goes afterwards. Doing it again after an interruption finds src still there
// or already moved.
func MoveOver(src, path string, mode fs.FileMode) error {
	target, err := Resolve(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), layout.DirMode); err != nil {
		return err
	}
	if err := os.Chmod(src, mode); err != nil {
		return err
	}
	err = os.Rename(src, target)
	if errors.Is(err, syscall.EXDEV) {
		err = copyOver(src, target, mode)
	}
	if err != nil {
		return err
	}
	syncDir(filepath.Dir(target))
	return nil
}

// copyOver puts a copy of src at target in one step and removes src.
func copyOver(src, target string, mode fs.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := replace(target, data, mode); err != nil {
		return err
	}
	return os.Remove(src)
}

// SyncDir flushes a folder after a change of its entries.
func SyncDir(dir string) { syncDir(dir) }

// EnsureDir creates path and its parents and gives path itself the data
// location's directory mode. The error of a link to a place that is away says so.
func EnsureDir(path string) error {
	if err := os.MkdirAll(path, layout.DirMode); err != nil {
		return cmp.Or(LeadsNowhere(path), err)
	}
	return os.Chmod(path, layout.DirMode)
}

// LeadsNowhere is an error where path is a link to what is not there, as on a
// volume that is away; else nil.
func LeadsNowhere(path string) error {
	to, err := os.Readlink(path)
	if err != nil {
		return nil
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return fmt.Errorf("%s is a link to %s, which is not there", path, to)
}

// AwayDir names a folder of the data location that keeps nestbox from starting,
// since it is a link to a place that is away; nil where there is none.
func AwayDir(lay layout.Layout) error {
	for _, dir := range lay.Dirs() {
		if err := LeadsNowhere(dir); err != nil {
			return err
		}
	}
	return nil
}

// ReadIfExists reads path; ok is false when it does not exist.
func ReadIfExists(path string) (data []byte, ok bool, err error) {
	data, err = os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// SharedOptions tune a shared-file write. JSON requires the file, when it
// exists, and the changed content to parse as JSON. NewMode is the mode of a
// file the write creates; an existing file keeps its own.
type SharedOptions struct {
	JSON    bool
	NewMode fs.FileMode
}

// UpdateShared changes a file Claude Code also writes. change gets the whole
// current content (exists false for a missing file) and returns the new
// content with only nestbox's value changed; returning the same content
// writes nothing. When the original changed between the read and the
// replace, or the read-back differs, the file is read again and change runs
// again, up to the retry limit; then ErrChanged, and nestbox's value may or
// may not be in the file. A file or change that does not parse as JSON gives ErrNotJSON and
// leaves the file as it is. A change's own error is returned as it is.
//
// Claude Code's own lock on these files is not taken: whether it can be is
// still to be measured on real Claude Code.
func UpdateShared(ctx context.Context, clk clock.Clock, path string, change func(old []byte, exists bool) ([]byte, error), opts SharedOptions) error {
	if opts.NewMode == 0 {
		opts.NewMode = layout.FileMode
	}
	deadline := clk.Now().Add(writeRetryWindow)
	for attempt := 0; ; attempt++ {
		done, err := updateOnce(path, change, opts)
		if err != nil || done {
			return err
		}
		if attempt >= writeRetryCount || !clk.Now().Before(deadline) {
			return logx.Code(fmt.Errorf("%s: %w", path, ErrChanged), "shared_file_changed")
		}
		if err := clock.Sleep(ctx, clk, writeRetryWindow/writeRetryCount); err != nil {
			return err
		}
	}
}

// updateOnce makes one attempt; done is false when the original changed and
// the attempt should be repeated.
func updateOnce(path string, change func([]byte, bool) ([]byte, error), opts SharedOptions) (done bool, err error) {
	target, err := Resolve(path)
	if err != nil {
		return false, err
	}
	old, exists, err := ReadIfExists(target)
	if err != nil {
		return false, err
	}
	notJSON := func() error { return logx.Code(fmt.Errorf("%s: %w", path, ErrNotJSON), "shared_file_not_json") }
	if opts.JSON && exists && !json.Valid(old) {
		return false, notJSON()
	}
	mode := opts.NewMode
	if exists {
		fi, err := os.Stat(target)
		if err != nil {
			return false, err
		}
		mode = fi.Mode().Perm()
	}
	next, err := change(old, exists)
	if err != nil {
		return false, err
	}
	if exists && bytes.Equal(old, next) {
		return true, nil
	}
	if opts.JSON && !json.Valid(next) {
		return false, notJSON()
	}
	tmp, err := writeTemp(target, next, mode)
	if err != nil {
		return false, err
	}
	cur, curExists, err := ReadIfExists(target)
	if err != nil || curExists != exists || !bytes.Equal(cur, old) {
		_ = os.Remove(tmp)
		return false, err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	syncDir(filepath.Dir(target))
	afterReplace(target)
	back, _, err := ReadIfExists(target)
	if err != nil {
		return false, err
	}
	return bytes.Equal(back, next), nil
}

// TryLock takes an operating-system file lock on path (created, with its
// folder, when missing) without waiting, or returns ErrLocked. The lock ends
// with release or with the process.
func TryLock(path string) (release func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), layout.DirMode); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, layout.FileMode)
	if err != nil {
		return nil, err
	}
	return lockOpen(f)
}

// TryLockFolder is TryLock on a folder itself, where a lock's file would be one too many.
func TryLockFolder(dir string) (release func(), err error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	return lockOpen(f)
}

func lockOpen(f *os.File) (release func(), err error) {
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, err
	}
	// A program that is being started at this moment holds the file open too, for
	// as long as it has not begun to run; so closing it alone would let the lock
	// go only then.
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// Locked says whether somebody holds the lock on path, without making its file or
// standing in the way of another who looks.
func Locked(path string) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	for {
		switch err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); {
		case errors.Is(err, syscall.EINTR):
		case errors.Is(err, syscall.EWOULDBLOCK):
			return true, nil
		default:
			_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
			return false, err
		}
	}
}

// LockWithin is TryLock tried again for up to d while the lock is held. A
// lock whose holder was killed stays held a little longer while a process that
// it forked has not yet started its program; waiting a little tells that apart
// from a holder that keeps it.
func LockWithin(ctx context.Context, clk clock.Clock, path string, d time.Duration) (release func(), err error) {
	return within(ctx, clk, d, func() (func(), error) { return TryLock(path) })
}

// LockFolderWithin is LockWithin with TryLockFolder.
func LockFolderWithin(ctx context.Context, clk clock.Clock, dir string, d time.Duration) (release func(), err error) {
	return within(ctx, clk, d, func() (func(), error) { return TryLockFolder(dir) })
}

func within(ctx context.Context, clk clock.Clock, d time.Duration, try func() (func(), error)) (release func(), err error) {
	deadline := clk.Now().Add(d)
	for {
		release, err = try()
		if !errors.Is(err, ErrLocked) || !clk.Now().Before(deadline) {
			return release, err
		}
		if err := clock.Sleep(ctx, clk, lockRetry); err != nil {
			return nil, err
		}
	}
}

// SameFile reports whether a and b are the same file, as hard links are.
func SameFile(a, b string) (bool, error) {
	fa, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	fb, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(fa, fb), nil
}

// Space returns the size and the space available to this user of the
// partition holding path, in bytes.
func Space(path string) (total, free uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	bs := uint64(st.Bsize)
	return st.Blocks * bs, st.Bavail * bs, nil
}
