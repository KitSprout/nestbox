package extension

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/fsx"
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

// settle ends what a step left of the versions it replaced, one that was cut off
// too: where the record names the version, the step was done and the folder
// before it goes; else that is put back. The caller holds the extension's own
// lock. An error says where a folder that could not be put back is.
func settle(lay layout.Layout, name string) error {
	entries, err := os.ReadDir(lay.ExtensionVersion(name, ""))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	// Without a record nothing is in use. One that cannot be read says nothing,
	// and then a folder could take the place of the one in use.
	var record Record
	b, rerr := os.ReadFile(lay.ExtensionRecord(name))
	if rerr == nil {
		rerr = json.Unmarshal(b, &record)
	} else if errors.Is(rerr, os.ErrNotExist) {
		rerr = nil
	}
	var errs []error
	for _, e := range entries {
		at := lay.ExtensionVersion(name, e.Name())
		if strings.HasPrefix(e.Name(), unusedPrefix) {
			removeTree(at)
		}
		version, ok := strings.CutPrefix(e.Name(), beforePrefix)
		if !ok {
			continue
		}
		if rerr != nil {
			errs = append(errs, fmt.Errorf("its version %s is kept in %s, since its record cannot be read: %w", version, at, rerr))
			continue
		}
		if version == record.Version {
			removeTree(at)
			continue
		}
		if err := unplace(lay, name, version); err != nil {
			errs = append(errs, fmt.Errorf("its version %s is kept in %s and could not be put back: %w", version, at, err))
		}
	}
	return errors.Join(errs...)
}

// unplace takes the folder of version away and puts the one from before in its
// place, if there is one. The folder is moved first: what a set-up left in it
// may not be deletable, which must not stand in the way of the other.
func unplace(lay layout.Layout, name, version string) error {
	to := lay.ExtensionVersion(name, version)
	aside, err := os.MkdirTemp(filepath.Dir(to), unusedPrefix)
	if err != nil {
		return err
	}
	if err := os.Remove(aside); err != nil { // only its name is wanted
		return err
	}
	if err := renameIfThere(to, aside); err != nil {
		return err
	}
	err = renameIfThere(before(lay, name, version), to)
	removeTree(aside)
	return err
}

// removeTree deletes path with all that it holds, folders that are only for
// reading too. What stays is tried again by the next step.
func removeTree(path string) {
	if os.RemoveAll(path) == nil {
		return
	}
	_ = filepath.WalkDir(path, func(at string, e os.DirEntry, _ error) error {
		if e != nil && e.IsDir() {
			_ = os.Chmod(at, 0o700)
		}
		return nil
	})
	_ = os.RemoveAll(path)
}

// Settle puts back what a step on the extension name that was cut off had
// replaced, unless another is at work on it.
func Settle(lay layout.Layout, name string) error {
	release, err := fsx.TryLock(lay.ExtensionLock(name))
	if errors.Is(err, fsx.ErrLocked) {
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	return settle(lay, name)
}
