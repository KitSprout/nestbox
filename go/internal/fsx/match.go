package fsx

import (
	"io/fs"
	"os"
	"path/filepath"
)

// Match are the paths below the folder dir, in order, that fit pattern, which is
// written with "/" and has the signs of path.Match. Those signs count in pattern
// alone: dir is taken as it stands, whatever its name holds, which filepath.Glob
// does not do. A pattern with "./", ".." or "//" in it finds nothing. A folder that
// is not there or cannot be read has none; the only error is that of a pattern
// that is none.
func Match(dir, pattern string) ([]string, error) {
	names, err := fs.Glob(os.DirFS(dir), pattern)
	for i, n := range names {
		names[i] = filepath.Join(dir, filepath.FromSlash(n))
	}
	return names, err
}
