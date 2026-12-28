package docgen

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"nestbox/internal/decl"
)

// Protocol is what crosses between nestbox and an extension, as it is declared.
type Protocol struct {
	Types  []decl.ProtocolType
	Kinds  []decl.ItemKind
	Errors []decl.ProtocolError
	// Programs and Commands are the exit codes of a program run for an item, and
	// of nestbox api, with what each says.
	Programs, Commands [][2]string
	// Once are the objects that stand in several envelopes, documented once under
	// their own heading, by an example of their type.
	Once []Object
	// Samples are the lines of the samples by name, and Folder is where they are,
	// from the document.
	Samples map[string]string
	Folder  string
}

// Object is an object with a heading of its own.
type Object struct {
	Heading string
	Form    any
}

// sampleMost is the longest sample shown in the document; a longer one is linked.
const sampleMost = 420

// Blocks are the generated parts of the document by name.
func (p Protocol) Blocks() map[string]string {
	return map[string]string{"envelope types": p.types(), "envelopes": p.envelopes(), "item kinds": p.kinds(), "errors": p.errors(),
		"exit codes of a program": exits(p.Programs), "exit codes of nestbox api": exits(p.Commands)}
}

func (p Protocol) types() string {
	var rows [][]string
	for _, t := range p.Types {
		from := map[string]string{decl.ByNestbox: "Nestbox", decl.ByExtension: "the extension", decl.ByBoth: "both"}[t.From]
		answered := "-"
		if t.AnsweredBy != "" {
			answered = "`" + t.AnsweredBy + "`"
		}
		rows = append(rows, []string{fmt.Sprintf("[`%s`](#%s)", t.Name, anchor(t)), from, answered, t.Doc})
	}
	var b strings.Builder
	table(&b, []string{"Type", "Written by", "Answered by", "What it is"}, rows)
	return b.String()
}

func anchor(t decl.ProtocolType) string { return "envelope-" + t.Name }

func (p Protocol) envelopes() string {
	var b strings.Builder
	for _, t := range p.Types {
		fmt.Fprintf(&b, "#### Envelope `%s`\n\n%s\n\n", t.Name, t.Doc)
		if rows := p.rows(t.Form); len(rows) > 0 {
			table(&b, []string{"Field", "Holds", "Meaning"}, rows)
		} else {
			b.WriteString("It has no fields of its own.\n\n")
		}
		p.show(&b, t.Name)
		if !t.Request() {
			continue
		}
		if t.Answer == nil {
			b.WriteString("Its answer has `error` alone.\n\n")
			continue
		}
		if o := p.once(reflect.TypeOf(t.Answer)); o != "" {
			fmt.Fprintf(&b, "Its answer has, beside `error`, the fields of [the %s](#%s).\n\n", strings.ToLower(o), headingAnchor(o))
			continue
		}
		b.WriteString("Its answer, beside `error`:\n\n")
		table(&b, []string{"Field", "Holds", "Meaning"}, p.rows(t.Answer))
		p.show(&b, "answer-"+t.Name)
	}
	for _, o := range p.Once {
		fmt.Fprintf(&b, "#### %s\n\n", o.Heading)
		var rows [][]string
		p.walk(reflect.TypeOf(o.Form), "", &rows)
		table(&b, []string{"Field", "Holds", "Meaning"}, rows)
	}
	return b.String()
}

// show writes the samples of a type: the one of its name, or the first that
// begins with it, and says where the others are.
func (p Protocol) show(b *strings.Builder, name string) {
	var names []string
	for n := range p.Samples {
		if n == name || strings.HasPrefix(n, name+"-") {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	var links []string
	for i, n := range names {
		if line := strings.TrimSpace(p.Samples[n]); i == 0 && len(line) <= sampleMost {
			fmt.Fprintf(b, "```json\n%s\n```\n\n", line)
			continue
		}
		links = append(links, fmt.Sprintf("[%s](%s/%s.json)", n, p.Folder, n))
	}
	if len(links) > 0 {
		fmt.Fprintf(b, "Samples: %s\n\n", strings.Join(links, ", "))
	}
}

func (p Protocol) kinds() string {
	var rows [][]string
	for _, k := range p.Kinds {
		var fields []string
		for _, f := range k.Fields {
			if slices.Contains(k.Needs, f) {
				f = "**" + f + "**"
			}
			fields = append(fields, f)
		}
		states := "-"
		if len(k.States) > 0 {
			states = "`" + strings.Join(k.States, "`, `") + "`"
		}
		rows = append(rows, []string{"`" + k.Name + "`", k.Doc, strings.Join(fields, ", "), states})
	}
	var b strings.Builder
	table(&b, []string{"Kind", "What it is", "Fields beside `kind` and `created_at`; those in bold are always there", "`state`"}, rows)
	return b.String()
}

func (p Protocol) errors() string {
	var rows [][]string
	for _, e := range p.Errors {
		rows = append(rows, []string{"`" + e.Name + "`", e.Doc, map[bool]string{true: "yes", false: "no"}[e.Retry]})
	}
	var b strings.Builder
	table(&b, []string{"`code`", "When", "`retry`"}, rows)
	return b.String()
}

func exits(codes [][2]string) string {
	var rows [][]string
	for _, c := range codes {
		rows = append(rows, []string{c[0], c[1]})
	}
	var b strings.Builder
	table(&b, []string{"Exit code", "Means"}, rows)
	return b.String()
}

func (p Protocol) once(t reflect.Type) string {
	for _, o := range p.Once {
		if reflect.TypeOf(o.Form) == t {
			return o.Heading
		}
	}
	return ""
}

func headingAnchor(h string) string { return strings.ReplaceAll(strings.ToLower(h), " ", "-") }

// rows are the fields of a form at every depth.
func (p Protocol) rows(form any) [][]string {
	var rows [][]string
	p.walk(reflect.TypeOf(form), "", &rows)
	return rows
}

// walk adds the fields of the struct t under at. A list's members have [] in
// their path and a map's <key>.
func (p Protocol) walk(t reflect.Type, at string, rows *[][]string) {
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
			p.walk(f.Type, at, rows)
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		path := at + name
		need := f.Tag.Get("need") != ""
		holds, inner, more := p.holds(f.Type, need)
		if one := strings.Fields(f.Tag.Get("one")); len(one) > 0 {
			holds = "`" + strings.Join(one, "`, `") + "`"
			if len(one) > 1 {
				holds = "one of " + holds
			}
		}
		doc := prose(f.Tag.Get("doc"))
		if need {
			doc = "always there: " + doc
		}
		*rows = append(*rows, []string{mono(path), holds, cell(doc)})
		if inner != nil {
			p.walk(inner, path+more+".", rows)
		}
	}
}

// holds is the form of a value in words, the struct whose fields follow it, and
// what its path has more than the field's own.
func (p Protocol) holds(t reflect.Type, need bool) (words string, inner reflect.Type, more string) {
	if t.Kind() == reflect.Pointer {
		words, inner, more = p.holds(t.Elem(), false)
		if need {
			words += ", or null"
		}
		return words, inner, more
	}
	v := reflect.Zero(t).Interface()
	if w, ok := v.(interface{ InWords() string }); ok {
		return w.InWords(), nil, ""
	}
	if n, ok := v.(interface{ Inner() reflect.Type }); ok {
		words, inner, more = p.holds(n.Inner(), false)
		return words + ", or null", inner, more
	}
	switch t.Kind() {
	case reflect.Struct:
		if h := p.once(t); h != "" {
			return fmt.Sprintf("[object](#%s)", headingAnchor(h)), nil, ""
		}
		return "an object", t, ""
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return "any value", nil, ""
		}
		words, inner, more = p.holds(t.Elem(), false)
		return "a list: each " + words, inner, "[]" + more
	case reflect.Map:
		words, inner, more = p.holds(t.Elem(), false)
		return "an object: each value " + words, inner, ".<key>" + more
	case reflect.String:
		return "a text", nil, ""
	case reflect.Bool:
		return "`true` or `false`", nil, ""
	case reflect.Float64:
		return "a number", nil, ""
	}
	return "a whole number", nil, ""
}
