package fsx

import (
	"os"
	"path/filepath"
	"testing"
)

func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestTheTrustKeyOfAPlainFolderIsTheFolderAndOfAFolderInARepositoryItsRoot(t *testing.T) {
	root := realTemp(t)
	plain := filepath.Join(root, "plain")
	repo := filepath.Join(root, "repo")
	sub := filepath.Join(repo, "a", "b")
	for _, d := range []string{plain, filepath.Join(repo, ".git"), sub} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := TrustKey(plain); err != nil || got != plain {
		t.Fatalf("TrustKey(plain) = %q, %v; want %q", got, err, plain)
	}
	if got, err := TrustKey(sub); err != nil || got != repo {
		t.Fatalf("TrustKey(sub) = %q, %v; want %q", got, err, repo)
	}
	if _, err := TrustKey(filepath.Join(root, "missing")); err == nil {
		t.Fatal("a missing folder has no trust key")
	}
}

// macOS finds a name with an accent in both ways of writing it; the one on the disk
// is given.
func TestAnAccentIsSpelledAsOnTheDisk(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for on, typed := range map[string]string{"cafe\u0301": "caf\u00e9", "th\u00e9": "the\u0301"} {
		dir := filepath.Join(base, on, "Sub")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		other := filepath.Join(base, typed, "sub")
		if _, err := os.Stat(other); err != nil {
			t.Skip("the file system tells the two apart")
		}
		if got, err := RealPath(other); got != dir || err != nil {
			t.Errorf("%q is %q, %v; want %q", other, got, err, dir)
		}
	}
}
