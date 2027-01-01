package coretest

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"nestbox/internal/decl"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/programs"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// rowsIn opens the database of lay, made when it is not there, beside a warden that may
// have it open, and gives fn the extensions' tables.
func rowsIn(lay layout.Layout, fn func(*store.Tx) error) error {
	db, err := store.Open(lay, store.Options{Reader: store.Form, Version: "1.0.0", SettingsMayPrecede: true})
	if err != nil {
		return err
	}
	defer db.Close()
	d := decl.New(tables.Module)
	tables.Declare(d)
	if err := db.Migrate(store.Module{Name: tables.Module, Migrations: d.Migrations()}); err != nil {
		return err
	}
	return db.Tx(context.Background(), fn)
}

// SaveExtension installs the extension name with the record r, or changes it, without
// a command of its own. The manifest it takes up is that of its folder, or, where there
// is none, what r says it takes.
func SaveExtension(lay layout.Layout, name string, r extform.Record) error {
	dir := r.Source.Address
	if r.Source.Kind != extform.FromFolder {
		dir = lay.ExtensionVersion(name, r.Version)
	}
	text, err := os.ReadFile(filepath.Join(dir, manifest.File))
	if m := r.Messages; m != nil && (err != nil || len(m.Subscribe) > 0 || m.Inbox != nil) {
		text = []byte(takenText(m))
	}
	return ChangeExtension(lay, name, func(row *extform.Row) {
		row.Record, row.Manifest = r, string(text)
		row.Revision++
	})
}

// takenText is a manifest by which an extension takes what m says, and sends where it has a
// folder to send to.
func takenText(m *extform.Sending) string {
	list := []map[string]any{}
	for _, t := range m.Subscribe {
		e := map[string]any{"kind": t.Kind}
		for field, v := range map[string][]string{"from": t.From, "label": t.Label, "code": t.Code, "state": t.State, "run": t.Run} {
			if len(v) > 0 {
				e[field] = v
			}
		}
		if t.Timeout > 0 {
			e["timeout"] = t.Timeout.String()
		}
		list = append(list, e)
	}
	messages := map[string]any{"subscribe": list}
	if len(m.Folders) > 0 {
		messages["send"] = "news"
	}
	of := map[string]any{"interface": manifest.Interface, "messages": messages}
	if m.Inbox != nil {
		of["inbox"] = m.Inbox
	}
	b, _ := json.Marshal(of)
	return string(b)
}

// ChangeExtension writes the row of the extension name as change makes it, from an empty
// one where none is installed.
func ChangeExtension(lay layout.Layout, name string, change func(*extform.Row)) error {
	return rowsIn(lay, func(tx *store.Tx) error {
		all, err := tables.Load(tx)
		if err != nil {
			return err
		}
		r := all[name]
		change(&r)
		return tables.Save(tx, name, r)
	})
}

// RemoveExtension takes the row of the extension name away.
func RemoveExtension(lay layout.Layout, name string) error {
	return rowsIn(lay, func(tx *store.Tx) error { return tables.Remove(tx, name) })
}

// ExtensionRow is the row of the extension name; false when none is installed.
func ExtensionRow(lay layout.Layout, name string) (r extform.Row, ok bool) {
	_ = rowsIn(lay, func(tx *store.Tx) error {
		all, err := tables.Load(tx)
		r, ok = all[name]
		return err
	})
	return r, ok
}

// ExtensionNames are the names of the installed extensions.
func ExtensionNames(lay layout.Layout) (names []string) {
	_ = rowsIn(lay, func(tx *store.Tx) error {
		all, err := tables.Load(tx)
		names = slices.Sorted(maps.Keys(all))
		return err
	})
	return names
}

// ErrNotInstalled says no extension has the name.
var ErrNotInstalled = errors.New("no extension has this name")

// OpenExtension is the extension name as the host h finds it; ErrNotInstalled for none.
func OpenExtension(lay layout.Layout, h manifest.Host, name string) (*extform.Installed, error) {
	r, ok := ExtensionRow(lay, name)
	if !ok {
		return nil, ErrNotInstalled
	}
	return disk.Look(lay, h, name, r), nil
}

// SendingOf is what was chosen for the messages of the extension name in lay;
// false when none is installed under the name or it was given no credential.
func SendingOf(lay layout.Layout, name string) (extform.Sending, bool) {
	x, err := OpenExtension(lay, manifest.ThisHost("1.0.0"), name)
	if err != nil {
		return extform.Sending{}, false
	}
	return programs.Sends(x)
}
