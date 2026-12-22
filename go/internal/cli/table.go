package cli

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/extension"
)

// command is a declared terminal command with what the command line reads
// from its synopsis.
type command struct {
	decl.Command
	module string
	words  []string
	pos    []positional
	// ext is set for a command of an installed extension: the extension, the
	// command as its manifest declares it, and what each argument is.
	ext        *extension.Installed
	extCommand extension.Command
	argDocs    map[string]string
}

// positional is an argument written <name> in a synopsis; one inside
// brackets may be left out, and one ending in "..." takes the rest.
type positional struct {
	name     string
	optional bool
	rest     bool
}

// table is every declared command and operation, read from the modules'
// declarations.
type table struct {
	cmds []command
	ops  map[string]decl.Op
	// about is what each noun's commands are about, as modules declared it.
	about map[string]string
	// docs is where each extension's documentation is.
	docs map[string]string
}

func newTable(decls []*decl.Decl) *table {
	t := &table{ops: map[string]decl.Op{}, about: map[string]string{}, docs: map[string]string{}}
	for _, d := range decls {
		for _, o := range d.Ops() {
			t.ops[o.Name] = o
		}
	}
	for _, d := range decls {
		for _, n := range d.Nouns() {
			t.about[n.Name] = n.About
		}
		for _, c := range d.Commands() {
			t.cmds = append(t.cmds, command{Command: c, module: d.Module(), words: strings.Fields(c.Name),
				pos: positionals(c)})
		}
	}
	return t
}

// find returns the command whose name is the longest run of words at the
// start of args, and the arguments after it.
func (t *table) find(args []string) (command, []string, bool) {
	var best command
	found := false
	for _, c := range t.cmds {
		if len(c.words) > len(args) || found && len(c.words) <= len(best.words) {
			continue
		}
		match := true
		for i, w := range c.words {
			if args[i] != w {
				match = false
				break
			}
		}
		if match {
			best, found = c, true
		}
	}
	if !found {
		return command{}, nil, false
	}
	return best, args[len(best.words):], true
}

// under lists the commands whose name starts with the given words: what a
// group word such as "changes" or "inbox" stands for.
func (t *table) under(words []string) []command {
	var out []command
	for _, c := range t.cmds {
		if len(c.words) >= len(words) && strings.Join(c.words[:len(words)], " ") == strings.Join(words, " ") {
			out = append(out, c)
		}
	}
	return out
}

// positionals reads the arguments out of a synopsis such as
// "nestbox events ack <id>" or "nestbox inbox read [<id>]". A flag's value
// placeholder is not an argument; one that has an alternative after it
// ("<id> | --folder <name>") is optional.
func positionals(c decl.Command) []positional {
	s := strings.TrimPrefix(c.Synopsis, "nestbox")
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, c.Name)
	valued := map[string]bool{}
	for _, f := range c.Flags {
		if f.Value != "" {
			valued["--"+f.Name] = true
		}
	}
	var out []positional
	depth, skip := 0, false
	toks := strings.Fields(s)
	for i, tok := range toks {
		open := strings.Count(tok, "[")
		bare := strings.Trim(tok, "[]|")
		depth += open
		switch {
		case skip:
			skip = false
		case strings.HasPrefix(bare, "--"):
			skip = valued[bare]
		case strings.HasPrefix(bare, "<") && (strings.HasSuffix(bare, ">") || strings.HasSuffix(bare, ">...")):
			name := strings.TrimSuffix(strings.TrimSuffix(bare, "..."), ">")[1:]
			// An argument with an alternative after it ("<id> | --folder <s>")
			// may be left out when the alternative is given.
			alt := i+1 < len(toks) && toks[i+1] == "|" || strings.HasSuffix(tok, "|")
			out = append(out, positional{name: name, optional: depth > 0 || alt, rest: strings.HasSuffix(bare, "...")})
		}
		depth -= strings.Count(tok, "]")
	}
	return out
}

// field is one member of an operation's arguments type.
type field struct {
	name string
	typ  reflect.Type
}

// fieldsOf reads the members of an operation's arguments type by their JSON
// names.
func fieldsOf(args any) map[string]field {
	out := map[string]field{}
	t := reflect.TypeOf(args)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return out
	}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		if name == "-" {
			continue
		}
		if name == "" {
			name = strings.ToLower(f.Name)
		}
		out[name] = field{name: name, typ: f.Type}
	}
	return out
}

// jsonName turns a command-line name into an argument's JSON name.
func jsonName(s string) string { return strings.ReplaceAll(s, "-", "_") }

var rawType = reflect.TypeOf(json.RawMessage(nil))
var unmarshalerType = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()

// value converts text from the command line to what the argument holds.
// JSON text is taken as JSON, anything else as a string, where the argument
// holds a JSON value.
func value(f field, text string) (any, error) {
	// A pointer field says "not given" by being nil; given on the command
	// line it holds the value, which the JSON makes a pointer again.
	for f.typ.Kind() == reflect.Pointer {
		f.typ = f.typ.Elem()
	}
	if f.typ == rawType || f.typ.Kind() == reflect.Interface {
		if json.Valid([]byte(text)) {
			return json.RawMessage(text), nil
		}
		return text, nil
	}
	if reflect.PointerTo(f.typ).Implements(unmarshalerType) {
		return text, nil
	}
	switch f.typ.Kind() {
	case reflect.String:
		return text, nil
	case reflect.Bool:
		b, err := strconv.ParseBool(text)
		if err != nil {
			return nil, fmt.Errorf("%q is not yes or no", text)
		}
		return b, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%q is not a whole number", text)
		}
		return n, nil
	case reflect.Float32, reflect.Float64:
		n, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, fmt.Errorf("%q is not a number", text)
		}
		return n, nil
	}
	return nil, fmt.Errorf("a value of %s cannot be given on the command line", f.typ)
}

// Check returns every problem of the declared commands as the command line
// sees them: an operation that is not declared, an argument the command's
// synopsis names that its operation's arguments lack, a flag that neither
// selects an operation nor fills an argument. A test of the whole program's
// declarations runs it, so a module's command is caught when it is written.
func Check(decls []*decl.Decl) []error {
	var errs []error
	t := newTable(decls)
	for _, c := range t.cmds {
		if _, local := locals[c.Name]; local || c.Op == "" {
			continue
		}
		op, ok := t.ops[c.Op]
		if !ok {
			errs = append(errs, fmt.Errorf("command %q: operation %q is not declared", c.Name, c.Op))
			continue
		}
		have := fieldsOf(op.Args)
		for _, p := range c.pos {
			if _, ok := have[posField(c, p.name)]; !ok {
				errs = append(errs, fmt.Errorf("command %q: argument <%s> is not a member of the arguments of %s",
					c.Name, p.name, op.Name))
			}
		}
		for _, f := range c.Flags {
			if _, ok := t.ops[c.Op+"_"+jsonName(f.Name)]; ok {
				continue
			}
			if _, ok := have[argName(c, f.Name)]; !ok && f.Name != "json" {
				errs = append(errs, fmt.Errorf("command %q: flag --%s selects no operation and is not a member of the arguments of %s",
					c.Name, f.Name, op.Name))
			}
		}
	}
	return errs
}
