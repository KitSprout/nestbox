package disk

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// named says whether a switch or a kept backup set needs the version, or whether that
// cannot be read: the warden's sweep deletes it once nothing does.
func named(lay layout.Layout, name, version string) bool {
	k, err := switchlog.KeptVersions(lay)
	return err != nil || k.Unread != nil || k.Extensions[name][version]
}

func renameIfThere(from, to string) error {
	if err := os.Rename(from, to); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Beside the folders of an extension's versions, each named by its number, a
// step keeps the one whose place it takes, and moves away what it could not
// use.
const (
	beforePrefix = ".before-"
	unusedPrefix = ".unused-"
)

// before is where the folder of version is kept while a step puts another in
// its place.
func before(lay layout.Layout, name, version string) string {
	return lay.ExtensionVersion(name, beforePrefix+version)
}

// SettleVersions ends what a change left of the versions it replaced, one that was cut off
// too: where version is the one in use, the step was done and the folder
// before it goes; else that is put back. unread says why the version in use is not
// known. The caller holds the extension's own
// lock. An error says where a folder that could not be put back is.
func SettleVersions(lay layout.Layout, name, version string) error {
	entries, err := os.ReadDir(lay.ExtensionVersion(name, ""))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var errs []error
	for _, e := range entries {
		at := lay.ExtensionVersion(name, e.Name())
		if strings.HasPrefix(e.Name(), unusedPrefix) {
			removeTree(at)
		}
		of, ok := strings.CutPrefix(e.Name(), beforePrefix)
		if !ok {
			continue
		}
		if of == version {
			removeTree(at)
			continue
		}
		if err := unplace(lay, name, of); err != nil {
			errs = append(errs, fmt.Errorf("its version %s is kept in %s and could not be put back: %w", of, at, err))
		}
	}
	return errors.Join(errs...)
}

// unplace takes the folder of version away and puts the one from before in its
// place, if there is one. The folder is moved first: what a set-up left in it
// may not be deletable, which must not stand in the way of the other.
func unplace(lay layout.Layout, name, version string) error {
	to := lay.ExtensionVersion(name, version)
	aside, err := freeName(filepath.Dir(to), unusedPrefix)
	if err != nil {
		return err
	}
	if err := renameIfThere(to, aside); err != nil {
		return err
	}
	err = renameIfThere(before(lay, name, version), to)
	removeTree(aside)
	return err
}

// deleteAll is a variable for the tests.
var deleteAll = fsx.RemoveTree

// removeTree deletes path with all that it holds. What stays is tried again by the next
// step.
func removeTree(path string) { _ = deleteAll(path) }
