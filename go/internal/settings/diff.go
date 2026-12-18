package settings

import (
	"fmt"
	"maps"
	"slices"

	"nestbox/internal/decl"
)

// Change is one value that differs between two readings of the files.
// Folders are matched by short name, so a folder added or removed shows as
// each of its keys appearing or going. Comments and layout are no change.
type Change struct {
	File   File
	Folder string   // the folder's short name, for a folders.toml entry
	Path   string   // the dotted path in the file, or in the folder's entry
	Key    decl.Key // nil for a key this version does not know
	Old    string   // TOML text; "" when absent
	New    string
}

func (c Change) String() string {
	where := c.File.Name() + ": "
	if c.Folder != "" {
		where += "folder " + c.Folder + ": "
	}
	return fmt.Sprintf("%s%s: %s -> %s", where, c.Path, orAbsent(c.Old), orAbsent(c.New))
}

func orAbsent(s string) string {
	if s == "" {
		return "(absent)"
	}
	return s
}

// NeedsConfirmation reports whether a difference holds a change of a key
// that needs the user's confirmation. Keys this version does not know are
// ignored, so they need none.
func NeedsConfirmation(cs []Change) bool {
	for _, c := range cs {
		if c.Key != nil && c.Key.Confirm() == decl.Confirmed {
			return true
		}
	}
	return false
}

type leaf struct {
	key  setting
	text string
}

// Diff lists every value that differs from old to new, file by file in path
// order, folders in the order they are listed.
func (r *Registry) Diff(old, new *Set) []Change {
	var out []Change
	for _, f := range allFiles {
		if f != FoldersFile {
			out = append(out, r.diffMaps(f, "", r.leaves(f, true, old.docs[f]), r.leaves(f, true, new.docs[f]))...)
			continue
		}
		shorts := old.Folders()
		for _, s := range new.Folders() {
			if !slices.Contains(shorts, s) {
				shorts = append(shorts, s)
			}
		}
		for _, s := range shorts {
			out = append(out, r.diffMaps(f, s, r.leaves(f, false, old.folder(s)), r.leaves(f, false, new.folder(s)))...)
		}
	}
	return out
}

func (r *Registry) leaves(f File, top bool, m map[string]any) map[string]leaf {
	out := map[string]leaf{}
	r.walk(f, top, m, func(path string, k setting, raw any) {
		text, err := encodeValue(raw)
		if err != nil {
			text = fmt.Sprint(raw)
		}
		out[path] = leaf{k, text}
	})
	return out
}

func (r *Registry) diffMaps(f File, short string, a, b map[string]leaf) []Change {
	paths := slices.Sorted(maps.Keys(a))
	for p := range b {
		if _, ok := a[p]; !ok {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	var out []Change
	for _, p := range paths {
		x, y := a[p], b[p]
		if x.text == y.text {
			continue
		}
		k := x.key
		if k == nil {
			k = y.key
		}
		c := Change{File: f, Folder: short, Path: p, Old: x.text, New: y.text}
		if k != nil {
			c.Key = k
		}
		out = append(out, c)
	}
	return out
}
