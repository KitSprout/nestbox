package program

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Where the file system has no hard links, the program that is kept is copied.
func TestAProgramIsKeptWithoutHardLinksToo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	from, to := filepath.Join(dir, "nestbox"), filepath.Join(dir, "nestbox"+beforeMark+"sw-1")
	if err := os.WriteFile(from, []byte("a program"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := linkOrCopy(from, to, 0o755, func(string, string) error { return errors.New("operation not permitted") }); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(to)
	if b, _ := os.ReadFile(to); err != nil || string(b) != "a program" || fi.Mode().Perm() != 0o755 {
		t.Errorf("kept as %q, %v", b, err)
	}
}
