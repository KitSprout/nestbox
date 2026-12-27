package fsx

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"testing"
)

func TestTheFolderOfAPatternIsTakenAsItStands(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"plain", "Disk [1]", "what?", "a*b", `back\slash`, "[a", "ab", "a b", "-x", "\u00e9"} {
		root := t.TempDir()
		dir := filepath.Join(root, name)
		var want []string
		for _, f := range []string{"in/a/x.db", "in/b/x.db", "in/b/y.txt"} {
			p := filepath.Join(dir, f)
			if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, nil, 0o600)); err != nil {
				t.Fatal(err)
			}
			if filepath.Ext(p) == ".db" {
				want = append(want, p)
			}
		}
		if got, err := Match(dir, "in/*/*.db"); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	if got, err := Match(t.TempDir(), "../*"); len(got) != 0 || err != nil {
		t.Errorf("above the folder: %q, %v", got, err)
	}
	if got, err := Match(filepath.Join(t.TempDir(), "none"), "*"); len(got) != 0 || err != nil {
		t.Errorf("a folder that is not there: %q, %v", got, err)
	}
	if _, err := Match(t.TempDir(), "["); !errors.Is(err, path.ErrBadPattern) {
		t.Errorf("a pattern that is none: %v", err)
	}
}
