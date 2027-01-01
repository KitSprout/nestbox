package decl

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Rows is the member of an answer that holds its rows, when it is one list.
const Rows = "rows"

// NotRead is the member that names the fields of its object that could not be
// read; those are null.
const NotRead = "not_read"

// notReadField is that field, of the object of a name.
func notReadField(object string) FormField {
	return FormField{Name: NotRead, From: NotRead, Kind: "list of text", None: json.RawMessage("[]"),
		Doc: "the names of the fields of " + object + " that could not be read"}
}

// shapedFrom is the first version of an answer's form that is laid out
// (Lay): its fields under the names of the form, none left out.
const shapedFrom = 2

// Form is the documented form of a command's JSON, read from the type its
// declaration names in JSON.
type Form struct {
	Schema int // the version of the form
	// Shaped says the answer is laid out (Command.Public): under the names of
	// the form, every field of the level asked for there, an empty text as
	// null. An answer that is not is printed as it is.
	Shaped bool
	Fields []FormField
}

// FormField is one field of an answer.
type FormField struct {
	Name string // as the answer has it
	From string // the member of the reply it is taken from
	Kind string // its type in words
	Doc  string
	// Verbose says it comes only with --verbose, or named in --fields.
	Verbose bool
	// List says the fields below are those of each row.
	List   bool
	Fields []FormField // of an object, or of each row of a list
	// Unread is the text by which the reply says the value could not be read.
	Unread string
	// Unsure is the word of a state that could not be read: it stays, and the
	// field is named as not read.
	Unsure string
	// Words are the words of the answer for those of the reply; an empty one
	// is null.
	Words map[string]string
	// None is what the answer has when the reply has no such member.
	None json.RawMessage
}

// Shaped says whether the command's answer is laid out as its form says.
func (c Command) Shaped() bool { return c.Schema >= shapedFrom }

// Form reads the form of the command's JSON from the struct tags of its type:
// json is the member of the reply, as the name in the answer when that is
// another, doc what it means ("-" for a member that only the text uses), is
// the type in words where the Go type says less, unread the text that means a
// value could not be read, unsure the word of a state that says so of itself and
// stays, and words the words that differ ("turn=working,off="
// writes off as null, and of a true or false "C=true,A=false").
// An exported field without a doc tag is an error, so none is left out by
// oversight; so is a name in Verbose that the form does not have.
func (c Command) Form() (*Form, error) {
	f := &Form{Schema: max(c.Schema, 1), Shaped: c.Shaped()}
	fields, err := f.object(reflect.TypeOf(c.JSON), nil)
	if err != nil {
		return nil, fmt.Errorf("the JSON of nestbox %s: %w", c.Name, err)
	}
	// What answers share comes first, whether the reply's type has it or it is
	// added.
	var shared []FormField
	share := func(name, kind, doc string, given bool) {
		if at := slices.IndexFunc(fields, func(x FormField) bool { return x.Name == name }); at >= 0 {
			if f.Shaped {
				shared = append(shared, fields[at])
				fields = slices.Delete(fields, at, at+1)
			}
		} else if given {
			shared = append(shared, FormField{Name: name, From: name, Kind: kind, Doc: doc, None: json.RawMessage("null")})
		}
	}
	share("schema", "number", "the version of this answer's form", !c.JSONLines)
	share("host", "text", "this host's name", f.Shaped)
	cut := c.List != nil && c.List.Limit > 0
	share("total", "number", "how many rows match, those left out included", cut)
	share("truncated", "true or false", "whether rows were left out at the limit", cut)
	if f.Shaped && !slices.ContainsFunc(fields, func(x FormField) bool { return x.Name == NotRead }) {
		shared = append(shared, notReadField("this object"))
	}
	f.Fields = append(shared, fields...)
	for _, path := range c.Verbose {
		if err := f.mark(path); err != nil {
			return nil, fmt.Errorf("the JSON of nestbox %s: %w", c.Name, err)
		}
	}
	return f, nil
}

// mark makes the field of a path, and what is under it, one of --verbose.
func (f *Form) mark(path string) error {
	fields := f.Fields
	parts := strings.Split(path, ".")
	for i, p := range parts {
		at := slices.IndexFunc(fields, func(x FormField) bool { return x.Name == p })
		if at < 0 {
			return fmt.Errorf("there is no field %q to give with --verbose", path)
		}
		if i == len(parts)-1 {
			fields[at].verbose()
			return nil
		}
		fields = fields[at].Fields
	}
	return nil
}

func (x *FormField) verbose() {
	x.Verbose = true
	for i := range x.Fields {
		x.Fields[i].verbose()
	}
}

// object reads the fields of struct type t; in holds the types it is part of.
func (f *Form) object(t reflect.Type, in []reflect.Type) ([]FormField, error) {
	if slices.Contains(in, t) {
		return nil, fmt.Errorf("%s holds itself", t)
	}
	in = append(in, t)
	var out []FormField
	unread := false
	for i := range t.NumField() {
		sf := t.Field(i)
		name, opts, _ := strings.Cut(sf.Tag.Get("json"), ",")
		doc := sf.Tag.Get("doc")
		switch {
		case name == "-", doc == "-":
			continue
		case sf.Anonymous && name == "":
			inner, err := f.object(sf.Type, in)
			if err != nil {
				return nil, err
			}
			out = append(out, inner...)
			continue
		case !sf.IsExported():
			continue
		}
		if name == "" || doc == "" {
			return nil, fmt.Errorf("%s.%s has no json name or no doc", t, sf.Name)
		}
		x := FormField{Name: name, From: name, Doc: doc, Unread: sf.Tag.Get("unread"), Unsure: sf.Tag.Get("unsure"), None: none(sf.Type)}
		if as := sf.Tag.Get("as"); as != "" && f.Shaped {
			x.Name = as
		}
		if w := sf.Tag.Get("words"); w != "" && f.Shaped {
			x.Words = map[string]string{}
			for pair := range strings.SplitSeq(w, ",") {
				from, to, _ := strings.Cut(pair, "=")
				x.Words[from] = to
			}
		}
		var inner reflect.Type
		x.Kind, inner = kindOf(sf.Type)
		x.List = strings.HasPrefix(x.Kind, "list") && inner != nil
		f.say(&x, sf.Tag.Get("is"), strings.Contains(opts, "omit"))
		unread = unread || x.Unread != "" || x.Unsure != ""
		if inner != nil {
			var err error
			if x.Fields, err = f.object(inner, in); err != nil {
				return nil, err
			}
		}
		out = append(out, x)
	}
	if unread && f.Shaped && !slices.ContainsFunc(out, func(x FormField) bool { return x.Name == NotRead }) {
		out = append(out, notReadField("this object"))
	}

	return out, nil
}

// say puts what the tag is says, and whether the reply may leave the member
// out, into the field's type in words.
func (f *Form) say(x *FormField, is string, omitted bool) {
	null := strings.HasSuffix(x.Kind, " or null")
	if omitted && !f.Shaped {
		x.Kind = strings.TrimSuffix(x.Kind, " or null") + ", may be absent"
	} else if omitted && x.Kind == "text" {
		null = true
	} else if omitted && (x.Kind == "time" || x.Kind == "any") {
		null = true
	}
	if strings.HasSuffix(is, " or null") {
		x.Kind = is
	} else if is != "" {
		x.Kind = strings.Replace(x.Kind, "text", is, 1)
	}
	if !f.Shaped {
		return
	}
	if base, ok := strings.CutSuffix(x.Kind, " or empty"); ok {
		x.Kind, null = base, true
	}
	if (null || x.Unread != "") && !strings.HasSuffix(x.Kind, " or null") {
		x.Kind += " or null"
	}
}

// none is the answer's value for a member of type t that the reply leaves out.
func none(t reflect.Type) json.RawMessage {
	switch t.Kind() {
	case reflect.Slice:
		if t != rawType {
			return json.RawMessage("[]")
		}
	case reflect.Bool:
		return json.RawMessage("false")
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return json.RawMessage("0")
	}
	return json.RawMessage("null")
}

var (
	timeType = reflect.TypeFor[time.Time]()
	rawType  = reflect.TypeFor[json.RawMessage]()
)

// kindOf is a field's type in words, and the struct whose fields follow.
func kindOf(t reflect.Type) (string, reflect.Type) {
	switch {
	case t == timeType:
		return "time", nil
	case t == rawType:
		return "any", nil
	case t.Kind() == reflect.Pointer:
		kind, inner := kindOf(t.Elem())
		return kind + " or null", inner
	case t.Kind() == reflect.Struct && t.NumField() == 1 && t.Field(0).Type == timeType:
		return "time", nil
	case t.Kind() != reflect.Struct && t.Kind() != reflect.Slice && t.Implements(reflect.TypeFor[json.Marshaler]()):
		return "text", nil // an id written with its prefix
	}
	switch t.Kind() {
	case reflect.Slice:
		kind, inner := kindOf(t.Elem())
		if inner != nil {
			return "list", inner
		}
		return "list of " + kind, nil
	case reflect.Map:
		kind, _ := kindOf(t.Elem())
		return "object of " + kind, nil
	case reflect.Struct:
		return "object", t
	case reflect.Bool:
		return "true or false", nil
	case reflect.String:
		return "text", nil
	case reflect.Interface:
		return "any", nil
	}
	return "number", nil
}

// always are the fields --fields never leaves out.
var always = []string{"schema", "host", NotRead, "total", "truncated"}

// Pick is what an answer holds: the fields --fields names, or all of the
// level asked for.
type Pick struct {
	Verbose bool
	chosen  map[string]bool // the paths --fields names, nil when it was not given
	within  map[string]bool // the paths above them
}

// Named says whether --fields named any field.
func (p Pick) Named() bool { return len(p.chosen) > 0 }

// Choose reads the names of --fields: a field by its path in the answer
// (folders.state), and in a list by its path in a row too (state for
// rows.state). unknown is the first name the form does not have, "" when it
// has all.
func (f *Form) Choose(names []string, verbose bool) (p Pick, unknown string) {
	p = Pick{Verbose: verbose}
	if len(names) == 0 {
		return p, ""
	}
	p.chosen, p.within = map[string]bool{}, map[string]bool{}
	var rows []FormField
	for _, x := range f.Fields {
		if x.Name == Rows && x.List {
			rows = x.Fields
		}
	}
	for _, name := range names {
		path := strings.ReplaceAll(strings.TrimSpace(name), "[]", "")
		switch {
		case has(rows, path):
			path = Rows + "." + path
		case !has(f.Fields, path):
			return p, name
		}
		p.chosen[path] = true
		for i, r := range path {
			if r == '.' {
				p.within[path[:i]] = true
			}
		}
	}
	return p, ""
}

func has(fields []FormField, path string) bool {
	first, rest, deeper := strings.Cut(path, ".")
	for _, x := range fields {
		if x.Name == first {
			return !deeper || has(x.Fields, rest)
		}
	}
	return false
}

// Has says whether the answer holds the field x, whose object is at the path
// before ("" for the answer itself), and whether it was named or is part of
// one that was, so that all of its level is given; under says that its object
// is given so, and verbose that the object is itself of --verbose.
func (p Pick) Has(x FormField, before string, under, verbose bool) (given, whole bool) {
	path := join(before, x.Name)
	level := !x.Verbose || p.Verbose || verbose
	switch {
	case p.chosen == nil, under:
		return level, true
	case p.chosen[path]:
		return true, true
	case p.within[path]:
		return true, false
	}
	return x.Name == NotRead || before == "" && slices.Contains(always, x.Name), true
}

func join(before, name string) string {
	if before == "" {
		return name
	}
	return before + "." + name
}

// Names are the names --fields takes: a list's by their paths in a row, then
// the answer's own.
func (f *Form) Names() []string {
	var out []string
	var add func(before string, fields []FormField)
	add = func(before string, fields []FormField) {
		for _, x := range fields {
			if name := join(before, x.Name); !slices.Contains(out, name) {
				out = append(out, name)
			}
			add(join(before, x.Name), x.Fields)
		}
	}
	var rest []FormField
	for _, x := range f.Fields {
		if x.Name == Rows && x.List {
			add("", x.Fields)
			continue
		}
		rest = append(rest, x)
	}
	add("", rest)
	return out
}

// checkText finds what the table of a list with a laid-out form reads and its
// answer does not have: the text is made from the answer.
func (c Command) checkText(f *Form) (missing []string) {
	at := slices.IndexFunc(f.Fields, func(x FormField) bool { return x.Name == Rows })
	if at < 0 {
		return []string{Rows}
	}
	l, rows := c.List, f.Fields[at].Fields
	look := func(in []FormField, path string) {
		if path != "" && !has(in, path) {
			missing = append(missing, path)
		}
	}
	look(rows, l.Key)
	for _, x := range l.Columns {
		for _, path := range []string{x.Field, x.From, x.Note, x.After, x.Lead, x.Else, x.Share, x.Repeats} {
			look(rows, path)
		}
	}
	for _, x := range l.Columns {
		for _, path := range x.Reads {
			look(rows, path)
		}
	}
	for path := range l.FooterWhen {
		look(rows, path)
	}
	for _, e := range l.EmptyBecause {
		look(f.Fields, e.Member)
	}
	if l.Unshown != "" {
		look(f.Fields, OfOtherAccounts)
	}
	return missing
}

// ReadAnswer reads a public answer, or an object of one, into a value of the
// type whose tags describe it: the names and words of the form go back to those
// of the type, and a value that could not be read to the text that says so. So a
// text is laid out from the answer with the type it was made of.
func ReadAnswer(answer json.RawMessage, v any) error {
	f := &Form{Shaped: true}
	fields, err := f.object(reflect.TypeOf(v).Elem(), nil)
	if err != nil {
		return err
	}
	back, err := former(answer, fields, false)
	if err != nil {
		return err
	}
	return json.Unmarshal(back, v)
}

// former is an object, or a list of them, under the names of its type.
func former(raw json.RawMessage, fields []FormField, list bool) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage("null"), nil
	}
	if list {
		var rows []json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, err
		}
		for i, row := range rows {
			var err error
			if rows[i], err = former(row, fields, false); err != nil {
				return nil, err
			}
		}
		return json.Marshal(rows)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	var notRead []string
	_ = json.Unmarshal(m[NotRead], &notRead)
	out := map[string]json.RawMessage{}
	for _, x := range fields {
		v, there := m[x.Name]
		if !there {
			continue
		}
		switch {
		case x.Unread != "" && slices.Contains(notRead, x.Name):
			v, _ = json.Marshal(x.Unread)
		case len(x.Fields) > 0:
			var err error
			if v, err = former(v, x.Fields, x.List); err != nil {
				return nil, err
			}
		case x.Words != nil:
			said := strings.Trim(string(v), `"`)
			for _, from := range slices.Sorted(maps.Keys(x.Words)) {
				if x.Words[from] == said {
					v, _ = json.Marshal(from)
					break
				}
			}
		}
		out[x.From] = v
	}
	return json.Marshal(out)
}
