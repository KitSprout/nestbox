package folders

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func realDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func mkdir(t *testing.T, elem ...string) string {
	t.Helper()
	p := filepath.Join(elem...)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAFolderOutsideARepositoryIsItsOwnTrustKey(t *testing.T) {
	d := mkdir(t, realDir(t), "plain")
	got, err := trustKey(d)
	if err != nil || got != d {
		t.Fatalf("trustKey = %q, %v; want %q", got, err, d)
	}
}

func TestAFolderInsideARepositoryUsesTheRepositoryRoot(t *testing.T) {
	root := mkdir(t, realDir(t), "repo")
	mkdir(t, root, ".git")
	sub := mkdir(t, root, "packages", "web")
	for _, f := range []string{root, sub} {
		got, err := trustKey(f)
		if err != nil || got != root {
			t.Fatalf("trustKey(%s) = %q, %v; want %q", f, got, err, root)
		}
	}
}

func TestALinkedWorktreeUsesTheMainRepositoryRoot(t *testing.T) {
	base := realDir(t)
	main := mkdir(t, base, "main")
	gitdir := mkdir(t, main, ".git", "worktrees", "feature")
	wt := mkdir(t, base, "feature")
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := trustKey(mkdir(t, wt, "src"))
	if err != nil || got != main {
		t.Fatalf("trustKey = %q, %v; want %q", got, err, main)
	}
}

func TestASubmoduleUsesItsOwnRoot(t *testing.T) {
	base := realDir(t)
	sup := mkdir(t, base, "super")
	mkdir(t, sup, ".git", "modules", "lib")
	sm := mkdir(t, sup, "lib")
	if err := os.WriteFile(filepath.Join(sm, ".git"), []byte("gitdir: ../.git/modules/lib\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := trustKey(sm)
	if err != nil || got != sm {
		t.Fatalf("trustKey = %q, %v; want %q", got, err, sm)
	}
}

func TestALinkIsResolvedBeforeTheKeyIsFound(t *testing.T) {
	base := realDir(t)
	real := mkdir(t, base, "real")
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if got, err := trustKey(link); err != nil || got != real {
		t.Fatalf("trustKey = %q, %v; want %q", got, err, real)
	}
}

func TestNoKeyForAPathThatIsMissingOrIsNotAFolder(t *testing.T) {
	base := realDir(t)
	if _, err := trustKey(filepath.Join(base, "none")); err == nil {
		t.Error("a missing path has a key")
	}
	f := filepath.Join(base, "file")
	os.WriteFile(f, nil, 0o644)
	if _, err := trustKey(f); err == nil {
		t.Error("a file has a key")
	}
	if _, err := trustKey("relative/path"); err == nil {
		t.Error("a relative path has a key")
	}
}

func TestThePathIsSpelledWithItsLetterCaseOnDisk(t *testing.T) {
	base := realDir(t)
	d := mkdir(t, base, "MixedCase", "Sub")
	wrong := filepath.Join(base, "mixedcase", "SUB")
	if _, err := os.Stat(wrong); err != nil {
		t.Skip("the file system is case sensitive")
	}
	got, err := realPath(wrong)
	if err != nil || got != d {
		t.Fatalf("realPath = %q, %v; want %q", got, err, d)
	}
	if strings.ToLower(got) == got {
		t.Fatal("the letter case was not restored")
	}
}
