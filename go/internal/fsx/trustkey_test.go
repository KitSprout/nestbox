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
