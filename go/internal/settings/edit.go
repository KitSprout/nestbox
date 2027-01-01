package settings

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// The editor changes only the line of the value a change touches and keeps
// every other byte: a person's comments, layout, keys this version does not
// know, and an unconfirmed edit elsewhere in the file all survive. When a
// folder's value cannot be changed in place (it sits inside an inline table),
// only that folder's entry is rewritten from its parsed content, which loses
// the comments inside that entry.

var errInPlace = errors.New("the value cannot be changed in place")

// asTables says that a list stands in the file as a table of its own for each entry, which
// has no one place to be changed in.
func asTables(path string) error {
	where, key := "above the first table of that file", path
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		where, key = "in the table ["+path[:i]+"] of that file", path[i+1:]
	}
	return fmt.Errorf("its entries stand there as [[%s]]; write the list as %s = [{...}, {...}] %s, then try again", path, key, where)
}

// Field is one value of a new folder entry: its path in the entry and its
// TOML text.
type Field struct {
	Path string
	Text string
}

// SetText sets the value at path to the TOML value text, or removes the
// value when text is "". path is the dotted path inside the file (rules
// keys without their rules. prefix) or, with folder set, inside that
// folder's entry of folders.toml (folder keys without their folder. prefix).
// The result is checked to parse and to hold the value.
func SetText(src []byte, f File, folder, path, text string) ([]byte, error) {
	var raw any
	if text != "" {
		var err error
		if raw, err = parseValue(text); err != nil {
			return nil, fmt.Errorf("%s: %q is not a TOML value", path, text)
		}
	}
	if _, err := decodeDoc(string(src)); err != nil {
		return nil, fmt.Errorf("%s does not parse: %w", f.Name(), err)
	}
	s := string(src)
	out, err := setInPlace(s, f, folder, path, text)
	if err == nil && holds(out, f, folder, path, raw) {
		return []byte(out), nil
	}
	if f != FoldersFile || errors.Is(err, errNoFolder) {
		if err == nil {
			err = errInPlace
		}
		return nil, fmt.Errorf("cannot set %s in %s: %w", path, f.Name(), err)
	}
	return rewriteFolder(s, folder, path, raw)
}

var errNoFolder = errors.New("no such folder")

// section is a stretch of items under one table header, with the header's
// path relative to the edited scope.
type section struct {
	header     string // "" for the scope's root
	headerItem int    // index of the header item; -1 for the root
	lo, hi     int    // the items under it
	array      bool   // a [[...]] header, whose keys belong to an element
}

func setInPlace(s string, f File, folder, path, text string) (string, error) {
	items, err := scan(s)
	if err != nil {
		return "", err
	}
	lo, hi, end := 0, len(items)-1, len(s)
	if f == FoldersFile {
		b, ok := findBlock(s, items, folder)
		if !ok {
			return "", errNoFolder
		}
		lo, hi, end = b.header+1, b.lastItem, b.end
	}
	secs := sections(items, lo, hi, f == FoldersFile)
	for _, sec := range secs {
		if sec.header == path && sec.array {
			return "", asTables(path)
		}
		if sec.header == path || strings.HasPrefix(sec.header, path+".") {
			return "", errInPlace
		}
		for k := sec.lo; k <= sec.hi; k++ {
			it := items[k]
			if it.kind != itemKeyVal || sec.array {
				continue
			}
			full := join(sec.header, it.key)
			switch {
			case full == path:
				if text == "" {
					return s[:it.start] + s[it.end:], nil
				}
				return s[:it.valStart] + text + s[it.valEnd:], nil
			case strings.HasPrefix(full, path+"."), strings.HasPrefix(path, full+"."):
				return "", errInPlace
			}
		}
	}
	if text == "" {
		return s, nil
	}
	// Insert under the longest table header the path lies in.
	var best *section
	for i := range secs {
		sec := &secs[i]
		if !sec.array && (sec.header == "" || strings.HasPrefix(path, sec.header+".")) &&
			(best == nil || len(sec.header) > len(best.header)) {
			best = sec
		}
	}
	rest := strings.TrimPrefix(path, best.header+".")
	if best.header == "" && strings.Contains(path, ".") {
		parent, last := path[:strings.LastIndexByte(path, '.')], path[strings.LastIndexByte(path, '.')+1:]
		if f == FoldersFile {
			return s[:end] + fmt.Sprintf("\n  [folder.%s]\n  %s = %s\n", encodePath(parent), encodeKey(last), text) + s[end:], nil
		}
		out := s
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		return out + fmt.Sprintf("\n[%s]\n%s = %s\n", encodePath(parent), encodeKey(last), text), nil
	}
	pos, indent := -1, ""
	for k := best.lo; k <= best.hi; k++ {
		if items[k].kind == itemKeyVal {
			pos, indent = items[k].end, items[k].indent
		}
	}
	if pos < 0 {
		switch {
		case best.headerItem >= 0:
			pos, indent = items[best.headerItem].end, items[best.headerItem].indent
		case f == FoldersFile:
			pos = items[lo-1].end // right after the [[folder]] line
		case best.hi+1 < len(items):
			pos = items[best.hi+1].start // before the first table
		default:
			pos = end
		}
	}
	line := indent + encodePath(rest) + " = " + text + "\n"
	if pos > 0 && s[pos-1] != '\n' {
		line = "\n" + line
	}
	return s[:pos] + line + s[pos:], nil
}

// sections splits items[lo..hi] at table headers. Inside a folder's entry the
// headers [folder.x] are the entry's table x.
func sections(items []item, lo, hi int, inFolder bool) []section {
	secs := []section{{headerItem: -1, lo: lo, hi: hi}}
	for k := lo; k <= hi; k++ {
		it := items[k]
		if it.kind != itemTable && it.kind != itemArrayTable {
			continue
		}
		secs[len(secs)-1].hi = k - 1
		h := it.header
		if inFolder {
			h = strings.TrimPrefix(h, "folder.")
		}
		secs = append(secs, section{header: h, headerItem: k, lo: k + 1, hi: hi, array: it.kind == itemArrayTable})
	}
	return secs
}

// holds reports whether src parses and has raw at path (absent for nil).
func holds(src string, f File, folder, path string, raw any) bool {
	doc, err := decodeDoc(src)
	if err != nil {
		return false
	}
	m := doc
	if f == FoldersFile {
		m = nil
		entries, _ := folderList(doc)
		for _, e := range entries {
			if e["short"] == folder {
				m = e
			}
		}
	}
	got, ok := lookupPath(m, path)
	if raw == nil {
		return !ok
	}
	return ok && sameValue(got, raw)
}

func sameValue(a, b any) bool {
	x, err1 := encodeValue(a)
	y, err2 := encodeValue(b)
	return err1 == nil && err2 == nil && x == y
}

func decodeDoc(src string) (map[string]any, error) {
	doc := map[string]any{}
	_, err := toml.Decode(src, &doc)
	return doc, err
}

// rewriteFolder writes a folder's entry again from its parsed content with
// the change made: keys in their old order, tables written as before
// (a [folder.x] table stays one, an inline table stays inline), a new table
// as a [folder.x] table.
func rewriteFolder(s, folder, path string, raw any) ([]byte, error) {
	items, err := scan(s)
	if err != nil {
		return nil, err
	}
	b, ok := findBlock(s, items, folder)
	if !ok {
		return nil, errNoFolder
	}
	hstart := items[b.header].start
	doc, err := decodeDoc(s[hstart:b.end])
	if err != nil {
		return nil, fmt.Errorf("folder %s's entry does not parse: %w", folder, err)
	}
	entries, _ := folderList(doc)
	if len(entries) != 1 {
		return nil, fmt.Errorf("folder %s's entry is not one entry", folder)
	}
	m := entries[0]
	var order []string
	tables := map[string]bool{}
	for _, sec := range sections(items, b.header+1, b.lastItem, true) {
		if sec.header != "" {
			first, _, _ := strings.Cut(sec.header, ".")
			tables[first] = true
			order = appendNew(order, first)
			continue
		}
		for k := sec.lo; k <= sec.hi; k++ {
			if items[k].kind == itemKeyVal {
				first, _, _ := strings.Cut(items[k].key, ".")
				order = appendNew(order, first)
			}
		}
	}
	first, _, nested := strings.Cut(path, ".")
	if _, had := m[first]; !had && nested {
		tables[first] = true
	}
	setPath(m, path, raw)
	for _, k := range slices.Sorted(maps.Keys(m)) {
		order = appendNew(order, k)
	}
	block, err := encodeBlock(m, order, tables)
	if err != nil {
		return nil, err
	}
	out := s[:hstart] + block + s[b.end:]
	if !holds(out, FoldersFile, folder, path, raw) {
		return nil, fmt.Errorf("cannot set %s of folder %s", path, folder)
	}
	return []byte(out), nil
}

func appendNew(l []string, s string) []string {
	if slices.Contains(l, s) {
		return l
	}
	return append(l, s)
}

func setPath(m map[string]any, dotted string, v any) {
	parts := strings.Split(dotted, ".")
	cur := m
	for _, p := range parts[:len(parts)-1] {
		next, ok := cur[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[p] = next
		}
		cur = next
	}
	if v == nil {
		delete(cur, parts[len(parts)-1])
	} else {
		cur[parts[len(parts)-1]] = v
	}
}

// encodeBlock writes one [[folder]] entry: the keys in order, then the
// tables marked to be written as [folder.x] tables.
func encodeBlock(m map[string]any, order []string, tables map[string]bool) (string, error) {
	var main, subs strings.Builder
	main.WriteString("[[folder]]\n")
	for _, k := range order {
		v, ok := m[k]
		if !ok {
			continue
		}
		if sub, isMap := v.(map[string]any); isMap && tables[k] {
			if len(sub) == 0 {
				continue
			}
			fmt.Fprintf(&subs, "\n  [folder.%s]\n", encodeKey(k))
			for _, sk := range slices.Sorted(maps.Keys(sub)) {
				text, err := encodeValue(sub[sk])
				if err != nil {
					return "", err
				}
				fmt.Fprintf(&subs, "  %s = %s\n", encodeKey(sk), text)
			}
			continue
		}
		text, err := encodeValue(v)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&main, "%s = %s\n", encodeKey(k), text)
	}
	return main.String() + subs.String(), nil
}

// AppendFolder adds a [[folder]] entry at the end of folders.toml: values of
// one part in the entry itself, the others grouped in [folder.x] tables,
// each in the order given. A folder of the same short name must not exist.
func AppendFolder(src []byte, fields []Field) ([]byte, error) {
	var main, subs strings.Builder
	main.WriteString("[[folder]]\n")
	var tables []string
	byTable := map[string][]Field{}
	for _, fl := range fields {
		if _, err := parseValue(fl.Text); err != nil {
			return nil, fmt.Errorf("%s: %q is not a TOML value", fl.Path, fl.Text)
		}
		first, rest, nested := strings.Cut(fl.Path, ".")
		if !nested {
			fmt.Fprintf(&main, "%s = %s\n", encodeKey(fl.Path), fl.Text)
			continue
		}
		tables = appendNew(tables, first)
		byTable[first] = append(byTable[first], Field{rest, fl.Text})
	}
	for _, t := range tables {
		fmt.Fprintf(&subs, "\n  [folder.%s]\n", encodeKey(t))
		for _, fl := range byTable[t] {
			fmt.Fprintf(&subs, "  %s = %s\n", encodePath(fl.Path), fl.Text)
		}
	}
	doc, err := decodeDoc(string(src))
	if err != nil {
		return nil, fmt.Errorf("folders.toml does not parse: %w", err)
	}
	block := main.String() + subs.String()
	nd, err := decodeDoc(block)
	if err != nil {
		return nil, fmt.Errorf("the new folder entry does not parse: %w", err)
	}
	ne, _ := folderList(nd)
	entries, _ := folderList(doc)
	for _, e := range entries {
		if len(ne) == 1 && e["short"] == ne[0]["short"] {
			return nil, fmt.Errorf("folders.toml already lists %v", e["short"])
		}
	}
	out := string(src)
	if out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	out += "\n" + block
	if _, err := decodeDoc(out); err != nil {
		return nil, fmt.Errorf("folders.toml does not parse with the new folder: %w", err)
	}
	return []byte(out), nil
}

// RemoveFolder removes a folder's entry with the comments directly above it,
// and one blank line before it so blank lines do not pile up.
func RemoveFolder(src []byte, short string) ([]byte, error) {
	s := string(src)
	items, err := scan(s)
	if err != nil {
		return nil, err
	}
	b, ok := findBlock(s, items, short)
	if !ok {
		return nil, fmt.Errorf("folders.toml does not list %s", short)
	}
	start := b.start
	if first := firstItemAt(items, b.start); first > 0 && items[first-1].kind == itemBlank {
		start = items[first-1].start
	}
	out := s[:start] + s[b.end:]
	if _, err := decodeDoc(out); err != nil {
		return nil, fmt.Errorf("folders.toml does not parse without %s: %w", short, err)
	}
	return []byte(out), nil
}

func firstItemAt(items []item, offset int) int {
	for i, it := range items {
		if it.start == offset {
			return i
		}
	}
	return -1
}

// block is the stretch of one [[folder]] entry in folders.toml.
type block struct {
	start, end int // the whole entry, the comments directly above it included
	header     int // index of the [[folder]] item
	lastItem   int // index of the entry's last item
	short      string
}

// folderBlocks finds every [[folder]] entry. An entry ends before the next
// header that is not one of its own tables; comments directly above the next
// header belong to that header, and trailing comments after a blank line to
// the file.
func folderBlocks(s string, items []item) []block {
	var heads []int
	for i, it := range items {
		if it.kind == itemArrayTable && it.header == "folder" {
			heads = append(heads, i)
		}
	}
	var blocks []block
	for n, h := range heads {
		last := len(items) - 1
		for k := h + 1; k < len(items); k++ {
			it := items[k]
			if (it.kind == itemTable || it.kind == itemArrayTable) && !strings.HasPrefix(it.header, "folder.") {
				last = k - 1
				break
			}
		}
		if n+1 < len(heads) && heads[n+1]-1 < last {
			last = heads[n+1] - 1
		}
		for last > h && items[last].kind == itemComment {
			last--
		}
		for last > h && (items[last].kind == itemBlank || items[last].kind == itemComment) {
			last--
		}
		first := h
		for first > 0 && items[first-1].kind == itemComment {
			first--
		}
		b := block{start: items[first].start, end: items[last].end, header: h, lastItem: last}
		for k := h + 1; k <= last; k++ {
			if items[k].kind == itemTable || items[k].kind == itemArrayTable {
				break
			}
			if items[k].kind == itemKeyVal && items[k].key == "short" {
				if v, err := parseValue(s[items[k].valStart:items[k].valEnd]); err == nil {
					b.short, _ = v.(string)
				}
			}
		}
		blocks = append(blocks, b)
	}
	return blocks
}

func findBlock(s string, items []item, short string) (block, bool) {
	for _, b := range folderBlocks(s, items) {
		if b.short == short {
			return b, true
		}
	}
	return block{}, false
}

func join(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func encodeKey(k string) string {
	if bareKey.MatchString(k) {
		return k
	}
	return strconv.Quote(k)
}

func encodePath(p string) string {
	parts := strings.Split(p, ".")
	for i, s := range parts {
		parts[i] = encodeKey(s)
	}
	return strings.Join(parts, ".")
}

// encodeValue writes a value as the TOML library decodes it (or as a key
// encodes it) as TOML text: tables inline, keys sorted.
func encodeValue(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return quoteTOML(x), nil
	case bool:
		return strconv.FormatBool(x), nil
	case int:
		return strconv.Itoa(x), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case float64:
		s := strconv.FormatFloat(x, 'f', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0"
		}
		return s, nil
	case time.Time:
		// A date or a time without a zone is read into a zone of that name.
		switch x.Location().String() {
		case "date-local":
			return x.Format("2006-01-02"), nil
		case "time-local":
			return x.Format("15:04:05.999999999"), nil
		case "datetime-local":
			return x.Format("2006-01-02T15:04:05.999999999"), nil
		}
		return x.Format(time.RFC3339Nano), nil
	case []any:
		return encodeList(len(x), func(i int) any { return x[i] })
	case []map[string]any:
		return encodeList(len(x), func(i int) any { return x[i] })
	case map[string]any:
		if len(x) == 0 {
			return "{}", nil
		}
		parts := make([]string, 0, len(x))
		for _, k := range slices.Sorted(maps.Keys(x)) {
			s, err := encodeValue(x[k])
			if err != nil {
				return "", err
			}
			parts = append(parts, encodeKey(k)+" = "+s)
		}
		return "{ " + strings.Join(parts, ", ") + " }", nil
	}
	return "", fmt.Errorf("cannot write a value of type %T", v)
}

func encodeList(n int, at func(int) any) (string, error) {
	parts := make([]string, n)
	for i := range n {
		s, err := encodeValue(at(i))
		if err != nil {
			return "", err
		}
		parts[i] = s
	}
	return "[" + strings.Join(parts, ", ") + "]", nil
}

func quoteTOML(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
