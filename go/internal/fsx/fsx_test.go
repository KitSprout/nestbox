package fsx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/logx"
)

var t0 = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// leftovers lists the temporary files left in dir.
func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, ".*.tmp-*"))
	return m
}

func TestWriteFileReplacesInOneStepWithTheGivenMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status.json")
	if err := WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(path, 0o644)
	if err := WriteFile(path, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if read(t, path) != "two" || mode(t, path) != 0o600 {
		t.Fatalf("content %q mode %o", read(t, path), mode(t, path))
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Fatalf("temporary files left: %v", l)
	}
}

func TestWriteFileThroughASymlinkRewritesTheTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.toml")
	link := filepath.Join(dir, "host.toml")
	_ = os.WriteFile(target, []byte("old"), 0o600)
	_ = os.Symlink("real.toml", link)
	if err := WriteFile(link, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced by a file")
	}
	if read(t, target) != "new" {
		t.Fatalf("target %q", read(t, target))
	}
}

// A relative link leads on from where its folder really is.
func TestARelativeLinkInAFolderThatIsALink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	real := filepath.Join(dir, "volume", "config")
	target := filepath.Join(dir, "volume", "shared.toml")
	path := filepath.Join(dir, "data", "config", "host.toml")
	if err := errors.Join(os.MkdirAll(real, 0o700), os.Mkdir(filepath.Join(dir, "data"), 0o700), os.WriteFile(target, []byte("old"), 0o600),
		os.Symlink(real, filepath.Dir(path)), os.Symlink("../shared.toml", filepath.Join(real, "host.toml"))); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(path, []byte("new"), 0o600); err != nil || read(t, target) != "new" {
		t.Errorf("written: %v, the file holds %q", err, read(t, target))
	}
	src := filepath.Join(dir, "copy")
	if err := os.WriteFile(src, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MoveOver(src, path, 0o600); err != nil || read(t, target) != "before" {
		t.Errorf("moved: %v, the file holds %q", err, read(t, target))
	}
}

// A ".." in a link leads up from where the folder before it really is, as for
// every other program, and not from where its name stands.
func TestALinkThatLeadsUpAgainIsFollowedAsTheSystemDoes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	put := func(path, text string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	state := filepath.Join(dir, "state")
	put(filepath.Join(dir, "volume", "in", "x"), "")
	put(filepath.Join(dir, "volume", "own.db"), "the real one")
	put(filepath.Join(state, "own.db"), "another")
	if err := os.Symlink(filepath.Join(dir, "volume", "in"), filepath.Join(state, "disk")); err != nil {
		t.Fatal(err)
	}
	for i, to := range []string{"disk/../own.db", "./disk//../own.db", filepath.Join(state, "disk") + "/../own.db", "../volume/own.db"} {
		link := filepath.Join(state, "link"+string(rune('a'+i)))
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
		if got, err := Resolve(link); err != nil || got != filepath.Join(dir, "volume", "own.db") {
			t.Errorf("%s leads to %s, %v", to, got, err)
		}
	}
	// To a file that is not there yet, in a folder that is and in one that is not.
	for to, want := range map[string]string{"disk/../new.db": "volume/new.db", "../away/new.db": "away/new.db", "away/new.db": "state/away/new.db"} {
		link := filepath.Join(state, "new")
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
		if got, err := Resolve(link); err != nil || got != filepath.Join(dir, want) {
			t.Errorf("%s leads to %s, %v", to, got, err)
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
	}
	// Up again from a folder that is not there it leads nowhere.
	if err := os.Symlink("away/../own.db", filepath.Join(state, "nowhere")); err != nil {
		t.Fatal(err)
	}
	if got, err := Resolve(filepath.Join(state, "nowhere")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("through a folder that is not there: %s, %v", got, err)
	}
}

func TestWriteFileFailsWithoutLeavingATemporaryFile(t *testing.T) {
	dir := t.TempDir()
	if err := WriteFile(filepath.Join(dir, "missing", "x"), []byte("x"), 0o600); err == nil {
		t.Fatal("wrote into a missing folder")
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Fatalf("temporary files left: %v", l)
	}
}

func TestEnsureDirAndReadIfExists(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	if err := EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	if mode(t, dir) != 0o700 {
		t.Fatalf("mode %o", mode(t, dir))
	}
	if b, ok, err := ReadIfExists(filepath.Join(dir, "none")); ok || err != nil || b != nil {
		t.Fatalf("missing file: %q %v %v", b, ok, err)
	}
	_ = os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o600)
	if b, ok, err := ReadIfExists(filepath.Join(dir, "f")); !ok || err != nil || string(b) != "x" {
		t.Fatalf("existing file: %q %v %v", b, ok, err)
	}
}

// setKey is a change that sets "key" in a JSON object, keeping the rest of
// the text, as the Claude Code settings writer will.
func setKey(old []byte, exists bool) ([]byte, error) {
	if !exists || strings.TrimSpace(string(old)) == "{}" {
		return []byte(`{"key": 1}`), nil
	}
	return []byte(strings.Replace(string(old), "}", `, "key": 1}`, 1)), nil
}

func update(t *testing.T, path string, change func([]byte, bool) ([]byte, error), opts SharedOptions) error {
	t.Helper()
	return UpdateShared(context.Background(), clocktest.New(t0), path, change, opts)
}

func TestSharedWriteChangesOnlyTheValueAndKeepsPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	_ = os.WriteFile(path, []byte(`{"other": true}`), 0o644)
	if err := update(t, path, setKey, SharedOptions{JSON: true}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); got != `{"other": true, "key": 1}` {
		t.Fatalf("content %q", got)
	}
	if mode(t, path) != 0o644 {
		t.Fatalf("mode %o, want the file's own 0644", mode(t, path))
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Fatalf("temporary files left: %v", l)
	}
}

func TestSharedWriteCreatesAMissingFileWithOnlyTheValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.local.json")
	if err := update(t, path, setKey, SharedOptions{JSON: true, NewMode: 0o600}); err != nil {
		t.Fatal(err)
	}
	if read(t, path) != `{"key": 1}` || mode(t, path) != 0o600 {
		t.Fatalf("content %q mode %o", read(t, path), mode(t, path))
	}
}

func TestSharedWriteRefusesAFileThatIsNotJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	_ = os.WriteFile(path, []byte(`{"broken": `), 0o644)
	err := update(t, path, setKey, SharedOptions{JSON: true})
	if !errors.Is(err, ErrNotJSON) || logx.CodeOf(err) != "shared_file_not_json" {
		t.Fatalf("err %v code %q", err, logx.CodeOf(err))
	}
	if read(t, path) != `{"broken": ` {
		t.Fatal("a file that does not parse was changed")
	}
	bad := func([]byte, bool) ([]byte, error) { return []byte("not json"), nil }
	_ = os.WriteFile(path, []byte(`{}`), 0o644)
	if err := update(t, path, bad, SharedOptions{JSON: true}); !errors.Is(err, ErrNotJSON) {
		t.Fatalf("a change that breaks the JSON: %v", err)
	}
	if read(t, path) != `{}` {
		t.Fatal("a change that breaks the JSON was written")
	}
}

func TestSharedWriteLeavesTheFileWhenTheChangeFailsOrChangesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	_ = os.WriteFile(path, []byte(`{"a": 1}`), 0o644)
	before, _ := os.Stat(path)
	refuse := errors.New("blocked key")
	if err := update(t, path, func([]byte, bool) ([]byte, error) { return nil, refuse }, SharedOptions{}); !errors.Is(err, refuse) {
		t.Fatalf("err %v", err)
	}
	same := func(old []byte, _ bool) ([]byte, error) { return old, nil }
	if err := update(t, path, same, SharedOptions{}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	if !os.SameFile(before, after) {
		t.Fatal("the file was replaced although nothing changed")
	}
}

func TestSharedWriteRetriesWhenTheOriginalChangesMeanwhile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".claude.json")
	_ = os.WriteFile(path, []byte(`{"n": 0}`), 0o600)
	clk := clocktest.New(t0)
	races := 2
	calls := 0
	change := func(old []byte, exists bool) ([]byte, error) {
		calls++
		if races > 0 {
			races--
			// Claude Code writes the file between nestbox's read and its replace.
			_ = os.WriteFile(path, []byte(`{"n": `+string(rune('0'+calls))+`}`), 0o600)
		}
		return setKey(old, exists)
	}
	done := make(chan error, 1)
	go func() { done <- UpdateShared(context.Background(), clk, path, change, SharedOptions{JSON: true}) }()
	for range 2 {
		clk.BlockUntil(1)
		clk.Advance(writeRetryWindow / writeRetryCount)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); got != `{"n": 2, "key": 1}` {
		t.Fatalf("content %q: the value must be applied to the latest original", got)
	}
	if calls != 3 {
		t.Fatalf("change ran %d times, want 3", calls)
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Fatalf("temporary files left: %v", l)
	}
}

func TestSharedWriteGivesUpAfterTheRetries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".claude.json")
	_ = os.WriteFile(path, []byte(`{}`), 0o600)
	clk := clocktest.New(t0)
	n := 0
	change := func(old []byte, exists bool) ([]byte, error) {
		n++
		_ = os.WriteFile(path, []byte(`{"theirs": `+strings.Repeat("1", n)+`}`), 0o600)
		return setKey(old, exists)
	}
	done := make(chan error, 1)
	go func() { done <- UpdateShared(context.Background(), clk, path, change, SharedOptions{JSON: true}) }()
	var err error
	for waiting := true; waiting; {
		select {
		case err = <-done:
			waiting = false
		default:
			if clk.Waiters() > 0 {
				clk.Advance(writeRetryWindow / writeRetryCount)
			}
		}
	}
	if !errors.Is(err, ErrChanged) || logx.CodeOf(err) != "shared_file_changed" {
		t.Fatalf("err %v code %q", err, logx.CodeOf(err))
	}
	if n != writeRetryCount+1 {
		t.Fatalf("%d attempts, want the first and %d retries", n, writeRetryCount)
	}
	if strings.Contains(read(t, path), "key") {
		t.Fatal("nestbox's value was written although every attempt raced")
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Fatalf("temporary files left: %v", l)
	}
}

func TestSharedWriteThroughASymlinkKeepsTheLink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles-claude.json")
	link := filepath.Join(dir, ".claude.json")
	_ = os.WriteFile(target, []byte(`{}`), 0o600)
	_ = os.Symlink(target, link)
	if err := update(t, link, setKey, SharedOptions{JSON: true}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced")
	}
	if read(t, target) != `{"key": 1}` {
		t.Fatalf("target %q", read(t, target))
	}
}

func TestLocks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run", "renew.lock")
	release, err := TryLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TryLock(path); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock: %v, want ErrLocked", err)
	}
	clk := clocktest.New(t0)
	done := make(chan error, 1)
	go func() {
		_, err := LockWithin(context.Background(), clk, path, time.Second)
		done <- err
	}()
	clk.BlockUntil(1)
	clk.Advance(time.Second)
	for {
		select {
		case err := <-done:
			if !errors.Is(err, ErrLocked) {
				t.Fatalf("LockWithin on a held lock: %v", err)
			}
			release()
			r2, err := TryLock(path)
			if err != nil {
				t.Fatalf("after release: %v", err)
			}
			r2()
			return
		default:
			if clk.Waiters() > 0 {
				clk.Advance(lockRetry)
			}
		}
	}
}

func TestHardLinksAndSameFile(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "claude")
	_ = os.WriteFile(exe, []byte("v1"), 0o700)
	link := filepath.Join(dir, "links", "2.1.5")
	_ = os.MkdirAll(filepath.Dir(link), 0o700)
	if err := os.Link(exe, link); err != nil {
		t.Fatal(err)
	}
	if same, err := SameFile(exe, link); err != nil || !same {
		t.Fatalf("SameFile %v %v", same, err)
	}
	other := filepath.Join(dir, "claude2")
	_ = os.WriteFile(other, []byte("v2"), 0o700)
	_ = os.Remove(link)
	if err := os.Link(other, link); err != nil {
		t.Fatal(err)
	}
	if read(t, link) != "v2" {
		t.Fatalf("link %q", read(t, link))
	}
	if same, _ := SameFile(exe, link); same {
		t.Fatal("still the same file after relinking")
	}
}

func TestDiskSpace(t *testing.T) {
	total, free, err := Space(t.TempDir())
	if err != nil || total == 0 || free > total {
		t.Fatalf("Space = %d, %d, %v", total, free, err)
	}
	if _, _, err := Space(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("no error for a missing path")
	}
}

func TestSharedWriteRetriesWhenTheFileChangesRightAfterTheReplace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".claude.json")
	_ = os.WriteFile(path, []byte(`{"n": 0}`), 0o600)
	clk := clocktest.New(t0)
	races := 1
	afterReplace = func(target string) {
		if races > 0 {
			races--
			// Claude Code replaces the file between nestbox's replace and its
			// read-back, so nestbox's value is lost.
			_ = os.WriteFile(target, []byte(`{"n": 1}`), 0o600)
		}
	}
	t.Cleanup(func() { afterReplace = func(string) {} })
	calls := 0
	change := func(old []byte, exists bool) ([]byte, error) { calls++; return setKey(old, exists) }
	done := make(chan error, 1)
	go func() { done <- UpdateShared(context.Background(), clk, path, change, SharedOptions{JSON: true}) }()
	var err error
	for waiting := true; waiting; {
		select {
		case err = <-done:
			waiting = false
		default:
			if clk.Waiters() > 0 {
				clk.Advance(writeRetryWindow / writeRetryCount)
			}
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); got != `{"n": 1, "key": 1}` || calls != 2 {
		t.Fatalf("content %q after %d attempts: the lost value must be written again on the latest original", got, calls)
	}
}

func TestTheGiveUpErrorDoesNotClaimNothingWasWritten(t *testing.T) {
	if msg := ErrChanged.Error(); !strings.Contains(msg, "may not be in it") {
		t.Fatalf("ErrChanged says %q", msg)
	}
}

// This binary does not wait for the disk; with the wait on, as in every built
// program, a file and its folder are written the same.
func TestWritesThatWaitForTheDisk(t *testing.T) {
	if Flushes() {
		t.Fatal("a test binary waits for the disk")
	}
	noFlush = false
	defer func() { noFlush = true }()
	path := filepath.Join(t.TempDir(), "f")
	if err := WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "x" {
		t.Errorf("%q, %v", b, err)
	}
}

// A program started while the lock is held has the lock's file open until it
// runs; the lock goes all the same when it is let go.
func TestALockGoesAlthoughItsFileIsOpenElsewhere(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	release, err := TryLock(path)
	if err != nil {
		t.Fatal(err)
	}
	var fds []int
	for fd := 3; fd < 256; fd++ { // the lock's file, as a fork would hold it
		var a, b syscall.Stat_t
		if syscall.Fstat(fd, &a) == nil && syscall.Stat(path, &b) == nil && a.Ino == b.Ino && a.Dev == b.Dev {
			if d, err := syscall.Dup(fd); err == nil {
				fds = append(fds, d)
				defer syscall.Close(d)
			}
			break
		}
	}
	if len(fds) == 0 {
		t.Fatal("the lock's file is not among the open ones")
	}
	release()
	again, err := TryLock(path)
	if err != nil {
		t.Fatalf("after it was let go: %v", err)
	}
	again()
}

// A file moved to its place has the mode asked for and leaves nothing behind,
// also where it has to be copied, as to another file system.
func TestMoveOverGivesTheModeAndCopiesWhereItCannotMove(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "from"), filepath.Join(dir, "to")
	put := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for what, move := range map[string]func() error{
		"moved":  func() error { return MoveOver(from, to, 0o600) },
		"copied": func() error { return copyOver(from, to, 0o600) },
	} {
		put(from, "new")
		put(to, "old")
		if err := move(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		b, err := os.ReadFile(to)
		fi, _ := os.Stat(to)
		if err != nil || string(b) != "new" || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %q, %v, %v", what, b, fi.Mode(), err)
		}
		if left, _ := os.ReadDir(dir); len(left) != 1 {
			t.Errorf("%s: %d files are left", what, len(left))
		}
	}
}
