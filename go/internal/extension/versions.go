package extension

import (
	"errors"
	"os"
	"path/filepath"

	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// Advance makes version, placed beside the one that runs, the extension's
// current one: its data is copied beside data.prev first and takes its place
// only once whole, then the record is switched with rec's settings and
// ticks, then the version before the one that ran is removed. One previous
// version and one data.prev are kept; if a step fails, the data.prev there
// was stays. env is the entry of the environment version was prepared with.
func Advance(lay layout.Layout, name string, rec Record, version, env string) (Record, error) {
	prev := lay.ExtensionDataPrev(name)
	fresh, old := prev+".new", prev+".old"
	if err := errors.Join(os.RemoveAll(fresh), os.RemoveAll(old)); err != nil {
		return rec, err
	}
	data := lay.ExtensionData(name)
	if _, err := os.Stat(data); err == nil {
		if err := os.CopyFS(fresh, os.DirFS(data)); err != nil {
			return rec, errors.Join(err, os.RemoveAll(fresh))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return rec, err
	}
	if err := renameIfThere(prev, old); err != nil {
		return rec, errors.Join(err, os.RemoveAll(fresh))
	}
	if err := renameIfThere(fresh, prev); err != nil {
		return rec, errors.Join(err, os.RemoveAll(fresh), renameIfThere(old, prev))
	}
	older := rec.Previous
	next := rec
	next.Previous, next.Version = rec.Version, version
	next.PreviousEnvironment, next.Environment = rec.Environment, env
	if err := Save(lay, name, next); err != nil {
		return rec, errors.Join(err, os.RemoveAll(prev), renameIfThere(old, prev))
	}
	_ = os.RemoveAll(old) // only space is lost if it stays
	if older != "" && older != next.Version && older != next.Previous {
		_ = os.RemoveAll(lay.ExtensionVersion(name, older)) // only space is lost if it stays
	}
	return next, nil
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
	if err := renameIfThere(swap, prev); err != nil { // put both back
		return rec, errors.Join(err, renameIfThere(data, prev), renameIfThere(swap, data))
	}
	rec.Version, rec.Previous = rec.Previous, rec.Version
	rec.Environment, rec.PreviousEnvironment = rec.PreviousEnvironment, rec.Environment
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
// longer has is dropped, and so are the tick of a command that is gone or no
// longer an action and what was chosen for messages or a report m does not
// have.
func Carry(rec Record, m *manifest.Manifest) Record {
	settings, allowed := map[string]string{}, map[string]Allowed{}
	for _, s := range m.Settings {
		if v, ok := rec.Settings[s.Key]; ok {
			settings[s.Key] = v
		}
	}
	for _, c := range m.Commands {
		if a, ok := rec.Allowed[c.Name]; ok && c.Kind == manifest.Action {
			allowed[c.Name] = a
		}
	}
	rec.Settings, rec.Allowed = settings, allowed
	switch {
	case m.Messages == nil:
		rec.Messages = nil
	case rec.Messages != nil:
		s := rec.Messages.Under(m.Messages)
		rec.Messages = &s
	}
	if m.Report == nil {
		rec.Report = nil
	}
	if m.Service == nil {
		rec.ServiceOff = false
	}
	return rec
}
