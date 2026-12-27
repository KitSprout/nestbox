package extension

import (
	"path/filepath"
	"strings"
)

// FullPath is a path as a person writes it made whole: ~ is the home folder
// and a relative path starts at dir.
func FullPath(p, home, dir string) string {
	switch {
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, p[2:])
	case filepath.IsAbs(p):
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}
