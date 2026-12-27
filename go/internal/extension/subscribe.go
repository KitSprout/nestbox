package extension

import (
	"encoding/json"
	"errors"
	"os"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// failure is what is kept of an item an extension could not take.
type failure struct {
	Reason string `json:"reason"`
}

// NoteFailure keeps why an item could not be handed to the extension name,
// which its state then shows; "" takes it back.
func NoteFailure(lay layout.Layout, name, reason string) error {
	if manifest.CheckName(name) != nil {
		return nil
	}
	path := lay.ExtensionFailure(name)
	if reason == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if _, err := os.Stat(lay.ExtensionRecord(name)); err != nil {
		return nil // removed meanwhile
	}
	b, _ := json.Marshal(failure{Reason: reason})
	return fsx.WriteFile(path, append(b, '\n'), layout.FileMode)
}

// Failing are the names of the extensions NoteFailure kept a reason for.
func Failing(lay layout.Layout) []string {
	entries, err := os.ReadDir(lay.Extensions())
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if manifest.CheckName(e.Name()) == nil && lastFailure(lay, e.Name()) != "" {
			out = append(out, e.Name())
		}
	}
	return out
}

// Gone says whether no extension of the name is installed, or one that has
// no messages; one whose record cannot be read is not gone.
func Gone(lay layout.Layout, name string) bool {
	if manifest.CheckName(name) != nil {
		return true
	}
	b, ok, err := fsx.ReadIfExists(lay.ExtensionRecord(name))
	if err != nil {
		return false
	}
	var r Record
	return !ok || json.Unmarshal(b, &r) == nil && r.Messages == nil
}

// lastFailure is what NoteFailure kept; "" when nothing is.
func lastFailure(lay layout.Layout, name string) string {
	b, ok, err := fsx.ReadIfExists(lay.ExtensionFailure(name))
	var f failure
	if !ok || err != nil || json.Unmarshal(b, &f) != nil {
		return ""
	}
	return f.Reason
}
