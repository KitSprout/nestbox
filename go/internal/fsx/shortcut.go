package fsx

import (
	"os"
	"path/filepath"
)

// The states of the shortcut ~/.local/bin/nestbox.
const (
	ShortcutNone    = "none"    // no shortcut path
	ShortcutOurs    = "ours"    // a link to this install's bin/nestbox
	ShortcutMissing = "missing" // nothing there
	ShortcutTaken   = "taken"   // another file or link of that name, left alone
)

// ShortcutState reads what is at shortcut: a link to bin (whether or not its
// target is there now; a relative link is read from the shortcut's folder),
// nothing, or something else, which includes a place that cannot be read.
func ShortcutState(shortcut, bin string) string {
	if shortcut == "" {
		return ShortcutNone
	}
	fi, err := os.Lstat(shortcut)
	if os.IsNotExist(err) {
		return ShortcutMissing
	}
	if err == nil && fi.Mode()&os.ModeSymlink != 0 {
		if dest, err := os.Readlink(shortcut); err == nil {
			if !filepath.IsAbs(dest) {
				dest = filepath.Join(filepath.Dir(shortcut), dest)
			}
			if filepath.Clean(dest) == filepath.Clean(bin) {
				return ShortcutOurs
			}
		}
	}
	return ShortcutTaken
}
