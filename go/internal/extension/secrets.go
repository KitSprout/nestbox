package extension

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// The secret settings typed for a change lie beside the ones in force until the change
// is applied: in a folder of the change's own, which no setting can have the name of.

const waitingPrefix = ".for-"

func waitingSecrets(lay layout.Layout, name, change string) string {
	return filepath.Join(lay.ExtensionSecrets(name), waitingPrefix+change)
}

// KeepWaiting keeps the secrets values, by the keys of settings that the extension name
// has, for the change of it.
func KeepWaiting(lay layout.Layout, name, change string, values map[string]string) error {
	dir := waitingSecrets(lay, name, change)
	if err := fsx.EnsureDir(dir); err != nil {
		return err
	}
	for key, v := range values {
		if err := fsx.WriteFile(filepath.Join(dir, key), []byte(v), layout.FileMode); err != nil {
			return err
		}
	}
	return nil
}

// NotGiven is the first of keys for which no value waits; "" when all are there.
func NotGiven(lay layout.Layout, name, change string, keys []string) string {
	for _, k := range keys {
		if _, err := os.Stat(filepath.Join(waitingSecrets(lay, name, change), k)); err != nil {
			return k
		}
	}
	return ""
}

// PutInForce puts the secrets of keys that wait for the change in the place of those of
// before. Done again after it was cut off it does the rest.
func PutInForce(lay layout.Layout, name, change string, keys []string) error {
	from := waitingSecrets(lay, name, change)
	for _, k := range keys {
		err := os.Rename(filepath.Join(from, k), filepath.Join(lay.ExtensionSecrets(name), k))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("the secret setting %q cannot be written: %w", k, bare(err))
		}
	}
	return DropWaiting(lay, name, change)
}

// DropWaiting deletes the secrets that wait for the change, with the folder of the
// extension's secrets where nothing else is in it.
func DropWaiting(lay layout.Layout, name, change string) error {
	err := os.RemoveAll(waitingSecrets(lay, name, change))
	_ = os.Remove(lay.ExtensionSecrets(name)) // only an empty one
	return err
}

// DropSecrets deletes the secrets in force of an extension that is not there; those that
// wait for another change stay.
func DropSecrets(lay layout.Layout, name string) error {
	entries, err := os.ReadDir(lay.ExtensionSecrets(name))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var errs []error
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), waitingPrefix) {
			errs = append(errs, os.RemoveAll(filepath.Join(lay.ExtensionSecrets(name), e.Name())))
		}
	}
	_ = os.Remove(lay.ExtensionSecrets(name)) // only an empty one
	return errors.Join(errs...)
}

// Secrets says whether a secret setting of the extension name has a value; its own
// credential, which nobody typed, is none.
func Secrets(lay layout.Layout, name string) bool {
	entries, _ := os.ReadDir(lay.ExtensionSecrets(name))
	return slices.ContainsFunc(entries, func(e os.DirEntry) bool {
		return e.Name() != filepath.Base(credentialFile(lay, name)) && !strings.HasPrefix(e.Name(), waitingPrefix)
	})
}

// WaitingSecrets are the changes, by id, for which secrets wait, each with its extension.
func WaitingSecrets(lay layout.Layout) map[string]string {
	out := map[string]string{}
	root := filepath.Dir(lay.ExtensionSecrets("x"))
	names, _ := os.ReadDir(root)
	for _, n := range names {
		entries, _ := os.ReadDir(filepath.Join(root, n.Name()))
		for _, e := range entries {
			if id, ok := strings.CutPrefix(e.Name(), waitingPrefix); ok {
				out[id] = n.Name()
			}
		}
	}
	return out
}
