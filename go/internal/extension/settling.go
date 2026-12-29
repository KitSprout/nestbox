package extension

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"nestbox/internal/layout"
)

// An earlier version moved the folders of an extension's data by a command that could
// be cut off half way, and settled nothing: its next --back began by deleting a folder
// that can hold the only copy. What it left is noted when its data is converted, stays
// where it is as long as the switch of versions can go back, and is settled then,
// before anything of the extension runs.

// What an update that was cut off had come to (Row.Unsettled).
const (
	LeftBefore   = "before"   // the version in use was not switched yet
	LeftSwitched = "switched" // it was
)

type dataFolders struct{ data, prev, swap, fresh, old string }

func foldersOf(lay layout.Layout, name string) dataFolders {
	prev := lay.ExtensionDataPrev(name)
	return dataFolders{lay.ExtensionData(name), prev, filepath.Join(lay.Extension(name), "data.swap"), prev + ".new", prev + ".old"}
}

// there says whether something stands at path; what cannot be looked at does.
func there(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}

// LeftOf says what a change that was cut off left of the data folders of the extension
// name, whose record an earlier version keeps in a file: LeftBefore, LeftSwitched, or
// "" when all is in its place.
func LeftOf(lay layout.Layout, name string) (string, error) {
	f := foldersOf(lay, name)
	if !there(f.swap) && !there(f.fresh) && !there(f.old) {
		return "", nil
	}
	if !there(f.old) || !there(f.prev) {
		return LeftBefore, nil
	}
	// The record is written after the folder was renamed, which sets its change time.
	var renamed unix.Stat_t
	if err := unix.Stat(f.old, &renamed); err != nil {
		return "", err
	}
	record, err := os.Stat(lay.ExtensionRecord(name))
	if err != nil {
		return "", err
	}
	if sec, nsec := renamed.Ctim.Unix(); record.ModTime().UnixNano() > sec*1e9+nsec {
		return LeftSwitched, nil
	}
	return LeftBefore, nil
}

// SettleData puts the data folders of the extension name in their places, left being
// what LeftOf said. It may be cut off and done again. False: two folders can be its
// data, and nothing was moved or deleted (unsettledText names the folder).
func SettleData(lay layout.Layout, name, left string) (bool, error) {
	f := foldersOf(lay, name)
	if there(f.swap) {
		switch {
		case !there(f.data):
		case !there(f.prev):
			if err := os.Rename(f.data, f.prev); err != nil {
				return false, err
			}
		default:
			return false, nil
		}
		if err := os.Rename(f.swap, f.data); err != nil {
			return false, err
		}
	}
	if there(f.old) {
		if left == LeftSwitched && there(f.prev) {
			removeTree(f.old)
		} else {
			if there(f.prev) { // the copy that was made for the update
				if err := os.Rename(f.prev, f.fresh+".unused"); err != nil {
					return false, err
				}
			}
			if err := os.Rename(f.old, f.prev); err != nil {
				return false, err
			}
		}
	}
	removeTree(f.fresh)
	removeTree(f.fresh + ".unused")
	return true, nil
}

// unsettledText says why an extension whose data folders are not settled is not run; ""
// when they are.
func unsettledText(lay layout.Layout, name string) string {
	f := foldersOf(lay, name)
	if !there(f.swap) && !there(f.fresh) && !there(f.old) {
		return "" // somebody has put them in order
	}
	if there(f.swap) && there(f.data) && there(f.prev) {
		return fmt.Sprintf("an 'extensions update %s --back' that was cut off left data of it in %s; move what you need of it to %s and delete that folder", name, f.swap, f.data)
	}
	return "its data folders, left by a change that was cut off, are not in order yet; nestbox does that by itself once no switch of versions can go back"
}
