package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestTheNewestReleaseTagIsTheOneOfTheHighestVersion(t *testing.T) {
	if got := newestTag([]string{"v0.2.4", "v0.10.0", "v0.9.1", "v1.0.0-rc.1", "vnext", "0.99.0"}); got != "v0.10.0" {
		t.Fatalf("%q", got)
	}
	if got := newestTag([]string{"vnext"}); got != "" {
		t.Fatalf("%q", got)
	}
}

func TestATreeIsTakenFromItsCommitWithoutTouchingTheRepository(t *testing.T) {
	repo, out := t.TempDir(), t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, b)
		}
	}
	write := func(s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(repo, "go", "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "go", "sub", "f.txt"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("old")
	git("add", ".")
	git("commit", "-qm", "one")
	git("tag", "v1.0.0")
	write("changed")
	if err := extract(repo, "v1.0.0", out); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, "go", "sub", "f.txt"))
	if err != nil || string(b) != "old" {
		t.Fatalf("%q, %v", b, err)
	}
	if err := extract(repo, "v9.9.9", t.TempDir()); err == nil {
		t.Fatal("a tag that is not there was taken")
	}
}
