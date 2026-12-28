package folders

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// txn is a transaction of the database.
type txn = *store.Tx

// entry is one folder of the list as folders.toml holds it.
type entry struct {
	Short   string
	Path    string
	Enabled bool
	Expires *expiry
}

// entryOf reads a listed folder's entry from the settings in force.
func entryOf(set *settings.Set, short string) entry {
	e := entry{Short: keyShort.For(set, short), Path: keyPath.For(set, short),
		Enabled: keyState.For(set, short) == stateEnabled}
	if x := keyExpires.For(set, short); x.Set {
		v := x.V
		e.Expires = &v
	}
	return e
}

// list reads the folders of the settings in force, in the file's order.
func (m *Module) list() []entry {
	set := m.c.Settings()
	var out []entry
	for _, s := range set.Folders() {
		out = append(out, entryOf(set, s))
	}
	return out
}

// find returns the listed folder with a short name.
func (m *Module) find(short string) (entry, bool) {
	if !m.c.Settings().HasFolder(short) {
		return entry{}, false
	}
	return entryOf(m.c.Settings(), short), true
}

// Paths are the places of the listed folders in a reading of the settings files,
// in the list's order.
func Paths(set *settings.Set) []string {
	var out []string
	for _, short := range set.Folders() {
		if p := keyPath.For(set, short); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// editList lets edit change folders.toml through the core's one write of
// the settings files, which takes the result up as the settings in force and
// counts it as confirmed.
func (m *Module) editList(edit func(src []byte) ([]byte, error)) error {
	_, err := m.c.SettingsFiles().Edit(settings.FoldersFile, edit)
	return err
}

// freshList makes the settings in force what the files hold now, so a step
// that ran before a failure is seen as done.
func (m *Module) freshList() error {
	_, err := m.c.SettingsFiles().Reload()
	return err
}

// expiryText is the TOML text of a folder's expiry.
func expiryText(x expiry) string {
	return fmt.Sprintf("{ at = %s, action = %q }", x.At.Format(time.RFC3339), x.Action)
}

// appendEntry adds a folder's entry to folders.toml unless it is there.
func (m *Module) appendEntry(short, path string, x *expiry) error {
	if err := m.freshList(); err != nil {
		return err
	}
	if m.c.Settings().HasFolder(short) {
		return nil
	}
	return m.editList(func(src []byte) ([]byte, error) {
		fields := []settings.Field{{Path: "short", Text: quote(short)}, {Path: "path", Text: quote(path)}}
		if x != nil {
			fields = append(fields, settings.Field{Path: "expires", Text: expiryText(*x)})
		}
		if _, err := settings.RemoveFolder(src, short); err == nil {
			return src, nil // listed already: a confirmed direct edit wrote the entry
		}
		return settings.AppendFolder(src, fields)
	})
}

// setEntryValue sets one value of a folder's entry; text "" removes it.
func (m *Module) setEntryValue(short, path, text string) error {
	return m.editList(func(src []byte) ([]byte, error) {
		return settings.SetText(src, settings.FoldersFile, short, path, text)
	})
}

// removeEntry takes a folder's entry out of folders.toml, saving it, comments
// included, in config/removed/ so its start options can be read later. A
// folder that is not in the file is already removed.
func (m *Module) removeEntry(short string, now time.Time) error {
	if err := m.freshList(); err != nil {
		return err
	}
	if !m.c.Settings().HasFolder(short) {
		return nil
	}
	var removed []byte
	err := m.editList(func(src []byte) ([]byte, error) {
		out, err := settings.RemoveFolder(src, short)
		if err != nil && strings.Contains(err.Error(), "does not list") {
			return src, nil // not listed here: a confirmed direct edit took it out
		} else if err != nil {
			return nil, err
		}
		if d := difference(src, out); len(d) > 0 {
			removed = d
		}
		return out, nil
	})
	if err != nil {
		return err
	}
	dir := m.c.Layout().Removed()
	if err := fsx.EnsureDir(dir); err != nil {
		return err
	}
	name := fmt.Sprintf("%s-%s.toml", short, now.UTC().Format("20060102T150405Z"))
	body := append([]byte(fmt.Sprintf("# the entry of folder %s as it was when the folder was removed\n", short)), removed...)
	return fsx.WriteFile(filepath.Join(dir, name), body, layout.FileMode)
}

// difference is what a was and b is not, when b is a with one stretch cut
// out.
func difference(a, b []byte) []byte {
	p := 0
	for p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	s := 0
	for s < len(a)-p && s < len(b)-p && a[len(a)-1-s] == b[len(b)-1-s] {
		s++
	}
	return bytes.TrimLeft(a[p:len(a)-s], "\n")
}

func quote(s string) string { return fmt.Sprintf("%q", s) }

func contains(l []string, s string) bool { return slices.Contains(l, s) }

func remove(l []string, s string) []string {
	return slices.DeleteFunc(slices.Clone(l), func(x string) bool { return x == s })
}

// eventOf is the occurrence of a trust key that could not be revoked: a
// matter of the host, since the folder it was for is gone.
func eventOf(folder, key, path string, err error) events.Occurrence {
	o := events.Occurrence{Key: key, Form: formNotChanged, Fields: map[string]string{"key": key, "folder": folder, "path": path}}
	if err != nil {
		o.Fields["error"] = err.Error()
		if strings.Contains(err.Error(), "JSON") {
			o.Form = formNotJSON
		}
	}
	return o
}

// pathExists reports whether a path exists and is a folder.
func pathExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
