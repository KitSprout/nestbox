package decl

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
)

// Misread is what a field takes that was given something else, in words: "folder takes
// a text, not a number"; false for an error of another sort. What was asked for came
// from a session as often as from a person, and the decoder's own words name the
// program's types.
func Misread(err error) (string, bool) {
	var t *json.UnmarshalTypeError
	if !errors.As(err, &t) {
		return "", false
	}
	field, takes := t.Field, "an object with its fields"
	if field == "" {
		field = "it"
	}
	switch t.Type.Kind() {
	case reflect.String:
		takes = "a text"
	case reflect.Bool:
		takes = "true or false"
	case reflect.Slice, reflect.Array:
		takes = "a list"
	case reflect.Float32, reflect.Float64:
		takes = "a number"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		takes = "a whole number"
	}
	got, which, _ := strings.Cut(t.Value, " ")
	switch got = map[string]string{"string": "a text", "number": "a number", "bool": "true or false", "array": "a list", "object": "an object"}[got]; {
	case got == "":
		got = t.Value
	case which != "": // a number that does not fit is named
		got = which
	}
	return field + " takes " + takes + ", not " + got, true
}
