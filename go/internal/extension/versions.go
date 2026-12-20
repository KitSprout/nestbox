package extension

import (
	"errors"
	"os"
	"path/filepath"

	"nestbox/internal/layout"
)

// Advance makes version, placed beside the one that runs, the extension's
// current one: its data is copied to data.prev first, then the record is
// switched with rec's settings and ticks, then the version before the one
// that ran is removed. One previous version and one data.prev are kept.
func Advance(lay layout.Layout, name string, rec Record, version string) (Record, error) {
	prev := lay.ExtensionDataPrev(name)
	if err := os.RemoveAll(prev); err != nil {
		return rec, err
	}
	data := lay.ExtensionData(name)
	if _, err := os.Stat(data); err == nil {
		if err := os.CopyFS(prev, os.DirFS(data)); err != nil {
			return rec, errors.Join(err, os.RemoveAll(prev))
		}
	}
	older := rec.Previous
	rec.Previous, rec.Version = rec.Version, version
	if err := Save(lay, name, rec); err != nil {
		return rec, err
	}
	if older != "" && older != rec.Version && older != rec.Previous {
		_ = os.RemoveAll(lay.ExtensionVersion(name, older)) // only space is lost if it stays
	}
	return rec, nil
}

// Back makes the previous version and data.prev current again, and the
// current ones previous, with rec's settings and ticks.
func Back(lay layout.Layout, name string, rec Record) (Record, error) {
	data, prev := lay.ExtensionData(name), lay.ExtensionDataPrev(name)
	swap := filepath.Join(lay.Extension(name), "data.swap")
	if err := os.RemoveAll(swap); err != nil {
		return rec, err
	}
	if err := renameIfThere(data, swap); err != nil {
		return rec, err
	}
	if err := renameIfThere(prev, data); err != nil {
		return rec, errors.Join(err, renameIfThere(swap, data))
	}
	if err := renameIfThere(swap, prev); err != nil {
		return rec, err
	}
	rec.Version, rec.Previous = rec.Previous, rec.Version
	if err := Save(lay, name, rec); err != nil { // the data as it was
		return rec, errors.Join(err, renameIfThere(data, swap), renameIfThere(prev, data), renameIfThere(swap, prev))
	}
	return rec, nil
}

func renameIfThere(from, to string) error {
	if err := os.Rename(from, to); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Carry is rec for the manifest m of another version: a setting m no
// longer has is dropped, and so is the tick of a command that is gone or no
// longer an action.
func Carry(rec Record, m *Manifest) Record {
	settings, allowed := map[string]string{}, map[string]Allowed{}
	for _, s := range m.Settings {
		if v, ok := rec.Settings[s.Key]; ok {
			settings[s.Key] = v
		}
	}
	for _, c := range m.Commands {
		if a, ok := rec.Allowed[c.Name]; ok && c.Kind == Action {
			allowed[c.Name] = a
		}
	}
	rec.Settings, rec.Allowed = settings, allowed
	return rec
}
