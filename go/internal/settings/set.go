package settings

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"nestbox/internal/decl"
)

// Registry is the set of declared keys that the files are read against,
// with the checks that span keys (the start-option blacklist, say).
type Registry struct {
	byPath map[File]map[string]setting
	checks []func(*Set) []Problem
}

// NewRegistry builds a registry from the modules' keys. It refuses a key
// declared twice, a key written inside another key, a key whose name does
// not fit its scope, and a key not made by this package.
func NewRegistry(keys ...decl.Key) (*Registry, error) {
	r := &Registry{byPath: map[File]map[string]setting{}}
	var errs []error
	for _, k := range keys {
		s, ok := k.(setting)
		if !ok {
			errs = append(errs, fmt.Errorf("settings key %s is not declared through the settings package", k.Name()))
			continue
		}
		if err := scopeProblem(s); err != nil {
			errs = append(errs, err)
			continue
		}
		f, p := fileOf(s.Scope()), s.path()
		if p == "schema" && k != decl.Key(schemaKey) {
			errs = append(errs, fmt.Errorf("settings key %s: schema is the format version of every file", k.Name()))
			continue
		}
		if r.byPath[f] == nil {
			r.byPath[f] = map[string]setting{}
		}
		for q, other := range r.byPath[f] {
			if q == p || strings.HasPrefix(q, p+".") || strings.HasPrefix(p, q+".") {
				errs = append(errs, fmt.Errorf("settings keys %s and %s are written in the same place", other.Name(), k.Name()))
			}
		}
		r.byPath[f][p] = s
	}
	return r, errors.Join(errs...)
}

func scopeProblem(k decl.Key) error {
	first, _, dotted := cutFirst(k.Name())
	want := map[decl.Scope]string{decl.Folder: "folder", decl.Rules: "rules", decl.Entry: "entry"}[k.Scope()]
	switch {
	case want != "" && (first != want || !dotted):
		return fmt.Errorf("settings key %s: a %v key is named %s.<key>", k.Name(), k.Scope(), want)
	case want == "" && (first == "folder" || first == "rules" || first == "entry"):
		return fmt.Errorf("settings key %s: a host key cannot start with %s.", k.Name(), first)
	}
	return nil
}

// Check registers a check over a whole set; it runs only on sets whose keys
// are each valid.
func (r *Registry) Check(f func(*Set) []Problem) { r.checks = append(r.checks, f) }

// Set is one reading of the three files.
type Set struct {
	raw     map[File][]byte
	docs    map[File]map[string]any
	folders []folderEntry
	left    map[leftOut]bool // values that count as not set, without their text
}

type folderEntry struct {
	short string
	m     map[string]any
}

// Raw is a file's content as read, byte for byte; nil for a missing file.
func (s *Set) Raw(f File) []byte { return s.raw[f] }

// Folders lists the folders' short names in the file's order.
func (s *Set) Folders() []string {
	out := make([]string, 0, len(s.folders))
	for _, e := range s.folders {
		out = append(out, e.short)
	}
	return out
}

// HasFolder reports whether folders.toml lists short.
func (s *Set) HasFolder(short string) bool { return s.folder(short) != nil }

func (s *Set) folder(short string) map[string]any {
	for _, e := range s.folders {
		if e.short == short {
			return e.m
		}
	}
	return nil
}

// lookup finds the raw value at a dotted path in a file, or in a folder's
// entry of folders.toml; one that was left out is not found.
func (s *Set) lookup(f File, short, path string) (any, bool) {
	m := s.docs[f]
	if f == FoldersFile {
		m = s.folder(short)
	} else {
		short = ""
	}
	if s.left[leftOut{file: f, folder: short, path: path}] {
		return nil, false
	}
	return lookupPath(m, path)
}

func lookupPath(m map[string]any, path string) (any, bool) {
	parts := strings.Split(path, ".")
	for i, p := range parts {
		v, ok := m[p]
		if !ok {
			return nil, false
		}
		if i == len(parts)-1 {
			return v, true
		}
		if m, ok = v.(map[string]any); !ok {
			return nil, false
		}
	}
	return nil, false
}

// Problem is one reason the files cannot be applied. Key is the dotted path
// as written in the file; a folder's keys are folder.<name>.<key>.
type Problem struct {
	File   File
	Key    string
	Reason string
	Newer  bool // the file was written for a newer nestbox

	value leftOut // the refused value of an optional key, for ParseOver
}

func (p Problem) String() string {
	if p.Key == "" {
		return p.File.Name() + ": " + p.Reason
	}
	return p.File.Name() + ": " + p.Key + ": " + p.Reason
}

// Unknown is a key this version does not know; its value is ignored.
type Unknown struct {
	File   File
	Folder string // the folder's short name, for a key of a folders.toml entry
	Path   string
}

func (u Unknown) String() string {
	if u.Folder != "" {
		return u.File.Name() + ": folder " + u.Folder + ": " + u.Path
	}
	return u.File.Name() + ": " + u.Path
}

// ReservedReason is why a key declared for a later feature is refused.
const ReservedReason = "is reserved and cannot be set yet"

// Report is what a reading found besides the values.
type Report struct {
	Problems []Problem // any problem: the files are not applied
	Unknown  []Unknown // ignored keys; never a problem
	Left     []Problem // the values ParseOver left out
}

// Parse reads the three files' contents; a file absent from raw is read as
// empty, so every key takes its default. With any problem the set is nil:
// a malformed file, a value its key refuses, a required key missing, a file
// written for a newer version, or a registered check that fails. Keys this
// version does not know never make a file invalid.
func (r *Registry) Parse(raw map[File][]byte) (*Set, Report) { return r.parse(raw, nil) }

// ParseOver reads raw, the files in force or what a change makes of them,
// where inForce is the content already in force. A value of an optional key
// that inForce holds and this version refuses, as another version of nestbox
// can have written it, does not refuse raw: it counts as not set, the rest
// applies, and the report lists it as left out. Diff still sees it as it is
// written. Everything else is a problem as in Parse, the same key with
// another value it refuses, a folder without a usable name or path and a file
// that does not read among it, and so is a registered check that fails.
func (r *Registry) ParseOver(inForce, raw map[File][]byte) (*Set, Report) {
	_, rep := r.parse(inForce, nil)
	known := map[leftOut]bool{}
	for _, p := range rep.Problems {
		if p.value.path != "" {
			known[p.value] = true
		}
	}
	return r.parse(raw, known)
}

// leftOut names a value of an optional key as a file holds it.
type leftOut struct {
	file               File
	folder, path, text string
}

// parse reads the files; the values in known are left out, not refused.
func (r *Registry) parse(raw map[File][]byte, known map[leftOut]bool) (*Set, Report) {
	s := &Set{raw: map[File][]byte{}, docs: map[File]map[string]any{}}
	var rep Report
	for _, f := range allFiles {
		s.raw[f] = raw[f]
		doc := map[string]any{}
		if _, err := toml.Decode(string(raw[f]), &doc); err != nil {
			rep.Problems = append(rep.Problems, Problem{File: f, Reason: "not valid TOML: " + err.Error()})
			continue
		}
		s.docs[f] = doc
		if p, ok := schemaProblem(f, doc); !ok {
			rep.Problems = append(rep.Problems, p)
			continue
		}
		if f != FoldersFile {
			r.check(f, "", "", doc, &rep)
			continue
		}
		entries, ok := folderList(doc)
		if !ok {
			rep.Problems = append(rep.Problems, Problem{File: f, Key: "folder",
				Reason: "must be [[folder]] entries"})
			continue
		}
		for i, m := range entries {
			short, _ := m["short"].(string)
			if short == "" {
				short = "#" + strconv.Itoa(i+1)
			}
			s.folders = append(s.folders, folderEntry{short, m})
			r.check(f, short, "folder."+short+".", m, &rep)
		}
	}
	rep.Problems = slices.DeleteFunc(rep.Problems, func(p Problem) bool {
		if !known[p.value] {
			return false
		}
		rep.Left = append(rep.Left, p)
		if s.left == nil {
			s.left = map[leftOut]bool{}
		}
		s.left[leftOut{file: p.value.file, folder: p.value.folder, path: p.value.path}] = true
		return true
	})
	if len(rep.Problems) == 0 {
		for _, c := range r.checks {
			rep.Problems = append(rep.Problems, c(s)...)
		}
	}
	if len(rep.Problems) > 0 {
		return nil, rep
	}
	return s, rep
}

// check validates one file's document, or one folder's entry (display is
// the prefix its keys are shown with), and lists its unknown keys.
func (r *Registry) check(f File, short, display string, m map[string]any, rep *Report) {
	r.walk(f, short == "", m, func(path string, k setting, raw any) {
		if k == nil {
			rep.Unknown = append(rep.Unknown, Unknown{File: f, Folder: short, Path: path})
			return
		}
		var value leftOut
		if text, err := encodeValue(raw); err == nil && !k.isRequired() {
			value = leftOut{f, short, path, text}
		}
		if k.Reserved() != "" {
			rep.Problems = append(rep.Problems, Problem{File: f, Key: display + path, Reason: ReservedReason, value: value})
			return
		}
		if k.keptElsewhere() {
			rep.Problems = append(rep.Problems, Problem{File: f, Key: display + path, value: value,
				Reason: "is not kept in this file; take it out, and set it with 'nestbox settings set " + k.Name() + " <value>'"})
			return
		}
		if _, err := k.canonical(raw); err != nil {
			rep.Problems = append(rep.Problems, Problem{File: f, Key: display + path, Reason: err.Error(), value: value})
		}
	})
	for _, p := range slices.Sorted(maps.Keys(r.byPath[f])) {
		if _, ok := lookupPath(m, p); r.byPath[f][p].isRequired() && !ok {
			rep.Problems = append(rep.Problems, Problem{File: f, Key: display + p, Reason: "must be set"})
		}
	}
}

// walk visits every value of a document in path order: a declared key with
// its key, anything else with a nil key. A table that is not a key is
// entered; a list is a value. top is false inside a folder's entry.
func (r *Registry) walk(f File, top bool, m map[string]any, visit func(path string, k setting, raw any)) {
	var rec func(prefix string, m map[string]any)
	rec = func(prefix string, m map[string]any) {
		for _, name := range slices.Sorted(maps.Keys(m)) {
			v := m[name]
			if top && prefix == "" && (name == "schema" || f == FoldersFile && name == "folder") {
				continue
			}
			p := name
			if prefix != "" {
				p = prefix + "." + name
			}
			if k := r.byPath[f][p]; k != nil {
				visit(p, k, v)
			} else if sub, ok := v.(map[string]any); ok {
				rec(p, sub)
			} else {
				visit(p, nil, v)
			}
		}
	}
	rec("", m)
}

func folderList(doc map[string]any) ([]map[string]any, bool) {
	v, ok := doc["folder"]
	if !ok {
		return nil, true
	}
	l, ok := v.([]map[string]any)
	return l, ok
}

func schemaProblem(f File, doc map[string]any) (Problem, bool) {
	raw, ok := doc["schema"]
	if !ok {
		return Problem{}, true // absent: the default, this format
	}
	n, err := schemaKey.decode(raw)
	if err != nil {
		return Problem{File: f, Key: "schema", Reason: err.Error()}, false
	}
	if n > FormatVersion {
		return Problem{File: f, Key: "schema", Newer: true, Reason: fmt.Sprintf(
			"written for a newer nestbox: format version %d, and this version reads up to %d", n, FormatVersion)}, false
	}
	if n < FormatVersion {
		return Problem{File: f, Key: "schema", Reason: fmt.Sprintf(
			"written for an earlier nestbox: format version %d, and this version reads %d", n, FormatVersion)}, false
	}
	return Problem{}, true
}

// NewFile is the content of a new settings file: its format version on the
// first line and one comment. Every key it leaves out takes its default.
func NewFile(f File) []byte {
	what := map[File]string{
		HostFile:    "this host's nestbox settings and the host entry's start options",
		FoldersFile: "the folders nestbox keeps served, one [[folder]] entry each",
		RulesFile:   "the inbox rules",
	}[f]
	return []byte(fmt.Sprintf("schema = %d\n# %s: %s. A key left out takes its default; nestbox settings keys lists them.\n",
		FormatVersion, f.Name(), what))
}

func cutFirst(name string) (first, rest string, ok bool) { return strings.Cut(name, ".") }
