package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"nestbox/internal/cli/console"
	"nestbox/internal/decl"
)

func parse(r *console.Run, c console.Command, rest []string) (console.Parsed, error) {
	p := console.Parsed{Flags: map[string][]string{}}
	byName := map[string]decl.Flag{}
	for _, f := range c.Flags {
		byName[f.Name] = f
	}
	// value reads the value of an option written --name value or --name=value.
	value := func(i *int, name, val string, has bool, placeholder string) (string, error) {
		switch {
		case has:
			return val, nil
		case *i+1 < len(rest):
			*i++
			return rest[*i], nil
		}
		return "", fmt.Errorf("option --%s needs a value: --%s <%s>", name, name, placeholder)
	}
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		name, val, has := "", "", false
		if strings.HasPrefix(a, "--") && len(a) > 2 {
			name, val, has = strings.Cut(a[2:], "=")
		}
		switch {
		case a == "--":
			p.Args = append(p.Args, rest[i+1:]...)
			return p, nil
		case a == "-h" || a == "--help":
			p.Help = true
		case a == "--json":
			r.JSON = true
		case a == "--plain":
			// read before the command is found, by streams
		case a == "--verbose" && takesVerbose(c.Command):
			r.Verbose = true
			if shortFlag(c, "v") != nil {
				p.Flags["v"] = append(p.Flags["v"], "")
			}
		case a == "-q" && c.List != nil:
			r.Quiet = true
		case name == "fields" && takesFields(c.Command):
			v, err := value(&i, name, val, has, "a,b,c")
			if err != nil {
				return p, err
			}
			r.Fields = strings.Split(v, ",")
		case name == "limit" && c.List != nil && c.List.Limit > 0:
			v, err := value(&i, name, val, has, "n")
			if err != nil {
				return p, err
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return p, fmt.Errorf("option --limit: %q is not a whole number, 0 or more (0 for no cap)", v)
			}
			r.Limit = n
		case len(a) == 2 && a[0] == '-' && a[1] != '-' && shortFlag(c, a[1:]) != nil:
			p.Flags[a[1:]] = append(p.Flags[a[1:]], "")
			r.Verbose = r.Verbose || a == "-v" && takesVerbose(c.Command)
		case name != "":
			f, ok := byName[name]
			if !ok || f.Short {
				return p, fmt.Errorf("unknown option --%s", name)
			}
			switch {
			case f.Value == "" && has:
				return p, fmt.Errorf("option --%s takes no value", name)
			case f.Value == "":
				p.Flags[name] = append(p.Flags[name], "")
			default:
				v, err := value(&i, name, val, has, f.Value)
				if err != nil {
					return p, err
				}
				p.Flags[name] = append(p.Flags[name], v)
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			return p, fmt.Errorf("unknown option %s", a)
		default:
			p.Args = append(p.Args, a)
		}
	}
	return p, nil
}

// shortFlag finds the one-letter option of a command.
func shortFlag(c console.Command, letter string) *decl.Flag {
	for i := range c.Flags {
		if c.Flags[i].Short && c.Flags[i].Name == letter {
			return &c.Flags[i]
		}
	}
	return nil
}

// request chooses the operation of a command and builds its arguments from
// the command line: a switch or a flag that names an operation (update
// --now, operation update_run) goes to that operation; other flags and the
// arguments of the synopsis fill the operation's arguments by their names.
func request(r *console.Run, c console.Command, p console.Parsed) (decl.Op, any, error) {
	op := r.Table.Ops[c.Op]
	chosen := ""
	for name := range p.Flags {
		if _, ok := r.Table.Ops[c.Op+"_"+console.JSONName(name)]; ok {
			if chosen != "" {
				return op, nil, fmt.Errorf("options --%s and --%s cannot be used together", chosen, name)
			}
			chosen = name
		}
	}
	if chosen != "" {
		op = r.Table.Ops[c.Op+"_"+console.JSONName(chosen)]
	}
	about := "" // the option that makes the command one about something else
	for _, f := range c.Flags {
		if _, given := p.Flags[f.Name]; given && f.Op != "" {
			op, c.ArgFields, about = r.Table.Ops[f.Op], f.ArgFields, f.Name
		}
	}
	have := fieldsOf(op.Args)
	vals := map[string]any{}
	for name, v := range c.Gives {
		vals[name] = v
	}
	put := func(f field, texts []string, slice bool) error {
		if f.typ == itemsType { // the option is given once for each
			items := make([]any, len(texts))
			for i, text := range texts {
				items[i], _ = value(field{typ: rawType}, text)
			}
			setIn(vals, f.name, items)
			return nil
		}
		if slice || f.typ.Kind() == reflect.Slice && f.typ != rawType {
			setIn(vals, f.name, append([]string(nil), texts...))
			return nil
		}
		v, err := value(f, texts[len(texts)-1])
		if err != nil {
			return err
		}
		setIn(vals, f.name, v)
		return nil
	}
	gave := map[string]string{} // the member that a switch gave a value: the switch
	for _, name := range slices.Sorted(maps.Keys(p.Flags)) {
		if fullList(c, name) {
			continue
		}
		texts := p.Flags[name]
		f, ok := have[argName(c, name)]
		if !ok {
			if name == chosen {
				continue
			}
			if about != "" {
				return op, nil, fmt.Errorf("option --%s does not go with --%s", name, about)
			}
			return op, nil, fmt.Errorf("this nestbox does not serve option --%s", name)
		}
		if gives := flagGives(c, name); gives != "" {
			if other := gave[f.name]; other != "" {
				return op, nil, fmt.Errorf("options --%s and --%s cannot be used together", other, name)
			}
			vals[f.name], gave[f.name] = gives, name
			continue
		}
		if console.FlagValue(c, name) == "" {
			vals[f.name] = true
			continue
		}
		if err := put(f, texts, false); err != nil {
			return op, nil, fmt.Errorf("option --%s: %v", name, err)
		}
	}
	if r.JSON && c.JSONArg != "" {
		if _, ok := have[c.JSONArg]; ok {
			vals[c.JSONArg] = true
		}
	}
	if c.List != nil && c.List.LimitArg {
		if _, ok := have["limit"]; ok {
			if n := r.Cut(c.List); n > 0 {
				vals["limit"] = n
			}
		}
	}
	args := p.Args
	given := false // the argument before
	for _, ps := range c.Pos {
		if len(args) == 0 {
			if ps.Optional && !(ps.With && given) {
				given = false
				continue
			}
			return op, nil, fmt.Errorf("missing <%s>", ps.Name)
		}
		f, ok := have[posField(c, ps.Name)]
		if !ok {
			return op, nil, fmt.Errorf("this nestbox does not serve <%s> for %s", ps.Name, c.Name)
		}
		if ps.Rest {
			if err := put(f, args, true); err != nil {
				return op, nil, err
			}
			args = nil
			break
		}
		if err := put(f, args[:1], false); err != nil {
			return op, nil, fmt.Errorf("<%s>: %v", ps.Name, err)
		}
		args, given = args[1:], true
	}
	if len(args) > 0 {
		return op, nil, fmt.Errorf("unexpected argument %q", args[0])
	}
	if len(vals) == 0 {
		return op, nil, nil
	}
	return op, vals, nil
}

// fullList says that an option is the -v of a list whose full text has more columns:
// it is for the text alone, and nothing is asked of the operation.
func fullList(c console.Command, option string) bool {
	return option == "v" && c.List != nil && c.List.HasFull()
}

// posField is the member of an operation's arguments a positional argument
// fills: the one its declaration names, else its own name.
func posField(c console.Command, name string) string {
	if f, ok := c.ArgFields[name]; ok {
		return f
	}
	return console.JSONName(name)
}

// argName is the member of an operation's arguments an option fills: the one
// its declaration names, else its own name with dashes read as underscores.
func argName(c console.Command, name string) string {
	for _, f := range c.Flags {
		if f.Name == name && f.Field != "" {
			return f.Field
		}
	}
	return console.JSONName(name)
}

// flagGives is the value that a switch stands for; "" for one that is on or off.
func flagGives(c console.Command, name string) string {
	for _, f := range c.Flags {
		if f.Name == name {
			return f.Gives
		}
	}
	return ""
}

// setIn sets a member by its name, one inside another by both names with a dot
// between them.
func setIn(vals map[string]any, name string, v any) {
	outer, inner, inside := strings.Cut(name, ".")
	if !inside {
		vals[name] = v
		return
	}
	in, ok := vals[outer].(map[string]any)
	if !ok {
		in = map[string]any{}
		vals[outer] = in
	}
	setIn(in, inner, v)
}

// field is one member of an operation's arguments type.
type field struct {
	name string
	typ  reflect.Type
}

// fieldsOf reads the members of an operation's arguments type by their JSON
// names; those of an object in it stand beside it, after its name and a dot.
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
		if inner := f.Type; inner.Kind() == reflect.Pointer && inner.Elem().Kind() == reflect.Struct && !inner.Implements(unmarshalerType) {
			for n, x := range fieldsOf(reflect.Zero(inner.Elem()).Interface()) {
				out[name+"."+n] = field{name: name + "." + n, typ: x.typ}
			}
		}
	}
	return out
}

var itemsType = reflect.TypeOf(decl.Items(nil))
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
	t := console.NewTable(decls)
	for _, c := range t.Cmds {
		if _, local := locals[c.Name]; local || c.Op == "" {
			continue
		}
		op, ok := t.Ops[c.Op]
		if !ok {
			errs = append(errs, fmt.Errorf("command %q: operation %q is not declared", c.Name, c.Op))
			continue
		}
		have := fieldsOf(op.Args)
		for _, f := range c.Flags {
			if f.Op == "" {
				continue
			}
			other := fieldsOf(t.Ops[f.Op].Args)
			for _, p := range c.Pos {
				if _, ok := other[posField(console.Command{Command: decl.Command{ArgFields: f.ArgFields}}, p.Name)]; !ok {
					errs = append(errs, fmt.Errorf("command %q: with --%s argument <%s> is not a member of the arguments of %s", c.Name, f.Name, p.Name, f.Op))
				}
			}
			maps.Copy(other, have)
			have = other
		}
		for _, p := range c.Pos {
			if _, ok := have[posField(c, p.Name)]; !ok {
				errs = append(errs, fmt.Errorf("command %q: argument <%s> is not a member of the arguments of %s",
					c.Name, p.Name, op.Name))
			}
		}
		for name := range c.Gives {
			if _, ok := have[name]; !ok {
				errs = append(errs, fmt.Errorf("command %q: it gives %s, which is not a member of the arguments of %s", c.Name, name, op.Name))
			}
		}
		for _, f := range c.Flags {
			if _, ok := t.Ops[c.Op+"_"+console.JSONName(f.Name)]; ok {
				continue
			}
			if _, ok := have[argName(c, f.Name)]; !ok && f.Name != "json" && !fullList(c, f.Name) {
				errs = append(errs, fmt.Errorf("command %q: flag --%s selects no operation and is not a member of the arguments of %s",
					c.Name, f.Name, op.Name))
			}
		}
	}
	return errs
}
