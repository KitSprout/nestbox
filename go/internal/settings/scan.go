package settings

import (
	"errors"
	"strings"
)

// item is one logical line of a TOML document: a header, a key/value (which
// may span lines), a comment or a blank line. Offsets are byte positions in
// the source; [start, end) covers whole lines including the final newline.
type item struct {
	kind       itemKind
	start, end int
	header     string   // table or array-table name, dotted
	key        string   // key as written, quotes removed, dotted
	parts      []string // the parts of header or key
	keyStart   int
	valStart   int
	valEnd     int // end of the value itself, before spaces and a comment
	indent     string
}

type itemKind int

const (
	itemBlank itemKind = iota
	itemComment
	itemTable
	itemArrayTable
	itemKeyVal
)

var errScan = errors.New("toml layout not understood")

// scan splits src into items. It understands enough TOML to find where each
// header and value starts and ends: strings of the four kinds, arrays and
// inline tables spanning lines, and comments.
func scan(src string) ([]item, error) {
	items := []item{}
	i := 0
	for i < len(src) {
		lineStart := i
		j := i
		for j < len(src) && (src[j] == ' ' || src[j] == '\t') {
			j++
		}
		indent := src[lineStart:j]
		if j >= len(src) || src[j] == '\n' || src[j] == '\r' {
			end := lineEnd(src, j)
			items = append(items, item{kind: itemBlank, start: lineStart, end: end})
			i = end
			continue
		}
		switch src[j] {
		case '#':
			end := lineEnd(src, j)
			items = append(items, item{kind: itemComment, start: lineStart, end: end})
			i = end
		case '[':
			kind := itemTable
			k := j + 1
			if k < len(src) && src[k] == '[' {
				kind = itemArrayTable
				k++
			}
			close := strings.IndexByte(src[k:], ']')
			if close < 0 {
				return nil, errScan
			}
			parts := keyParts(src[k : k+close])
			end := lineEnd(src, k+close)
			items = append(items, item{kind: kind, start: lineStart, end: end, header: strings.Join(parts, "."), parts: parts, indent: indent})
			i = end
		default:
			eq := findEquals(src, j)
			if eq < 0 {
				return nil, errScan
			}
			parts := keyParts(src[j:eq])
			v := eq + 1
			for v < len(src) && (src[v] == ' ' || src[v] == '\t') {
				v++
			}
			ve, err := valueEnd(src, v)
			if err != nil {
				return nil, err
			}
			end := lineEnd(src, ve)
			items = append(items, item{kind: itemKeyVal, start: lineStart, end: end, key: strings.Join(parts, "."), parts: parts,
				keyStart: j, valStart: v, valEnd: ve, indent: indent})
			i = end
		}
	}
	return items, nil
}

// lineEnd returns the offset just past the newline at or after pos.
func lineEnd(src string, pos int) int {
	k := strings.IndexByte(src[pos:], '\n')
	if k < 0 {
		return len(src)
	}
	return pos + k + 1
}

// findEquals finds the '=' of a key/value line starting at pos, skipping
// quoted key parts.
func findEquals(src string, pos int) int {
	for k := pos; k < len(src) && src[k] != '\n'; k++ {
		switch src[k] {
		case '"', '\'':
			q := src[k]
			k++
			for k < len(src) && src[k] != q && src[k] != '\n' {
				if q == '"' && src[k] == '\\' {
					k++
				}
				k++
			}
		case '=':
			return k
		}
	}
	return -1
}

// keyParts are the parts of a (dotted) key without spaces and quotes.
func keyParts(raw string) []string {
	var parts []string
	var b strings.Builder
	inQ := byte(0)
	for k := 0; k < len(raw); k++ {
		c := raw[k]
		switch {
		case inQ != 0:
			if c == inQ {
				inQ = 0
			} else {
				b.WriteByte(c)
			}
		case c == '"' || c == '\'':
			inQ = c
		case c == '.':
			parts = append(parts, strings.TrimSpace(b.String()))
			b.Reset()
		case c == ' ' || c == '\t':
		default:
			b.WriteByte(c)
		}
	}
	return append(parts, strings.TrimSpace(b.String()))
}

// valueEnd returns the offset just after the value starting at pos.
func valueEnd(src string, pos int) (int, error) {
	if pos >= len(src) {
		return pos, nil
	}
	if strings.HasPrefix(src[pos:], `"""`) || strings.HasPrefix(src[pos:], `'''`) {
		q := src[pos : pos+3]
		k := strings.Index(src[pos+3:], q)
		if k < 0 {
			return 0, errScan
		}
		end := pos + 3 + k + 3
		for end < len(src) && src[end] == q[0] { // up to two extra quotes belong to the string
			end++
		}
		return end, nil
	}
	switch src[pos] {
	case '"', '\'':
		return stringEnd(src, pos)
	case '[', '{':
		depth := 0
		for k := pos; k < len(src); k++ {
			c := src[k]
			switch c {
			case '"', '\'':
				if strings.HasPrefix(src[k:], `"""`) || strings.HasPrefix(src[k:], `'''`) {
					e, err := valueEnd(src, k)
					if err != nil {
						return 0, err
					}
					k = e - 1
					continue
				}
				e, err := stringEnd(src, k)
				if err != nil {
					return 0, err
				}
				k = e - 1
			case '#':
				nl := strings.IndexByte(src[k:], '\n')
				if nl < 0 {
					return 0, errScan
				}
				k += nl
			case '[', '{':
				depth++
			case ']', '}':
				depth--
				if depth == 0 {
					return k + 1, nil
				}
			}
		}
		return 0, errScan
	}
	// A bare value (number, bool, date): up to whitespace, '#' or newline.
	k := pos
	for k < len(src) && src[k] != '\n' && src[k] != '#' && src[k] != '\r' {
		k++
	}
	for k > pos && (src[k-1] == ' ' || src[k-1] == '\t') {
		k--
	}
	return k, nil
}

func stringEnd(src string, pos int) (int, error) {
	q := src[pos]
	for k := pos + 1; k < len(src); k++ {
		switch src[k] {
		case '\\':
			if q == '"' {
				k++
			}
		case '\n':
			return 0, errScan
		case q:
			return k + 1, nil
		}
	}
	return 0, errScan
}
