package ccsettings

import (
	"bytes"
	"encoding/json"
	"strings"
)

// The editor changes one value of a JSON text by splicing bytes, so every
// other byte of the file (keys, their order, spacing, line breaks) stays as
// it was. Inserted text follows the file's style: a container that spans
// lines gets each new member on its own line with the indentation of its
// neighbours; a one-line container stays on one line.

// node is a parsed JSON value with its byte span [start, end).
type node struct {
	kind    byte // '{', '[', '"', or 'v' for a number, true, false, null
	start   int
	end     int
	members []member // objects
	elems   []*node  // arrays
}

type member struct {
	key      string
	keyStart int
	keyEnd   int
	val      *node
}

// parse reads a text already known to be valid JSON (json.Valid).
func parse(b []byte) *node {
	p := parser{b: b}
	p.ws()
	return p.value()
}

type parser struct {
	b   []byte
	pos int
}

func (p *parser) ws() {
	for p.pos < len(p.b) {
		switch p.b[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *parser) value() *node {
	n := &node{start: p.pos}
	switch p.b[p.pos] {
	case '{':
		n.kind = '{'
		p.pos++
		p.ws()
		for p.b[p.pos] != '}' {
			ks := p.pos
			p.str()
			m := member{keyStart: ks, keyEnd: p.pos}
			_ = json.Unmarshal(p.b[ks:p.pos], &m.key)
			p.ws()
			p.pos++ // ':'
			p.ws()
			m.val = p.value()
			n.members = append(n.members, m)
			p.ws()
			if p.b[p.pos] == ',' {
				p.pos++
				p.ws()
			}
		}
		p.pos++
	case '[':
		n.kind = '['
		p.pos++
		p.ws()
		for p.b[p.pos] != ']' {
			n.elems = append(n.elems, p.value())
			p.ws()
			if p.b[p.pos] == ',' {
				p.pos++
				p.ws()
			}
		}
		p.pos++
	case '"':
		n.kind = '"'
		p.str()
	default:
		n.kind = 'v'
		for p.pos < len(p.b) && !strings.ContainsRune(",]} \t\n\r", rune(p.b[p.pos])) {
			p.pos++
		}
	}
	n.end = p.pos
	return n
}

func (p *parser) str() {
	p.pos++
	for p.b[p.pos] != '"' {
		if p.b[p.pos] == '\\' {
			p.pos++
		}
		p.pos++
	}
	p.pos++
}

// find returns the index of the last member named key (JSON's last one
// wins when a key repeats), or -1.
func (n *node) find(key string) int {
	for i := len(n.members) - 1; i >= 0; i-- {
		if n.members[i].key == key {
			return i
		}
	}
	return -1
}

// doc is a text being edited, with the style read from it.
type doc struct {
	b      []byte
	root   *node
	unit   string // one level of indentation
	colon  string // between a key and its value
	anyNew bool   // empty containers are written over lines: the root spans lines, is empty, or is new
}

func newDoc(b []byte) *doc {
	d := &doc{b: b, unit: "  ", colon: ": "}
	if len(bytes.TrimSpace(b)) == 0 {
		d.b = []byte("{}\n") // a new file
	}
	d.root = parse(d.b)
	r := d.root
	d.anyNew = len(r.members) == 0 && len(r.elems) == 0 || bytes.IndexByte(d.b[r.start:r.end], '\n') >= 0
	if r.kind == '{' && len(r.members) > 0 {
		m := r.members[0]
		if d.multiline(r) {
			if ind := lineIndent(d.b, m.keyStart); ind != "" && lineStart(d.b, m.keyStart) > r.start {
				d.unit = ind
			}
		}
		rest := d.b[m.keyEnd:m.val.start]
		if !bytes.Contains(rest, []byte(" ")) && !bytes.Contains(rest, []byte("\t")) {
			d.colon = ":"
		}
	}
	return d
}

// multiline tells whether a container is written over several lines; an
// empty one follows the file.
func (d *doc) multiline(n *node) bool {
	if len(n.members) == 0 && len(n.elems) == 0 {
		return d.anyNew
	}
	return bytes.IndexByte(d.b[n.start:n.end], '\n') >= 0
}

// lineStart is the offset of the line holding pos.
func lineStart(b []byte, pos int) int {
	return bytes.LastIndexByte(b[:pos], '\n') + 1
}

// lineIndent is the leading space of the line holding pos.
func lineIndent(b []byte, pos int) string {
	s := lineStart(b, pos)
	e := s
	for e < len(b) && (b[e] == ' ' || b[e] == '\t') {
		e++
	}
	return string(b[s:e])
}

// format writes a value for a place whose line has indentation ind.
func (d *doc) format(raw []byte, ind string, ml bool) []byte {
	var buf bytes.Buffer
	if ml {
		_ = json.Indent(&buf, raw, ind, d.unit)
	} else {
		_ = json.Compact(&buf, raw)
	}
	return buf.Bytes()
}

func (d *doc) splice(start, end int, text []byte) []byte {
	out := make([]byte, 0, len(d.b)-(end-start)+len(text))
	out = append(out, d.b[:start]...)
	out = append(out, text...)
	return append(out, d.b[end:]...)
}

// separator joins items on one line, spaced like the file's colons.
func (d *doc) separator() string {
	if d.colon == ":" {
		return ","
	}
	return ", "
}

// insert adds an item (an object's "key": value, or an array's value) at
// the end of container n; itemText makes the item for a given indentation
// and style.
func (d *doc) insert(n *node, itemText func(ind string, ml bool) []byte) []byte {
	ml := d.multiline(n)
	last := -1
	var lastStart int
	if len(n.members) > 0 {
		last, lastStart = n.members[len(n.members)-1].val.end, n.members[len(n.members)-1].keyStart
	} else if len(n.elems) > 0 {
		last, lastStart = n.elems[len(n.elems)-1].end, n.elems[len(n.elems)-1].start
	}
	if !ml {
		if last < 0 {
			return d.splice(n.start+1, n.end-1, itemText("", false))
		}
		return d.splice(last, last, append([]byte(d.separator()), itemText("", false)...))
	}
	if last < 0 {
		outer := lineIndent(d.b, n.start)
		ind := outer + d.unit
		text := "\n" + ind + string(itemText(ind, true)) + "\n" + outer
		return d.splice(n.start+1, n.end-1, []byte(text))
	}
	ind := lineIndent(d.b, lastStart)
	return d.splice(last, last, []byte(",\n"+ind+string(itemText(ind, true))))
}

// removeAt deletes item i of container n, with its separator.
func (d *doc) removeAt(n *node, i int) []byte {
	type span struct{ start, end int }
	var items []span
	for _, m := range n.members {
		items = append(items, span{m.keyStart, m.val.end})
	}
	for _, e := range n.elems {
		items = append(items, span{e.start, e.end})
	}
	switch {
	case len(items) == 1:
		return d.splice(n.start+1, n.end-1, nil)
	case i < len(items)-1:
		return d.splice(items[i].start, items[i+1].start, nil)
	default:
		return d.splice(items[i-1].end, items[i].end, nil)
	}
}

func encodeKey(key string) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(key)
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// nest wraps raw in objects for the keys of path, outermost first.
func nest(path Path, raw []byte) []byte {
	out := raw
	for i := len(path) - 1; i >= 0; i-- {
		out = []byte("{" + string(encodeKey(path[i])) + ":" + string(out) + "}")
	}
	return out
}

// lookup walks path from the root. It returns the object holding the last
// key (nil when a key on the way is missing), the depth reached and the
// value at path (nil when missing); notObject is set when a value on the way
// is not an object.
func (d *doc) lookup(path Path) (parent *node, depth int, val *node, notObject bool) {
	cur := d.root
	for i, key := range path {
		if cur.kind != '{' {
			return nil, i, nil, true
		}
		j := cur.find(key)
		if j < 0 {
			return cur, i, nil, false
		}
		if i == len(path)-1 {
			return cur, i, cur.members[j].val, false
		}
		cur = cur.members[j].val
	}
	return nil, 0, nil, false
}

// set writes raw at path, creating missing objects on the way.
func (d *doc) set(path Path, raw []byte) ([]byte, error) {
	parent, depth, val, notObject := d.lookup(path)
	if notObject {
		return nil, ErrNotObject
	}
	if val != nil {
		m := parent.members[parent.find(path[len(path)-1])]
		ind := lineIndent(d.b, m.keyStart)
		return d.splice(val.start, val.end, d.format(raw, ind, d.multiline(parent))), nil
	}
	key, inner := path[depth], nest(path[depth+1:], raw)
	return d.insert(parent, func(ind string, ml bool) []byte {
		return append(append(encodeKey(key), d.colon...), d.format(inner, ind, ml)...)
	}), nil
}

// remove deletes every occurrence of the key at path.
func (d *doc) remove(path Path) []byte {
	for {
		parent, _, val, _ := d.lookup(path)
		if val == nil {
			return d.b
		}
		d.b = d.removeAt(parent, parent.find(path[len(path)-1]))
		d.root = parse(d.b)
	}
}

// addItem appends raw to the array at path, creating it when missing.
func (d *doc) addItem(path Path, raw []byte) ([]byte, error) {
	_, _, val, notObject := d.lookup(path)
	switch {
	case notObject:
		return nil, ErrNotObject
	case val == nil:
		return d.set(path, []byte("["+string(raw)+"]"))
	case val.kind != '[':
		return nil, ErrNotList
	}
	return d.insert(val, func(ind string, ml bool) []byte { return d.format(raw, ind, ml) }), nil
}

// removeItem deletes every element of the array at path equal to raw.
func (d *doc) removeItem(path Path, raw []byte) ([]byte, error) {
	for {
		_, _, val, notObject := d.lookup(path)
		switch {
		case notObject:
			return nil, ErrNotObject
		case val == nil:
			return d.b, nil
		case val.kind != '[':
			return nil, ErrNotList
		}
		found := -1
		for i, e := range val.elems {
			if jsonEqual(d.b[e.start:e.end], raw) {
				found = i
			}
		}
		if found < 0 {
			return d.b, nil
		}
		d.b = d.removeAt(val, found)
		d.root = parse(d.b)
	}
}
