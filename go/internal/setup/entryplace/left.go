package entryplace

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"

	"nestbox/internal/layout"
)

// RowEntryMade holds, once an uninstall that keeps the data has taken the entry's
// record away, which folder nestbox had made at a place that was given to it (Left).
// Its content does not tell: an empty folder of the user's looks the same.
const RowEntryMade = "entry_made"

// Left is a folder that nestbox made, as the uninstall left it. Changed is when its
// list of files was last changed, in nanoseconds: a folder that was made anew, that
// something was put into or taken out of, or that another install took as its entry,
// which tries to write there, has another time, and is nobody's but the user's.
type Left struct {
	Path    string `json:"path"`
	Real    string `json:"real"` // with every link resolved
	Changed int64  `json:"changed"`
}

// Leave is the record of p for after an uninstall; ok is false where the folder is not
// one that nestbox made at a place given to it, or holds more than nestbox's own.
func Leave(p Place, lay layout.Layout, own func([]byte) bool) (l Left, ok bool) {
	if !p.Created || SamePlace(p.Path, lay.DefaultEntry()) || isLink(p.Path) || !OnlyOwn(p.Path, own) {
		return Left{}, false
	}
	real, changed, ok := folderNow(p.Path)
	return Left{Path: p.Path, Real: real, Changed: changed}, ok
}

// LeftOf reads the value of the record; one that does not read says nothing.
func LeftOf(value string) (l Left, ok bool) {
	err := json.Unmarshal([]byte(value), &l)
	return l, err == nil && filepath.IsAbs(l.Path)
}

// Is says whether the folder at path is the one that was left, as it was left.
func (l Left) Is(path string) bool {
	if l.Path == "" || isLink(path) {
		return false
	}
	real, changed, ok := folderNow(path)
	return ok && real == l.Real && changed == l.Changed
}

// folderNow is where the folder at path is and when its list of files was changed.
func folderNow(path string) (real string, changed int64, ok bool) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", 0, false
	}
	fi, err := os.Stat(real)
	if err != nil || !fi.IsDir() {
		return "", 0, false
	}
	return real, fi.ModTime().UnixNano(), true
}

// isLink says whether path itself is a link, which nestbox makes none of for the entry.
func isLink(path string) bool {
	fi, err := os.Lstat(filepath.Clean(path))
	return err == nil && fi.Mode()&fs.ModeSymlink != 0
}
