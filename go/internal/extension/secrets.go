package extension

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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

// PutInForce puts the secrets that wait for the change in the place of those of before.
// Done again after it was cut off it does the rest.
func PutInForce(lay layout.Layout, name, change string) error {
	from := waitingSecrets(lay, name, change)
	entries, err := os.ReadDir(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.Rename(filepath.Join(from, e.Name()), filepath.Join(lay.ExtensionSecrets(name), e.Name())); err != nil {
			return fmt.Errorf("the secret setting %q cannot be written: %w", e.Name(), bare(err))
		}
	}
	return os.Remove(from)
}

// DropWaiting deletes the secrets that wait for the change, with the folder of the
// extension's secrets where nothing else is in it.
func DropWaiting(lay layout.Layout, name, change string) error {
	err := os.RemoveAll(waitingSecrets(lay, name, change))
	_ = os.Remove(lay.ExtensionSecrets(name)) // only an empty one
	return err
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
