package main

import "testing"

func TestAUseOfGlobIsFound(t *testing.T) {
	for src, want := range map[string]string{
		"import \"path/filepath\"\nvar m, _ = filepath.Glob(p)":     "uses filepath.Glob in line 3",
		"import fp \"path/filepath\"\nvar f = fp.Glob":              "uses filepath.Glob in line 3",
		"import . \"path/filepath\"":                                "has a dot import of path/filepath",
		"import \"path/filepath\"\nvar p = filepath.Join(a, b)":     "",
		"import \"io/fs\"\nvar m, _ = fs.Glob(f, p)":                "",
		"import \"example.com/filepath\"\nvar m = filepath.Glob(p)": "",
	} {
		if got, err := usesGlob("x.go", []byte("package x\n"+src)); got != want || err != nil {
			t.Errorf("%s: %q, %v", src, got, err)
		}
	}
	if _, err := usesGlob("x.go", []byte("package")); err == nil {
		t.Error("a file that does not parse passes")
	}
}
