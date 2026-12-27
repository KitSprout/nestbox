package docgen

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"nestbox/internal/decl"
)

// jsonIntro says what another program may rely on.
const jsonIntro = "What another program reads from nestbox: the JSON of the queries, `nestbox <command> --json`. A query needs no " +
	"terminal, changes nothing and, but for `usage`, which asks Claude Code, answers from what nestbox holds. " +
	"It runs as the user nestbox runs as, on the same host.\n\n" +
	"- **What stays.** Every answer listed here is an object with `schema`, the version of its form (`logs` gives one object a line, with `v`). `--fields`, where the command takes it, picks the fields of the rows of a list, and leaves the rest of the answer as it is; in an answer that is not a list it picks from the whole, so name `schema` (in `logs`, `v`) there to get it. While that number stays the same, a " +
	"field listed here keeps its name, type and meaning, and fields are only added: ignore one you do not know. A field " +
	"that is not listed here, and the JSON of a command that is not, may change.\n" +
	"- **Words.** A state, reason or code can get new values; treat one you do not know as unknown. The sentences are for " +
	"people and may be worded anew.\n" +
	"- **Times** are in RFC 3339, such as `2026-12-31T09:30:00Z`. A duration is written with its units, such as `10m`, `2160h` or `90d`.\n" +
	"- **Type.** \"or null\": the field is there with no value. \"may be absent\": the field is left out when it has none.\n" +
	"- **Not read.** In `nestbox status`, a value that could not be read is the text `unknown`, whatever the field's type.\n" +
	"- **Failure.** The exit code is not 0, and standard output holds an object with `error`: its `code`, `message` and `exit`. " +
	"An `update run` that prepared a nestbox that needs all services stopped, and failed or was cancelled, has its whole answer instead, with `outcome` and `code` under `nestbox`. " +
	"Exit code 4: nestbox is not running, not installed, did not answer, or is being updated.\n" +
	"- **Lists** that keep growing are cut: `total` counts the rows that match, and `--limit 0` gives all.\n\n" +
	"A field of an object inside another is written with a dot, and `[]` stands for each row of a list."

// jsonForms documents the JSON of every command that declares its form. A
// field without a doc tag is an error, so none is left out by oversight.
func jsonForms(decls []*decl.Decl) (string, error) {
	b := head("JSON for other programs", jsonIntro)
	for _, g := range commandGroups(decls) {
		for _, c := range g.commands {
			if c.JSON == nil {
				continue
			}
			f, err := formOf(c)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(b, "## `nestbox %s --json`\n\n%s\n\n", c.Name, prose(firstSentence(c.Help)))
			if c.JSONNote != "" {
				fmt.Fprintf(b, "%s\n\n", prose(c.JSONNote))
			}
			table(b, []string{"Field", "Type", "Meaning"}, f.rows)
		}
	}
	return strings.TrimRight(b.String(), "\n") + "\n", nil
}

func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, ".;"); i >= 0 {
		s = s[:i]
	}
	return s + "."
}

// form collects the rows of one command's fields.
type form struct {
	rows   [][]string
	fields []field
	own    map[string]bool // the names of the answer's own members
}

// field is one documented field: its path and its type in words.
type field struct{ path, kind string }

func (f *form) add(path, kind, doc string) {
	f.fields = append(f.fields, field{path, kind})
	f.rows = append(f.rows, []string{mono(path), kind, doc})
}

// formOf is the documented form of a command's JSON.
func formOf(c decl.Command) (*form, error) {
	f := &form{own: map[string]bool{}}
	if err := f.object("", reflect.TypeOf(c.JSON), nil); err != nil {
		return nil, fmt.Errorf("the JSON of nestbox %s: %w", c.Name, err)
	}
	cut := c.List != nil && c.List.Limit > 0
	f.shared("truncated", "true or false", "whether rows were left out at the limit", cut)
	f.shared("total", "number", "how many rows match, those left out included", cut)
	f.shared("schema", "number", "the version of this answer's form", !c.JSONLines)
	return f, nil
}

// shared adds a member the command line gives every such answer, unless the
// form names it.
func (f *form) shared(name, kind, doc string, given bool) {
	if given && !f.own[name] {
		f.add(name, kind, doc)
	}
}

// object adds the fields of struct type t under the path before; in holds
// the types it is part of.
func (f *form) object(before string, t reflect.Type, in []reflect.Type) error {
	for _, x := range in {
		if x == t {
			return fmt.Errorf("%s holds itself", t)
		}
	}
	in = append(in, t)
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		name, opts, _ := strings.Cut(sf.Tag.Get("json"), ",")
		switch {
		case name == "-":
			continue
		case sf.Anonymous && name == "":
			if err := f.object(before, sf.Type, in); err != nil {
				return err
			}
			continue
		case !sf.IsExported():
			continue
		}
		doc := sf.Tag.Get("doc")
		if name == "" || doc == "" {
			return fmt.Errorf("%s.%s has no json name or no doc", t, sf.Name)
		}
		kind, inner := kindOf(sf.Type)
		if strings.Contains(opts, "omit") {
			kind = strings.TrimSuffix(kind, " or null") + ", may be absent"
		}
		// The tag is says more than the Go type does: a text that holds a
		// time, or a type whose own JSON writes null.
		if is := sf.Tag.Get("is"); strings.HasSuffix(is, " or null") {
			kind = is
		} else if is != "" {
			kind = strings.Replace(kind, "text", is, 1)
		}
		if before == "" {
			f.own[name] = true
		}
		f.add(before+name, kind, cell(prose(doc)))
		if inner != nil {
			path := before + name
			if strings.HasPrefix(kind, "list") {
				path += "[]"
			}
			if err := f.object(path+".", inner, in); err != nil {
				return err
			}
		}
	}
	return nil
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
	case t.Kind() != reflect.Struct && t.Implements(reflect.TypeFor[json.Marshaler]()):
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

// CheckJSON says which documented fields an answer of the command, or one line
// of it when it prints an object a line, does not give as the document says;
// nil when it gives them all.
func CheckJSON(c decl.Command, answer []byte) error {
	f, err := formOf(c)
	if err != nil {
		return err
	}
	var v any
	if err := json.Unmarshal(answer, &v); err != nil {
		return err
	}
	var wrong []string
	for _, x := range f.fields {
		if c.Name == "status" {
			x.kind = orUnknown + x.kind
		}
		if w := wrongAt(v, strings.Split(x.path, "."), x.kind); w != "" {
			wrong = append(wrong, x.path+": "+w)
		}
	}
	if len(wrong) > 0 {
		return fmt.Errorf("nestbox %s --json: %s", c.Name, strings.Join(wrong, "; "))
	}
	return nil
}

// orUnknown before a type says the value may be the text unknown too.
const orUnknown = "unknown or "

// wrongAt looks at the field the path names within v, in each row of a list
// on the way; a part that is null or absent holds nothing to look at, and is
// judged as a field of its own.
func wrongAt(v any, path []string, kind string) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	name, rows := strings.CutSuffix(path[0], "[]")
	x, given := m[name]
	if len(path) > 1 {
		if !rows {
			return wrongAt(x, path[1:], kind)
		}
		list, _ := x.([]any)
		for _, row := range list {
			if w := wrongAt(row, path[1:], kind); w != "" {
				return w
			}
		}
		return ""
	}
	if !given {
		if strings.HasSuffix(kind, ", may be absent") {
			return ""
		}
		return "missing"
	}
	if !holds(x, strings.TrimSuffix(kind, ", may be absent")) {
		return fmt.Sprintf("%v is not %q", x, kind)
	}
	return ""
}

// holds says whether a value is of the type the document gives in words.
func holds(v any, kind string) bool {
	if k, ok := strings.CutPrefix(kind, orUnknown); ok {
		return v == "unknown" || holds(v, k)
	}
	if k, ok := strings.CutSuffix(kind, " or null"); ok {
		return v == nil || holds(v, k)
	}
	s, isText := v.(string)
	switch {
	case kind == "any":
		return true
	case kind == "time or empty" && s == "" && isText, kind == "time or unknown" && s == "unknown":
		return true
	case strings.HasPrefix(kind, "time"):
		_, err := time.Parse(time.RFC3339, s)
		return isText && err == nil
	case kind == "text":
		return isText
	case kind == "number":
		_, ok := v.(float64)
		return ok
	case kind == "true or false":
		_, ok := v.(bool)
		return ok
	case strings.HasPrefix(kind, "list"):
		list, ok := v.([]any)
		of, typed := strings.CutPrefix(kind, "list of ")
		return ok && (!typed || !slices.ContainsFunc(list, func(x any) bool { return !holds(x, of) }))
	}
	_, ok := v.(map[string]any)
	return ok
}
