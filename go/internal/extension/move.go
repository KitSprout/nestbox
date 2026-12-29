package extension

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/layout"
)

// An update keeps a copy of the extension's data for the way back, and a way back
// makes that copy the data again. The row of the extension notes such a move while it
// lasts, and whether the version is switched already: by that and by what lies there a
// warden that was ended in the middle of it puts every folder in its place, and none is
// taken for another.

// What the row notes of a move (Row.Moving), before its version is switched.
const (
	MoveUpdate = "update"
	MoveBack   = "back"
)

// Switched is the note of a move whose version is switched.
func Switched(moving string) string { return moving + " switched" }

func dataCopy(lay layout.Layout, name string) string {
	return filepath.Join(lay.Extension(name), "data.copy")
}

// BeginMove does what a move does with the data before the version is switched: for an
// update it is copied, for a way back it is set aside. An extension without data has an
// empty folder from then on.
func BeginMove(lay layout.Layout, name, moving string) error {
	data, to := lay.ExtensionData(name), dataCopy(lay, name)
	if holdsData(to) { // of no move that is known: it may be the only copy
		if _, err := putAside(lay, name, to, asidePrefix); err != nil {
			return err
		}
	} else if err := os.Remove(to); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dropOld(lay, name)
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	if moving == MoveBack {
		return os.Rename(data, to)
	}
	if err := os.Mkdir(to, 0o700); err != nil {
		return err
	}
	return os.CopyFS(to, os.DirFS(data))
}

// EndMove does what is left of a move by its note: once the version is switched the
// data of before becomes the copy that the way back takes; until then the data is as
// it was. It may be cut off and done again. aside is a folder that held no data of
// either version where one of them belongs, and was moved out of the way; "" for none.
func EndMove(lay layout.Layout, name, moving string) (aside string, err error) {
	data, prev, copied := lay.ExtensionData(name), lay.ExtensionDataPrev(name), dataCopy(lay, name)
	kind, switched := strings.CutSuffix(moving, Switched(""))
	if !there(copied) {
		return "", nil // it had not begun, or all is in its place
	}
	// Only what a program wrote that ran on is where data is missing: it is no version's.
	outOfTheWay := func() error {
		if !there(data) || os.Remove(data) == nil {
			return nil
		}
		to, err := putAside(lay, name, data, asidePrefix)
		if err == nil {
			aside = to
		}
		return err
	}
	switch {
	case !switched && kind == MoveUpdate && there(data):
		return "", discard(lay, name, copied)
	case !switched:
		if err := outOfTheWay(); err != nil {
			return aside, err
		}
		return aside, os.Rename(copied, data)
	case kind == MoveBack && there(prev):
		if err := outOfTheWay(); err != nil {
			return aside, err
		}
		if err := os.Rename(prev, data); err != nil {
			return aside, err
		}
	}
	if err := os.MkdirAll(data, 0o700); err != nil { // the version before had none
		return aside, err
	}
	if err := discard(lay, name, prev); err != nil {
		return aside, err
	}
	return aside, os.Rename(copied, prev)
}

// Beside its data an extension's folder can hold data that was put aside, which is
// kept, and what is to be deleted and could not be yet.
const (
	asidePrefix = "data.aside-"
	oldPrefix   = "data.old-"
)

// putAside gives a folder of the extension a free name that begins with prefix.
func putAside(lay layout.Layout, name, path, prefix string) (string, error) {
	to, err := freeName(lay.Extension(name), prefix)
	if err == nil {
		err = os.Rename(path, to)
	}
	return to, err
}

// discard takes a folder of data away and deletes it as far as that goes: a file that
// cannot be deleted, as one that another user wrote, stands in the way of nothing.
func discard(lay layout.Layout, name, path string) error {
	if !there(path) {
		return nil
	}
	_, err := putAside(lay, name, path, oldPrefix)
	dropOld(lay, name)
	return err
}

func dropOld(lay layout.Layout, name string) {
	for _, path := range besides(lay, name, oldPrefix) {
		removeTree(path)
	}
}

// besides are the folders of the extension whose names begin with prefix.
func besides(lay layout.Layout, name, prefix string) []string {
	found, _ := os.ReadDir(lay.Extension(name))
	var out []string
	for _, e := range found {
		if strings.HasPrefix(e.Name(), prefix) {
			out = append(out, filepath.Join(lay.Extension(name), e.Name()))
		}
	}
	return out
}

// freeName is a name in dir that nothing has, beginning with prefix.
func freeName(dir, prefix string) (string, error) {
	path, err := os.MkdirTemp(dir, prefix)
	if err == nil {
		err = os.Remove(path)
	}
	return path, err
}

// DropVersion deletes the code of a version that is neither in use nor kept for the way
// back, but where a backup set names it.
func DropVersion(lay layout.Layout, name, version string) {
	if !named(lay, name, version) {
		removeTree(lay.ExtensionVersion(name, version))
	}
}

// UndoPlace takes back that what the folder copied holds was placed as the code of version
// of the extension name, whose version in use is inUse, "" for none, and puts the code of
// before in its place. It may be cut off and done again: what is still in the folder was
// not placed, and once that is gone nothing is taken back any more.
func UndoPlace(lay layout.Layout, name, version, inUse, copied string) error {
	at := lay.ExtensionVersion(name, version)
	if there(copied) && !there(CopyOf(copied, version).Dir) && there(at) {
		aside, err := freeName(filepath.Dir(at), unusedPrefix)
		if err == nil {
			err = os.Rename(at, aside)
		}
		if err != nil {
			return err
		}
	}
	if DropCopy(copied); there(copied) {
		return fmt.Errorf("%s cannot be deleted", copied)
	}
	err := SettleVersions(lay, name, inUse)
	_ = os.Remove(lay.ExtensionVersion(name, "")) // only empty ones: an extension that was not added leaves nothing
	_ = os.Remove(lay.Extension(name))
	return err
}

// Copies are the folders that hold what was fetched and is not placed.
func Copies(lay layout.Layout) []string {
	found, _ := os.ReadDir(lay.Extensions())
	var out []string
	for _, e := range found {
		if strings.HasPrefix(e.Name(), fetchPrefix) {
			out = append(out, filepath.Join(lay.Extensions(), e.Name()))
		}
	}
	return out
}

// DropCopy deletes one of them.
func DropCopy(path string) {
	if strings.HasPrefix(filepath.Base(path), fetchPrefix) {
		removeTree(path)
	}
}
