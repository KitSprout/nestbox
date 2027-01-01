package envelope

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"unicode/utf8"

	"nestbox/internal/decl"
	"nestbox/internal/manifest"
)

// On the command line the fields of a request are options of the same names, with a hyphen
// for each underscore, or one JSON object.

// TypeNamed is the declaration of a type; one without a name for a type there is none of.
func TypeNamed(name string) decl.ProtocolType { return typeOf(name) }

// CommandType is the type of a command's word: that with an underscore for each hyphen.
func CommandType(word string) string { return strings.ReplaceAll(word, "-", "_") }

func commandWord(name string) string { return strings.ReplaceAll(name, "_", "-") }

// optionOf is the option of a field: one that is given once for each text has the word for
// one of them.
func optionOf(name string, t reflect.Type) string {
	if kindOfOption(t) == asTexts {
		name = strings.TrimSuffix(name, "s")
	}
	return commandWord(name)
}

// ownID says whether the id of an envelope is one that whoever writes it has to give: that
// of what it answers.
func ownID(t decl.ProtocolType) bool { return t.AnsweredBy == "" && t.From == decl.ByExtension }

// Options are the options of the command that makes a request of the type.
func Options(t decl.ProtocolType) []decl.Flag {
	var out []decl.Flag
	if ownID(t) {
		out = append(out, decl.Flag{Name: "id", Value: "id", Doc: "the id of what it is about"})
	}
	form := reflect.TypeOf(t.Form)
	for i := range form.NumField() {
		f := form.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		value := optionOf(name, f.Type)
		if one := strings.Fields(f.Tag.Get("one")); len(one) > 0 {
			value = strings.Join(one, "|")
		} else if kindOfOption(f.Type) == asJSON {
			value = "json"
		} else if f.Type.Kind() == reflect.Bool { // given, it is true
			value = ""
		}
		out = append(out, decl.Flag{Name: optionOf(name, f.Type), Value: value, Doc: f.Tag.Get("doc")})
	}
	return out
}

// How the value of an option becomes that of the field.
const (
	asText  = iota
	asTexts // the option is given once for each
	asBare  // a number, true or false
	asJSON
)

func kindOfOption(t reflect.Type) int {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t.Kind() == reflect.String, reflect.PointerTo(t).Implements(unmarshaler) && t.Kind() != reflect.Slice:
		return asText
	case t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.String:
		return asTexts
	case t.Kind() == reflect.Slice, t.Kind() == reflect.Struct, t.Kind() == reflect.Map:
		return asJSON
	}
	return asBare
}

// FromOptions is the request of the type that the options given make, by their names, with
// the id, or the one that the options give where the type needs that.
func FromOptions(typ, id string, given map[string][]string) (Envelope, []byte, *Error) {
	t, fields := typeOf(typ), map[string]json.RawMessage{}
	set := func(name string, v any) { fields[name], _ = plain(v) }
	last := func(v []string) string { return v[len(v)-1] }
	for option, v := range given {
		for _, s := range v {
			if !utf8.ValidString(s) {
				return Envelope{ID: id, Type: typ}, nil, Refuse(BadArguments, "%s is not text in UTF-8", option)
			}
		}
	}
	if ownID(t) {
		if v := given["id"]; len(v) > 0 {
			set("id", last(v))
		}
	}
	form := reflect.TypeOf(t.Form)
	for i := range form.NumField() {
		f := form.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		v := given[optionOf(name, f.Type)]
		if len(v) == 0 {
			continue
		}
		switch kindOfOption(f.Type) {
		case asText:
			set(name, last(v))
		case asTexts:
			set(name, v)
		default:
			if f.Type.Kind() == reflect.Bool && last(v) == "" {
				fields[name] = json.RawMessage("true")
				continue
			}
			fields[name] = json.RawMessage(last(v))
			if !json.Valid(fields[name]) { // the reader says what the field must be
				set(name, last(v))
			}
		}
	}
	return request(t, id, fields)
}

// FromObject is the request of the type whose fields are those of one JSON object. The
// object can have the id too; that it is of the type and of this contract goes without
// saying.
func FromObject(typ, id string, object []byte) (Envelope, []byte, *Error) {
	e := Envelope{Type: typ, ID: id}
	bad := func(format string, a ...any) (Envelope, []byte, *Error) {
		return e, nil, Refuse(BadArguments, format, a...)
	}
	switch object = trimmed(object); {
	case len(object) > ChannelLineMax:
		return bad("the object on standard input is longer than %d bytes", ChannelLineMax)
	case !utf8.Valid(object):
		return bad("standard input is not text in UTF-8")
	case len(object) == 0 || object[0] != '{':
		return bad("without options one JSON object with the fields is read on standard input, and there is none")
	}
	if err := whole(object); err != nil {
		return bad("standard input is not one JSON object: %v", err)
	}
	fields := map[string]json.RawMessage{}
	_ = json.Unmarshal(object, &fields) // whole has read it
	return request(typeOf(typ), id, fields)
}

func trimmed(b []byte) []byte { return []byte(strings.TrimSpace(string(b))) }

// request puts the head to the fields and has the reader judge the whole.
func request(t decl.ProtocolType, id string, fields map[string]json.RawMessage) (Envelope, []byte, *Error) {
	fields["protocol"], _ = plain(manifest.Interface)
	fields["type"], _ = plain(t.Name)
	if raw, ok := fields["id"]; (!ok || isNull(raw)) && !ownID(t) {
		fields["id"], _ = plain(id)
	}
	line, err := plain(fields)
	if err != nil {
		return Envelope{ID: id, Type: t.Name}, nil, Refuse(BadArguments, "%v", errors.Unwrap(err))
	}
	e, refused := Decode(line)
	if e.ID == "" && !ownID(t) {
		e.ID = id
	}
	return e, line, refused
}
