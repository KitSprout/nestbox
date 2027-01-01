package settings

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"nestbox/internal/schedule"
)

// A formerKey is a key that a form of before wrote in another way than the next
// one: under another name, with other values, or both. One entry of formerKeys
// is all that such a key needs. The settings files, their confirmed copies and
// whatever else keeps the names or the values of settings are converted by it.
type formerKey struct {
	name string
	now  string // its name in the next form; "" where it keeps the one it had
	// value is a value as the next form writes it, false where it stays as it
	// is written, with what of it could not be kept; nil where every value does.
	// folder is the one whose list it is, "" where that says nothing.
	value func(w Former, folder string, raw any) (now any, changed bool, lost []string)
	// within is the text of a value that has comments in it, src, as the next form
	// writes it with them, which without them is now; nil where they are not kept.
	within func(w Former, src, now string) string
	// gone says why the next form has no such key; its line becomes a comment.
	gone string
}

// formerKeys are those keys by the form they are converted from.
var formerKeys = map[int][]formerKey{
	1: {
		{name: "entry.extra_flags", now: "entry.service.extra_flags"},
		{name: "backup.schedule", value: alone(timeOfDay)},
		{name: "log.debug", value: alone(versionsAsOne), within: func(_ Former, src, _ string) string { return versionsAsOneWithin(src) }},
		{name: wasDefaultList, now: "defaults.deliver", value: listNow, within: listWithin},
		{name: wasEntryList, now: "entry.deliver", value: listNow, within: listWithin},
		{name: wasFolderList, now: "folder.deliver", value: listNow, within: listWithin},
		{name: wasAskAfter, gone: "an item with the way ask_first in a list of folder.deliver is asked about as soon as its session is idle"},
		{name: wasClaimWarn, gone: "that a session is at work on a message is no longer counted"},
	},
}

// alone is a value that depends on nothing else.
func alone(value func(raw any) (any, bool)) func(Former, string, any) (any, bool, []string) {
	return func(_ Former, _ string, raw any) (any, bool, []string) {
		v, ok := value(raw)
		return v, ok, nil
	}
}

// timeOfDay writes a time of day as HH:MM. The first form took a sign for one of
// the two digits too: "+3:30" was half past three.
func timeOfDay(raw any) (any, bool) {
	text, _ := raw.(string)
	h, m, ok := strings.Cut(text, ":")
	hour, err1 := strconv.Atoi(h)
	minute, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || len(h) != 2 || len(m) != 2 || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return nil, false
	}
	now := schedule.TimeText(hour*60 + minute)
	return now, now != text
}

// versionsAsOne names the one part of nestbox that keeps the versions, once, where
// a list of its parts has one of those that did so in the first form.
func versionsAsOne(raw any) (any, bool) {
	list, _ := raw.([]any)
	out, changed := []any{}, false
	for _, x := range list {
		if text, _ := x.(string); ofTheVersions(text) {
			x, changed = "versions", true
		}
		if x != "versions" || !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out, changed
}

func ofTheVersions(part string) bool {
	return part == "claudever" || part == "selfupdate" || part == "claudedist"
}

// versionsAsOneWithin does the same in the list as it is written.
func versionsAsOneWithin(src string) string {
	var b strings.Builder
	named := false
	for i := 0; i < len(src); {
		end := i + 1
		switch src[i] {
		case '#':
			end = lineEnd(src, i)
		case '"', '\'':
			to, err := valueEnd(src, i)
			if err != nil {
				return src
			}
			end = to
			text := strings.Trim(src[i:end], string(src[i]))
			if !ofTheVersions(text) && text != "versions" {
				break
			}
			if named {
				if rest := strings.TrimLeft(src[end:], " \t"); strings.HasPrefix(rest, ",") {
					end = len(src) - len(rest) + 1
				}
			} else {
				b.WriteString(`"versions"`)
			}
			named, i = true, end
			continue
		}
		b.WriteString(src[i:end])
		i = end
	}
	return b.String()
}

func (k formerKey) nowNamed() string {
	if k.now != "" {
		return k.now
	}
	return k.name
}

func formerNamed(name string, from int) (formerKey, bool) {
	i := slices.IndexFunc(formerKeys[from], func(k formerKey) bool { return k.name == name })
	if i < 0 {
		return formerKey{}, false
	}
	return formerKeys[from][i], true
}

// NowNamed is the name that the key name of the form from has in the next form.
func NowNamed(name string, from int) string {
	if k, ok := formerNamed(name, from); ok {
		return k.nowNamed()
	}
	return name
}

// NameNow is the name of now of a key that an earlier form named name; false for
// any other name.
func NameNow(name string) (string, bool) {
	now := name
	for form := 1; form < FormatVersion; form++ {
		now = NowNamed(now, form)
	}
	return now, now != name
}

// GoneNow says why there is no key of the name any more that an earlier form had; ""
// for any other name.
func GoneNow(name string) string {
	for form := 1; form < FormatVersion; form++ {
		if k, ok := formerNamed(name, form); ok && k.gone != "" {
			return k.gone
		}
	}
	return ""
}

// Gone says that the next form has no key in the place of the key name of the form from.
func Gone(name string, from int) bool {
	k, ok := formerNamed(name, from)
	return ok && k.gone != ""
}

// GivenTo is the key of the form from whose name in the next form is path in f, or
// a path that it needs: something written there in the form from had no effect. It
// is "" for any other path.
func GivenTo(f File, path string, from int) string {
	at := strings.Split(path, ".")
	for _, k := range formerKeys[from] {
		file, now := PathOf(k.now)
		if to := strings.Split(now, "."); k.now != "" && file == f && (under(at, to) || under(to, at)) {
			return k.name
		}
	}
	return ""
}

// NowWritten is Written on a host of which nothing is known.
func NowWritten(name, text string, from int) string {
	return Former{Form: from}.Written(name, "", text)
}

// Written is text, a value of the key name of w's form, as the next form
// writes it. Text is TOML or, as a person types a value, plain; it stays the one
// or the other, and one that needs no other form stays as it is.
//
// folder is the one whose value it is; what its sessions had of their own goes into a
// list, which Values leaves out.
func (w Former) Written(name, folder, text string) string {
	k, ok := formerNamed(name, w.Form)
	if name == wasEntryList {
		folder = entryFolder
	}
	if !ok || k.value == nil || text == "" {
		return text
	}
	raw, err := parseValue(text)
	typed := err != nil
	if typed {
		raw = text
	}
	v, ok, _ := k.value(w, folder, raw)
	if _, isText := raw.(string); !ok && !isText { // a plain text that TOML reads as a time, say
		typed = true
		v, ok, _ = k.value(w, folder, text)
	}
	if !ok {
		return text
	}
	if plain, isText := v.(string); isText && typed {
		return plain
	}
	out, err := encodeValue(v)
	if err != nil {
		return text
	}
	return out
}

// Lost says what a value of the key name, as Written takes it, had that the next form
// does not.
func (w Former) Lost(name, text string) []string {
	k, ok := formerNamed(name, w.Form)
	raw, err := parseValue(text)
	if !ok || k.value == nil || err != nil {
		return nil
	}
	_, _, lost := k.value(w.Values(), "", raw)
	if list, err := itemList(raw); err == nil && k.within != nil && slices.ContainsFunc(list, func(item any) bool { _, is := ofEvents(item); return is }) {
		lost = append(lost, "the items for events are no part of a list any more")
	}
	return lost
}

// NameAt is the name of the key written at path in f, or in a folder's entry of
// folders.toml; PathOf is where in its file the key of a name is written.
func NameAt(f File, path string) string { return prefixes[f] + path }

func PathOf(name string) (File, string) {
	for _, f := range []File{FoldersFile, RulesFile} {
		if path, ok := strings.CutPrefix(name, prefixes[f]); ok {
			return f, path
		}
	}
	return HostFile, name
}

// prefixes are what the names of a file's keys have and their paths in it lack.
var prefixes = map[File]string{FoldersFile: "folder.", RulesFile: "rules."}

// Note is what a conversion could not keep as it was: what of, and what became
// of it; Bare says that without the value, which can hold a secret. Quiet marks one for
// the record alone.
type Note struct {
	Key, Text, Bare string
	Quiet           bool
}

// convertKeys brings the keys of a settings file to the next form.
// Of each it changes the key and the value where they stand; comments, the order
// and every key it does not know stay.
func (w Former) convertKeys(src string, f File, former []formerKey) (string, []Note) {
	var notes []Note
	for _, k := range former {
		if file, _ := PathOf(k.name); file != f {
			continue
		}
		doc, _ := decodeDoc(src)
		for n := range scopes(doc, f) {
			var more []Note
			src, more = k.convert(w, src, f, n)
			notes = append(notes, more...)
		}
	}
	return src, notes
}

// scopes are the tables that a file's keys are written in: the file itself, or
// each folder's entry.
func scopes(doc map[string]any, f File) []map[string]any {
	if f != FoldersFile {
		return []map[string]any{doc}
	}
	entries, _ := folderList(doc)
	return entries
}

// convert converts the key in the scope n of src. What the file has to hold
// afterwards is worked out from its values; a text that holds anything else is
// not taken.
func (k formerKey) convert(w Former, src string, f File, n int) (string, []Note) {
	want, err := decodeDoc(src)
	if err != nil {
		return src, nil
	}
	m := scopes(want, f)[n]
	_, was := PathOf(k.name)
	_, now := PathOf(k.nowNamed())
	raw, there := lookupPath(m, was)
	if !there {
		return src, nil
	}
	short, _ := m["short"].(string)
	folder := short
	if k.name == wasEntryList {
		folder = entryFolder
	}
	if k.gone != "" {
		text, _ := encodeValue(raw)
		setPath(m, was, nil)
		out := former{src: src, f: f, n: n, folder: short}.takeOut(strings.Split(was, ".")).src
		if got, err := decodeDoc(out); err != nil || !sameValue(withoutEmpty(got), withoutEmpty(want)) {
			return src, nil // a key that this version does not know has no effect
		}
		gone := " is no longer a setting: " + k.gone + "."
		return out, []Note{{Key: k.name, Text: k.name + " (" + text + ")" + gone, Bare: k.name + gone, Quiet: true}}
	}
	text := "" // the value as it is written now, where that changed
	var notes []Note
	if k.value != nil {
		if v, ok, lost := k.value(w, folder, raw); ok {
			if t, err := encodeValue(v); err == nil {
				old, _ := encodeValue(raw)
				raw, text = v, t
				notes = append(k.listNote(folder, old, t), lostNotes(k.nowNamed(), folder, lost)...)
			}
		}
	}
	if now == was && text == "" {
		return src, nil
	}
	setPath(m, was, nil)
	at, had := putPath(m, strings.Split(now, "."), raw)
	x := former{src: src, f: f, n: n, folder: short}
	if k.within != nil {
		x.within = func(src string) string { return k.within(w, src, text) }
	}
	if at != nil {
		// Something without effect stands where the key goes now. Only the key
		// was in force.
		x = x.takeOut(at)
	}
	for out := range x.moved(strings.Split(was, "."), strings.Split(now, "."), raw, text) {
		if got, err := decodeDoc(out); err != nil || !sameValue(withoutEmpty(got), withoutEmpty(want)) {
			continue
		}
		if had == nil || sameValue(had, raw) {
			return out, notes
		}
		old, _ := encodeValue(had)
		name := NameAt(f, strings.Join(at, "."))
		became := fmt.Sprintf(", which had no effect, is taken out of %s: what %s was set to, which was in force, has that name now.", f.Name(), k.name)
		return out, append(notes, Note{Key: k.nowNamed(), Text: name + " = " + old + became, Bare: name + became})
	}
	failed := fmt.Sprintf("%s in %s could not be brought to its present form and does not count any more; set %s again.", k.name, f.Name(), k.nowNamed())
	return src, []Note{{Key: k.name, Text: failed, Bare: failed}}
}

// putPath sets the value at path in m. What stood there, or in the way, goes: at
// is where it was.
func putPath(m map[string]any, path []string, v any) (at []string, had any) {
	last := len(path) - 1
	for i, p := range path[:last] {
		next, ok := m[p].(map[string]any)
		if !ok {
			if x, there := m[p]; there {
				at, had = path[:i+1], x
			}
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
	if x, there := m[path[last]]; there {
		at, had = path, x
	}
	m[path[last]] = v
	return at, had
}

// withoutEmpty is m without its empty tables, which say nothing: one is left
// where the only key of a table went.
func withoutEmpty(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		switch x := v.(type) {
		case map[string]any:
			if x = withoutEmpty(x); len(x) == 0 {
				continue
			}
			v = x
		case []map[string]any:
			all := make([]map[string]any, len(x))
			for i := range x {
				all[i] = withoutEmpty(x[i])
			}
			v = all
		}
		out[k] = v
	}
	return out
}

// former is a file's text whose scope n is converted.
type former struct {
	src    string
	f      File
	n      int
	folder string // the short name of the folder whose entry it is
	within func(string) string
}

// spot is where a key and its value stand: on lines of their own, or in an
// inline table.
type spot struct {
	path, table      []string // the key's, and that of the table it is written in
	item             item     // the lines it stands on
	keyStart, keyEnd int
	valStart, valEnd int
	inline           bool
	sectEnd          int // of a header: where the last key under it ends
}

// look gives the keys of the scope with those in inline tables, a table before
// what is in it, and the headers of its tables.
func (x former) look() (keys, headers []spot) {
	items, err := scan(x.src)
	if err != nil {
		return nil, nil
	}
	lo, hi := 0, len(items)-1
	if x.f == FoldersFile {
		blocks := folderBlocks(x.src, items)
		if x.n >= len(blocks) {
			return nil, nil
		}
		lo, hi = blocks[x.n].header+1, blocks[x.n].lastItem
	}
	for _, sec := range sections(items, lo, hi, x.f == FoldersFile) {
		var table []string
		if sec.headerItem >= 0 {
			h := items[sec.headerItem]
			table = h.parts
			if x.f == FoldersFile {
				table = table[1:]
			}
			end := h.end
			for i := sec.lo; i <= sec.hi; i++ {
				if items[i].kind == itemKeyVal {
					end = items[i].end
				}
			}
			start := h.start + len(h.indent)
			keyStart := start + len(x.src[start:h.end]) - len(strings.TrimLeft(x.src[start:h.end], "["))
			headers = append(headers, spot{path: table, item: h, keyStart: keyStart,
				keyEnd: keyStart + strings.IndexByte(x.src[keyStart:], ']'), sectEnd: end})
		}
		if sec.array {
			continue // its keys are those of an element
		}
		for i := sec.lo; i <= sec.hi; i++ {
			it := items[i]
			if it.kind != itemKeyVal {
				continue
			}
			keyEnd := it.keyStart + len(strings.TrimRight(x.src[it.keyStart:findEquals(x.src, it.keyStart)], " \t"))
			s := spot{path: append(slices.Clone(table), it.parts...), table: table, item: it,
				keyStart: it.keyStart, keyEnd: keyEnd, valStart: it.valStart, valEnd: it.valEnd}
			keys = append(append(keys, s), x.inside(s)...)
		}
	}
	return keys, headers
}

// inside gives the keys of the inline table that is the value at s, and those
// in them.
func (x former) inside(s spot) []spot {
	if s.valStart >= len(x.src) || x.src[s.valStart] != '{' {
		return nil
	}
	var out []spot
	for at := s.valStart + 1; ; {
		at += len(x.src[at:s.valEnd]) - len(strings.TrimLeft(x.src[at:s.valEnd], " \t\r\n,"))
		if x.src[at] == '#' { // over several lines a table can have comments
			at = lineEnd(x.src, at)
			continue
		}
		eq := findEquals(x.src, at)
		if at >= s.valEnd-1 || eq < 0 || eq >= s.valEnd {
			return out
		}
		in := spot{table: s.path, item: s.item, inline: true, keyStart: at, valStart: eq + 1}
		in.path = append(slices.Clone(s.path), keyParts(x.src[at:eq])...)
		in.keyEnd = at + len(strings.TrimRight(x.src[at:eq], " \t"))
		in.valStart += len(x.src[eq+1:s.valEnd]) - len(strings.TrimLeft(x.src[eq+1:s.valEnd], " \t"))
		if strings.IndexByte("\"'[{", x.src[in.valStart]) >= 0 {
			end, err := valueEnd(x.src, in.valStart)
			if err != nil {
				return out
			}
			in.valEnd = end
		} else {
			bare := x.src[in.valStart:s.valEnd]
			in.valEnd = in.valStart + len(strings.TrimRight(bare[:strings.IndexAny(bare, ",}#\r\n")], " \t"))
		}
		out = append(append(out, in), x.inside(in)...)
		at = in.valEnd
	}
}

// under says whether path is p or lies in it.
func under(path, p []string) bool { return len(path) >= len(p) && slices.Equal(path[:len(p)], p) }

func keyText(parts []string) string {
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = encodeKey(p)
	}
	return strings.Join(out, ".")
}

// moved gives the texts the key at was can become, the one that changes least
// first: the key named anew where it stands; its line, comment and all, moved to
// the table it belongs in; its table named anew; and what it was made a comment,
// with the value written where it belongs. text is the value where that is
// written in another way now.
func (x former) moved(was, now []string, v any, text string) func(func(string) bool) {
	return func(yield func(string) bool) {
		all, headers := x.look()
		var keys []spot
		for _, s := range all {
			if slices.Equal(s.path, was) {
				keys = append(keys, s)
			}
		}
		for _, s := range keys {
			// A table that the dotted name would go into is not one that has
			// its own header or braces: TOML has a table defined once, though the
			// library reads such a file.
			defined := slices.ContainsFunc(append(all, headers...), func(o spot) bool {
				return len(o.path) > len(s.table) && len(o.path) < len(now) && under(now, o.path)
			})
			if under(now, s.table) && !defined {
				out, text := x.src, text
				if was := x.src[s.valStart:s.valEnd]; text != "" && x.within != nil && strings.Contains(was, "#") {
					text = x.within(was)
				}
				if text != "" {
					out = out[:s.valStart] + text + out[s.valEnd:]
				}
				if !slices.Equal(was, now) {
					out = out[:s.keyStart] + keyText(now[len(s.table):]) + out[s.keyEnd:]
				}
				if !yield(out) {
					return
				}
			}
		}
		for _, s := range keys {
			val, comment := x.src[s.valStart:s.valEnd], ""
			if text != "" {
				val = text
			}
			if !s.inline {
				comment = strings.TrimRight(x.src[s.valEnd:s.item.end], "\r\n")
			}
			if out, ok := x.without(s).place(now, val, comment); ok && !yield(out) {
				return
			}
		}
		if text == "" {
			out := x.src
			for _, h := range slices.Backward(headers) {
				if under(h.path, was) {
					name := append(slices.Clone(now), h.path[len(was):]...)
					if x.f == FoldersFile {
						name = append([]string{"folder"}, name...)
					}
					out = out[:h.keyStart] + keyText(name) + out[h.keyEnd:]
				}
			}
			if !yield(out) {
				return
			}
		}
		if val, err := encodeValue(v); err == nil {
			if out, ok := x.takeOut(was).place(now, val, ""); ok {
				yield(out)
			}
		}
	}
}

// without is the text without the key and the value at s.
func (x former) without(s spot) former {
	from, to := s.item.start, s.item.end
	if s.inline {
		from, to = s.keyStart, s.valEnd
		if rest := strings.TrimLeft(x.src[to:], " \t"); strings.HasPrefix(rest, ",") {
			to = len(x.src) - len(strings.TrimLeft(rest[1:], " \t"))
		} else if before := strings.TrimRight(x.src[:from], " \t"); strings.HasSuffix(before, ",") {
			from = len(before) - 1
		}
	}
	x.src = x.src[:from] + x.src[to:]
	return x
}

// place writes a value that is not there yet: into the inline table it belongs
// in, or on a line of its own as SetText does.
func (x former) place(path []string, val, comment string) (string, bool) {
	keys, _ := x.look()
	for _, s := range slices.Backward(keys) { // a table stands after the one it is in
		if len(path) > len(s.path) && under(path, s.path) && x.src[s.valStart] == '{' {
			member := keyText(path[len(s.path):]) + " = " + val
			end := strings.TrimRight(x.src[:s.valEnd-1], " \t")
			if !strings.HasSuffix(end, "{") && !strings.HasSuffix(end, ",") {
				end += ","
			}
			lines := x.src[s.valEnd-1 : s.item.end]
			line := strings.TrimRight(lines, "\r\n")
			return end + " " + member + " " + line + comment + lines[len(line):] + x.src[s.item.end:], true
		}
	}
	out, err := setInPlace(x.src, x.f, x.folder, strings.Join(path, "."), val+comment)
	return out, err == nil
}

// takeOut makes a comment of all that is written at path: of its line, and of a
// table's every line. What stands in an inline table with other keys is taken
// out of it.
func (x former) takeOut(path []string) former {
	for {
		keys, _ := x.look()
		i := slices.IndexFunc(keys, func(s spot) bool { return s.inline && under(s.path, path) && !under(s.table, path) })
		if i < 0 {
			break
		}
		x = x.without(keys[i])
	}
	keys, headers := x.look()
	var at [][2]int
	for _, s := range keys {
		if !s.inline && under(s.path, path) && !under(s.table, path) {
			at = append(at, [2]int{s.item.start, s.item.end})
		}
	}
	for _, h := range headers {
		if under(h.path, path) {
			at = append(at, [2]int{h.item.start, h.sectEnd})
		}
	}
	slices.SortFunc(at, func(a, b [2]int) int { return b[0] - a[0] })
	for _, l := range at {
		x.src = x.src[:l[0]] + commentedOut(x.src[l[0]:l[1]]) + x.src[l[1]:]
	}
	return x
}

func commentedOut(lines string) string {
	var b strings.Builder
	for l := range strings.Lines(lines) {
		if strings.TrimSpace(l) != "" && !strings.HasPrefix(strings.TrimSpace(l), "#") {
			b.WriteString("# ")
		}
		b.WriteString(l)
	}
	return b.String()
}
