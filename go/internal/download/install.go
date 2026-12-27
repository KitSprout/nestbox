package claudedist

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// ErrBusy means another install works in the versions folder now; the caller
// tries again later.
var ErrBusy = errors.New("another Claude Code install is under way")

// Installed is a version in place: its executable, as the manifest listed it.
type Installed struct {
	Version string
	Exe     string
	SHA256  string
	Size    int64
}

// lockName is the lock file in the versions folder that keeps installs, in
// this process and others, one at a time.
const lockName = ".lock"

// partialSuffix names a version folder being downloaded.
const partialSuffix = ".partial"

// inProcess keeps this process's installs into one versions folder one at a
// time; the file lock keeps other processes out. Each versions folder has its
// own, so installs into different data locations do not meet.
var inProcess struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func processLock(folder string) *sync.Mutex {
	inProcess.mu.Lock()
	defer inProcess.mu.Unlock()
	if inProcess.locks == nil {
		inProcess.locks = map[string]*sync.Mutex{}
	}
	m := inProcess.locks[folder]
	if m == nil {
		m = &sync.Mutex{}
		inProcess.locks[folder] = m
	}
	return m
}

// Install downloads this platform's executable of a verified manifest to the
// version's place in the versions folder (versions/claude/<version>/claude).
// It downloads into <version>.partial/, hashing as it writes, checks size and
// SHA-256, makes the file executable and renames the folder into place, so
// nothing appears there unless every check passed; a partial folder left by
// an earlier attempt is removed first, one from a failed attempt at once.
// When the version is in place already, its executable is checked instead of
// downloaded again, and it is never replaced. Only one install works in the
// versions folder at a time; another gets ErrBusy.
func (s *Source) Install(ctx context.Context, m Manifest) (Installed, error) {
	return s.InstallThen(ctx, m, nil)
}

// InstallThen is Install that also runs then, when not nil, on the version
// in place before it lets go of the install lock: whoever deletes from the
// versions folder works under that lock, so nothing deletes the version
// before then has recorded it where they look (install's verify and record).
// An error of then is returned; the version stays in place.
func (s *Source) InstallThen(ctx context.Context, m Manifest, then func(Installed) error) (Installed, error) {
	b, err := s.entry(m)
	if err != nil {
		return Installed{}, err
	}
	unlock, err := s.lockWithin(ctx)
	if err != nil {
		return Installed{}, err
	}
	defer unlock()
	exe := s.layout.ClaudeExe(m.Version)
	dir := filepath.Dir(exe)
	inst := Installed{Version: m.Version, Exe: exe, SHA256: b.Checksum, Size: b.Size}
	if _, err := os.Lstat(dir); err == nil {
		if err := Matches(exe, b); err != nil {
			return Installed{}, &localError{fmt.Errorf("%s exists but does not hold the executable of %s: %w", dir, m.Version, err)}
		}
		return inst, runThen(then, inst)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Installed{}, &localError{err}
	}
	partial := dir + partialSuffix
	if err := os.RemoveAll(partial); err != nil {
		return Installed{}, &localError{fmt.Errorf("removing an earlier partial download: %w", err)}
	}
	if err := os.Mkdir(partial, layout.DirMode); err != nil {
		return Installed{}, &localError{err}
	}
	done := false
	defer func() {
		if !done {
			_ = os.RemoveAll(partial)
		}
	}()
	if err := s.download(ctx, m, b, filepath.Join(partial, filepath.Base(exe))); err != nil {
		return Installed{}, err
	}
	if err := os.Rename(partial, dir); err != nil {
		return Installed{}, &localError{err}
	}
	done = true
	syncDir(filepath.Dir(dir))
	s.log.Info("claude.install", "Claude Code version installed", "version", m.Version)
	return inst, runThen(then, inst)
}

func runThen(then func(Installed) error, inst Installed) error {
	if then == nil {
		return nil
	}
	return then(inst)
}

// Download downloads this platform's executable of a verified manifest into
// path, a new file, as Install does (size and SHA-256 checked as it writes,
// made executable), without the install lock and without placing it in the
// versions folder: for the repair of a damaged executable, which downloads
// the same version again into a place of its own and puts it in place
// itself. It returns the manifest's entry. A failed download may leave a
// partial file at path; the caller removes it.
func (s *Source) Download(ctx context.Context, m Manifest, path string) (Binary, error) {
	b, err := s.entry(m)
	if err != nil {
		return Binary{}, err
	}
	if err := s.download(ctx, m, b, path); err != nil {
		return Binary{}, err
	}
	return b, nil
}

// DefaultLockWait is how long an install waits for the install lock: a
// sweep holds it only while it lists and deletes the unused versions.
const DefaultLockWait = 30 * time.Second

// lockPoll is how often a waiting install tries the lock again.
const lockPoll = 50 * time.Millisecond

// lock takes the install lock of the versions folder, or returns ErrBusy.
func (s *Source) lock() (func(), error) {
	return lockVersions(s.layout)
}

// lockWithin is lock tried again for up to the lock wait, on the real clock:
// what it waits for is another goroutine or process. Whoever deletes takes
// the lock without waiting, so it gives way to a download.
func (s *Source) lockWithin(ctx context.Context) (func(), error) {
	rc := clock.Real()
	deadline := rc.Now().Add(s.lockWait)
	for {
		unlock, err := lockVersions(s.layout)
		if !errors.Is(err, ErrBusy) || !rc.Now().Before(deadline) {
			return unlock, err
		}
		if err := clock.Sleep(ctx, rc, lockPoll); err != nil {
			return nil, err
		}
	}
}

// Locked runs f under the install lock of l's versions folder, the lock
// Install and Remove work under, or returns ErrBusy at once while an install
// in this process or another holds it. Whoever deletes from the versions
// folder by other means works under it, so it never deletes a folder an
// install is writing.
func Locked(l layout.Layout, f func() error) error {
	unlock, err := lockVersions(l)
	if err != nil {
		return err
	}
	defer unlock()
	return f()
}

// Lock takes the install lock of l's versions folder, as Locked does, and
// returns its release: for a caller that decides what to delete under the
// lock and deletes it elsewhere (the warden's sweep, in a worker).
func Lock(l layout.Layout) (release func(), err error) { return lockVersions(l) }

func lockVersions(l layout.Layout) (func(), error) {
	mu := processLock(l.ClaudeVersions())
	if !mu.TryLock() {
		return nil, ErrBusy
	}
	release, err := fsx.TryLock(filepath.Join(l.ClaudeVersions(), lockName))
	if err != nil {
		mu.Unlock()
		if errors.Is(err, fsx.ErrLocked) {
			return nil, ErrBusy
		}
		return nil, &localError{err}
	}
	return func() { release(); mu.Unlock() }, nil
}

// Versions lists the versions in the versions folder that hold an
// executable, oldest first by name order of their numbers; partial downloads
// and other entries are left out.
func (s *Source) Versions() ([]string, error) {
	ents, err := os.ReadDir(s.layout.ClaudeVersions())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() || !ValidVersion(e.Name()) {
			continue
		}
		if fi, err := os.Lstat(s.layout.ClaudeExe(e.Name())); err == nil && fi.Mode().IsRegular() {
			out = append(out, e.Name())
		}
	}
	sort.Slice(out, func(i, j int) bool { return versionLess(out[i], out[j]) })
	return out, nil
}

// Remove deletes a version's folder under the install lock. Which versions
// may go is the caller's decision.
func (s *Source) Remove(version string) error {
	if !ValidVersion(version) {
		return fmt.Errorf("%q is not a version", version)
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := os.RemoveAll(filepath.Dir(s.layout.ClaudeExe(version))); err != nil {
		return err
	}
	s.log.Info("claude.remove", "Claude Code version removed", "version", version)
	return nil
}

// download streams the executable into path (a new file) under the
// executable's limits, hashing as it writes, and checks size and SHA-256
// before making the file executable.
func (s *Source) download(ctx context.Context, m Manifest, b Binary, path string) (err error) {
	url := s.base + "/" + m.Version + "/" + s.platform + "/" + b.Name
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// One timer: first the limit until the first byte, then, reset at every
	// read that brings data, the stall limit.
	var mu sync.Mutex
	stalled := false
	timer := s.clk.AfterFunc(downloadFirstByte, func() {
		mu.Lock()
		stalled = true
		mu.Unlock()
		cancel()
	})
	defer timer.Stop()
	wasStalled := func() bool { mu.Lock(); defer mu.Unlock(); return stalled }
	stallErr := func(err error) error {
		// Only a network failure is a stall; a destination that fails after
		// the timer fired is still this host's own.
		if wasStalled() && KindOf(err) == Network {
			return &networkError{fmt.Errorf("GET %s: no data in time, download abandoned", url)}
		}
		return err
	}
	defer func() {
		if err != nil {
			s.log.WarnErr("claude.download", logx.Code(err, "download_"+string(KindOf(err))), "download failed", "version", m.Version)
		}
	}()

	resp, err := s.get(ctx, url)
	if err != nil {
		return stallErr(err)
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 && resp.ContentLength != b.Size {
		return fmt.Errorf("%w: the site announces %d bytes, the manifest %d", ErrIntegrity, resp.ContentLength, b.Size)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return &localError{err}
	}
	defer f.Close()
	h := sha256.New()
	body := io.LimitReader(&progressReader{r: resp.Body, onData: func() { timer.Reset(downloadStall) }}, b.Size+1)
	n, err := io.Copy(io.MultiWriter(destWriter{f}, h), readMarker{body})
	if err != nil {
		return stallErr(err)
	}
	if n != b.Size {
		return fmt.Errorf("%w: received %d bytes or more, the manifest lists %d", ErrIntegrity, n, b.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != b.Checksum {
		return fmt.Errorf("%w: SHA-256 %s, the manifest lists %s", ErrIntegrity, got, b.Checksum)
	}
	if err := f.Chmod(0o755); err != nil {
		return &localError{err}
	}
	if err := f.Sync(); err != nil {
		return &localError{err}
	}
	if err := f.Close(); err != nil {
		return &localError{err}
	}
	return nil
}

// destWriter marks the destination's write errors as this host's.
type destWriter struct{ f *os.File }

func (w destWriter) Write(p []byte) (int, error) {
	n, err := w.f.Write(p)
	if err != nil {
		err = &localError{err}
	}
	return n, err
}

// progressReader calls onData whenever a read brings data.
type progressReader struct {
	r      io.Reader
	onData func()
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.onData()
	}
	return n, err
}

// Matches checks a file against a manifest entry: a regular file of its size
// and SHA-256. The repair uses it to tell whether an executable's content is
// still the one downloaded.
func Matches(path string, b Binary) error {
	sum, size, err := FileSHA256(path)
	if err != nil {
		return err
	}
	if size != b.Size {
		return fmt.Errorf("%w: %s has %d bytes, the manifest lists %d", ErrIntegrity, path, size, b.Size)
	}
	if sum != strings.ToLower(b.Checksum) {
		return fmt.Errorf("%w: %s has SHA-256 %s, the manifest lists %s", ErrIntegrity, path, sum, b.Checksum)
	}
	return nil
}

// FileSHA256 returns the SHA-256 (lowercase hex) and size of the regular file
// at path.
func FileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !st.Mode().IsRegular() {
		return "", 0, fmt.Errorf("%s is not a regular file", path)
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// versionLess orders two valid versions by their numbers.
func versionLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range pa {
		if len(pa[i]) != len(pb[i]) {
			return len(pa[i]) < len(pb[i])
		}
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return false
}

// syncDir flushes a folder entry after a rename; failures are ignored
// because some filesystems refuse to flush folders.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
