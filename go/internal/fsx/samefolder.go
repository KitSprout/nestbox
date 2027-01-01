package fsx

import (
	"path/filepath"
	"runtime"
)

// SameFolder reports whether two paths lead to one existing folder: links followed,
// or on macOS since the system says so, which takes a name in other letter case, or
// with an accent written the other way, for the same.
func SameFolder(a, b string) bool {
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		return false
	}
	if ra == rb {
		return true
	}
	same, err := SameFile(ra, rb)
	return runtime.GOOS == "darwin" && err == nil && same
}
