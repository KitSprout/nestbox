package ccsettings

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"sort"
)

// LevelState is what reading one settings file gave.
type LevelState int

const (
	LevelAbsent     LevelState = iota + 1 // the file is not there
	LevelRead                             // read and combined
	LevelUnparsable                       // not a JSON object: named and left out
	LevelUnknown                          // it exists and could not be read
)

// Level is one settings file in the combination.
type Level struct {
	File  File
	State LevelState
	Err   error
}

// Setting is one key path's value and the file it comes from: the highest
// level that sets it.
type Setting struct {
	Path  string // dotted
	Value json.RawMessage
	File  File
}

// Item is one entry of a list key and the file it comes from.
type Item struct {
	Value json.RawMessage
	File  File
}

// List is a list key combined across the levels: every item once, with the
// file of the highest level that gives it, highest level first.
type List struct {
	Path  string
	Items []Item
}

// Rule is one permission rule and the file it comes from.
type Rule struct {
	Text string
	File File
}

// Rules are the combined permission rules, listed by precedence: a deny rule
// of any level wins over an ask rule and an ask rule over an allow rule.
type Rules struct {
	Deny, Ask, Allow []Rule
}

// The sources of the mode a new session starts in.
const (
	ModeFromStart      = "start_mode"        // the folder's start mode
	ModeFromSettings   = "settings"          // permissions.defaultMode of Mode.File
	ModeFromClaudeCode = "claude_default"    // nothing sets one: Claude Code's own
	ModeDefault        = "default"           // the mode Claude Code starts in
	modeAuto           = "auto"              // counts only from the user settings
	modeBypass         = "bypassPermissions" // likewise
)

// Mode is the mode a new session starts in. A session opened from
// the app takes the app's mode, which nothing here shows.
type Mode struct {
	Value  string
	Source string
	File   File // for ModeFromSettings
	// Ignored is a value of auto or bypassPermissions in a file of the
	// folder, which Claude Code does not honour from there: shown, without
	// effect.
	Ignored *IgnoredMode
}

// IgnoredMode is a default mode a folder file sets that has no effect.
type IgnoredMode struct {
	Value string
	File  File
}

// Effective is the settings in effect for one folder: Claude Code's levels
// combined by its documented rules (managed, the service settings file, local,
// shared, user), each value and rule with its file.
type Effective struct {
	Levels   []Level
	Settings []Setting // sorted by path; objects are flattened to their leaves
	Lists    []List    // sorted by path; the permission rules are in Rules
	Rules    Rules
	Mode     Mode
	// InboundIgnored is a crossSessionInbound in a file of the folder that
	// is no stricter than what the higher levels and the user settings give,
	// which Claude Code does not honour from there: shown, without effect.
	InboundIgnored *IgnoredMode

	managedErr error
}

// Setting looks up a key path's value.
func (e Effective) Setting(path string) (Setting, bool) {
	i := sort.Search(len(e.Settings), func(i int) bool { return e.Settings[i].Path >= path })
	if i < len(e.Settings) && e.Settings[i].Path == path {
		return e.Settings[i], true
	}
	return Setting{}, false
}

// List looks up a list key.
func (e Effective) List(path string) ([]Item, bool) {
	for _, l := range e.Lists {
		if l.Path == path {
			return l.Items, true
		}
	}
	return nil, false
}

// ManagedUnknown reports that the managed level could not be read in full, so
// what it sets is not known.
func (e Effective) ManagedUnknown() bool {
	if e.managedErr != nil {
		return true
	}
	for _, l := range e.Levels {
		if l.File.Scope == Managed && l.State == LevelUnknown {
			return true
		}
	}
	return false
}

// CheckedWith is the Claude Code version whose rules the combination follows: the one
// that was current when they were last checked.
const CheckedWith = "2.1.358"

// LeftOut are the files that are there and are not in the combination: one that is no
// JSON object, one that could not be read, and the managed folder that could not be
// listed.
func (e Effective) LeftOut() []File {
	var out []File
	var at *fs.PathError
	if errors.As(e.managedErr, &at) {
		out = append(out, File{Scope: Managed, Path: at.Path})
	}
	for _, l := range e.Levels {
		if l.State == LevelUnparsable || l.State == LevelUnknown {
			out = append(out, l.File)
		}
	}
	return out
}

// UnreadAbove names the level that may override a value coming from level
// s with what cannot be read: the highest level above s that could not be
// read, or managed when the managed folder could not be listed (its
// drop-ins rank above every file). A level of 0 stands for a value no level
// sets, which any unread level may set. False when every level that counts
// was read.
func (e Effective) UnreadAbove(s Scope) (Scope, bool) {
	if e.managedErr != nil {
		return Managed, true
	}
	var top Scope
	for _, l := range e.Levels {
		if l.State == LevelUnknown && (s == 0 || l.File.Scope < s) && (top == 0 || l.File.Scope < top) {
			top = l.File.Scope
		}
	}
	return top, top != 0
}

// ReadAll reads the files of a set, highest level first. A file that cannot
// be read comes back with ReadErr instead of failing the rest.
func ReadAll(set Set) []Content {
	var out []Content
	for _, f := range set.Ordered() {
		c, err := Read(f)
		c.ReadErr = err
		out = append(out, c)
	}
	return out
}

// ReadEffective reads the files of a set now and combines them. startMode is
// the folder's start mode, "" when none is set.
func ReadEffective(set Set, startMode string) Effective {
	return Combine(ReadAll(set), set.ManagedErr, startMode)
}

// Combine combines files given highest level first. managedErr says the
// managed folder could not be listed. A file that is not a JSON object is
// named in Levels and left out.
func Combine(files []Content, managedErr error, startMode string) Effective {
	e := Effective{managedErr: managedErr}
	var read []fileDoc
	for _, c := range files {
		l := Level{File: c.File}
		switch {
		case c.ReadErr != nil:
			l.State, l.Err = LevelUnknown, c.ReadErr
		case !c.Exists:
			l.State = LevelAbsent
		case c.ParseErr != nil:
			l.State, l.Err = LevelUnparsable, c.ParseErr
		default:
			var doc map[string]json.RawMessage
			if err := json.Unmarshal(c.Data, &doc); err != nil || doc == nil {
				l.State, l.Err = LevelUnparsable, errors.New("the file is not a JSON object")
			} else {
				l.State = LevelRead
				read = append(read, fileDoc{c.File, doc})
			}
		}
		e.Levels = append(e.Levels, l)
	}
	settings := map[string]Setting{}
	var inbound []Setting
	lists := map[string]*List{}
	seen := map[string]map[string]bool{}
	rules := map[string]*[]Rule{"deny": &e.Rules.Deny, "ask": &e.Rules.Ask, "allow": &e.Rules.Allow}
	for _, p := range read {
		flatten("", p.doc, func(path string, v json.RawMessage) {
			if kind, ok := cutPermissions(path); ok && rules[kind] != nil {
				var items []string
				if json.Unmarshal(v, &items) == nil {
					for _, it := range items {
						key := kind + "\x00" + it
						if seen["rules"] == nil {
							seen["rules"] = map[string]bool{}
						}
						if !seen["rules"][key] {
							seen["rules"][key] = true
							*rules[kind] = append(*rules[kind], Rule{Text: it, File: p.file})
						}
					}
				}
				return
			}
			if len(v) > 0 && v[0] == '[' {
				var items []json.RawMessage
				if json.Unmarshal(v, &items) != nil {
					return
				}
				l := lists[path]
				if l == nil {
					l = &List{Path: path}
					lists[path] = l
					seen[path] = map[string]bool{}
				}
				for _, it := range items {
					norm := compact(it)
					if !seen[path][norm] {
						seen[path][norm] = true
						l.Items = append(l.Items, Item{Value: it, File: p.file})
					}
				}
				return
			}
			if path == inboundKey {
				inbound = append(inbound, Setting{Path: path, Value: v, File: p.file})
				return
			}
			if _, ok := settings[path]; !ok {
				settings[path] = Setting{Path: path, Value: v, File: p.file}
			}
		})
	}
	if s, ignored, ok := inboundOf(inbound); ok {
		settings[inboundKey], e.InboundIgnored = s, ignored
	} else {
		e.InboundIgnored = ignored
	}
	for _, s := range settings {
		e.Settings = append(e.Settings, s)
	}
	sort.Slice(e.Settings, func(i, j int) bool { return e.Settings[i].Path < e.Settings[j].Path })
	for _, l := range lists {
		e.Lists = append(e.Lists, *l)
	}
	sort.Slice(e.Lists, func(i, j int) bool { return e.Lists[i].Path < e.Lists[j].Path })
	e.Mode = mode(read, startMode)
	return e
}

// fileDoc is a settings file that parsed.
type fileDoc struct {
	file File
	doc  map[string]json.RawMessage
}

// mode finds the mode a new session starts in: the start mode when set;
// else permissions.defaultMode from the highest level, where auto and
// bypassPermissions count only when the level is not a folder's own file;
// else Claude Code's.
func mode(files []fileDoc, startMode string) Mode {
	if startMode != "" {
		return Mode{Value: startMode, Source: ModeFromStart}
	}
	var m Mode
	for _, fd := range files {
		perms := fd.doc["permissions"]
		var p map[string]json.RawMessage
		if json.Unmarshal(perms, &p) != nil {
			continue
		}
		var v string
		if json.Unmarshal(p["defaultMode"], &v) != nil || v == "" {
			continue
		}
		if (v == modeAuto || v == modeBypass) && (fd.file.Scope == Local || fd.file.Scope == Shared) {
			if m.Ignored == nil {
				m.Ignored = &IgnoredMode{Value: v, File: fd.file}
			}
			continue
		}
		m.Value, m.Source, m.File = v, ModeFromSettings, fd.file
		return m
	}
	m.Value, m.Source = ModeDefault, ModeFromClaudeCode
	return m
}

// flatten calls leaf for every value below an object that is not itself an
// object; null counts as not set.
func flatten(prefix string, obj map[string]json.RawMessage, leaf func(path string, v json.RawMessage)) {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := bytes.TrimSpace(obj[k])
		path := Path{k}.String()
		if prefix != "" {
			path = prefix + "." + path
		}
		switch {
		case len(v) == 0 || string(v) == "null":
		case v[0] == '{':
			var sub map[string]json.RawMessage
			if json.Unmarshal(v, &sub) == nil {
				flatten(path, sub, leaf)
			}
		default:
			leaf(path, v)
		}
	}
}

func cutPermissions(path string) (kind string, ok bool) {
	const prefix = "permissions."
	if len(path) > len(prefix) && path[:len(prefix)] == prefix {
		return path[len(prefix):], true
	}
	return "", false
}

func compact(raw json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}
