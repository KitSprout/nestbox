package fsx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTwoPathsOfOneFolderAreTheSameFolder(t *testing.T) {
	t.Parallel()
	top := t.TempDir()
	web, other, link := filepath.Join(top, "Web"), filepath.Join(top, "other"), filepath.Join(top, "link")
	for _, err := range []error{os.Mkdir(web, 0o700), os.Mkdir(other, 0o700), os.Symlink(top, link)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	lower := filepath.Join(top, strings.ToLower("Web"))
	_, err := os.Stat(lower)
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{web, web, true},
		{web + "/", web, true},
		{filepath.Join(link, "Web"), web, true},
		{web, filepath.Join(link, "Web"), true},
		{web, other, false},
		{web, top, false},
		{lower, web, err == nil}, // on a disk that ignores the letter case
		{filepath.Join(top, "none"), filepath.Join(top, "none"), false},
	} {
		if got := SameFolder(c.a, c.b); got != c.want {
			t.Errorf("SameFolder(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
