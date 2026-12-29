package disk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/extform"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/switchlog"
)

// lockRetry is how often LockExtension looks whether the lock is free.
const lockRetry = 200 * time.Millisecond

// LockExtension keeps a command of an earlier version, which changed the extension name
// itself, out until release, waiting for one that runs, as long as it takes; waiting
// is called once when it starts to wait. The error is ctx's when it ends
// first.
func LockExtension(ctx context.Context, lay layout.Layout, clk clock.Clock, name string, waiting func()) (release func(), err error) {
	for {
		release, err = fsx.TryLock(lay.ExtensionLock(name))
		if !errors.Is(err, fsx.ErrLocked) {
			return release, err
		}
		if waiting != nil {
			waiting()
			waiting = nil
		}
		if err := clock.Sleep(ctx, clk, lockRetry); err != nil {
			return nil, err
		}
	}
}

// Unswitched says whether what is stored of the extensions may be changed: the error is
// an *UpdatingError while a switch of versions may put the stored data back, or why it
// cannot be told whether one does.
func Unswitched(lay layout.Layout) error {
	j, err := switchlog.Risk(lay.SwitchJournal())
	switch {
	case err != nil:
		return fmt.Errorf("nothing is changed: %w", err)
	case j != nil:
		return &extform.UpdatingError{Journal: j}
	}
	return nil
}

// Data says whether data of an extension of this name is kept, also where a change that
// was cut off set it aside. A folder
// that cannot be read counts as kept, so it is never removed.
func Data(lay layout.Layout, name string) bool {
	return slices.ContainsFunc(dataIn(lay, name), holdsData)
}

// DataAt is where its data is, in words.
func DataAt(lay layout.Layout, name string, shown func(path string) string) string {
	at := []string{}
	for _, p := range dataIn(lay, name) {
		if holdsData(p) {
			at = append(at, shown(p))
		}
	}
	return strings.Join(at, " and ")
}

// dataIn are where data of the extension can be, there or not.
func dataIn(lay layout.Layout, name string) []string {
	f := foldersOf(lay, name)
	return append([]string{f.data, f.swap, dataCopy(lay, name)}, besides(lay, name, asidePrefix)...)
}

func holdsData(path string) bool {
	entries, err := os.ReadDir(path)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	return len(entries) > 0
}

// Remove takes the files of an extension away whose row is gone: its code, its secret
// settings, the copy of its data
// from before its last update (data.prev), its lock and, when there is
// nothing in it, its folder. Its data is kept, and the record of an earlier version goes.
func Remove(lay layout.Layout, name string) error {
	f := foldersOf(lay, name)
	err := errors.Join(os.RemoveAll(f.fresh), os.RemoveAll(f.old), os.RemoveAll(lay.ExtensionSecrets(name)), os.RemoveAll(lay.ExtensionVersion(name, "")),
		os.RemoveAll(lay.ExtensionDataPrev(name)), os.RemoveAll(lay.ExtensionRecord(name)), os.RemoveAll(lay.ExtensionLock(name)))
	if !Data(lay, name) {
		err = errors.Join(err, os.RemoveAll(lay.Extension(name)))
	}
	return err
}

// FormerNames are the names of the extensions that an earlier version installed and
// whose records are still files: what was not converted yet.
func FormerNames(lay layout.Layout) []string {
	entries, _ := os.ReadDir(lay.Extensions())
	var out []string
	for _, e := range entries {
		if manifest.CheckName(e.Name()) != nil {
			continue
		}
		if _, err := os.Stat(lay.ExtensionRecord(e.Name())); err == nil {
			out = append(out, e.Name())
		}
	}
	return out
}
