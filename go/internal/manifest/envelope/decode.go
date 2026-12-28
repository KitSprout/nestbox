package envelope

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// decode reads the fields of an object into the struct that v points to and
// holds each to its tags. The error names the field; at is the object's own
// place, "" for the envelope.
func decode(raw json.RawMessage, v reflect.Value, at string) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return fmt.Errorf("%s must be an object", at)
	}
	return object(fields, v.Elem(), at)
}

func object(fields map[string]json.RawMessage, v reflect.Value, at string) error {
	t := v.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
			if err := object(fields, v.Field(i), at); err != nil {
				return err
			}
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		place := strings.TrimPrefix(at+"."+name, ".")
		raw, ok := fields[name]
		nulls := takesNull(f)
		if ok && isNull(raw) && !nulls {
			ok = false
		}
		if !ok {
			if f.Tag.Get("need") != "" {
				return fmt.Errorf("%s is missing", place)
			}
			continue
		}
		if err := value(raw, v.Field(i), place, f.Tag); err != nil {
			return err
		}
	}
	return nil
}

var unmarshaler = reflect.TypeFor[json.Unmarshaler]()

// takesNull says whether null in a field means something: in a pointer that is
// always there, and in an OrNull.
func takesNull(f reflect.StructField) bool {
	_, orNull := reflect.Zero(f.Type).Interface().(interface{ Inner() reflect.Type })
	return orNull || f.Type.Kind() == reflect.Pointer && f.Tag.Get("need") != ""
}

// value reads one value into v and holds it to the tags of its field.
func value(raw json.RawMessage, v reflect.Value, at string, tag reflect.StructTag) error {
	t := v.Type()
	if inner, ok := v.Interface().(interface{ Inner() reflect.Type }); ok {
		if !isNull(raw) { // held to its form first
			if err := value(raw, reflect.New(inner.Inner()).Elem(), at, tag); err != nil {
				return err
			}
		}
		return json.Unmarshal(raw, v.Addr().Interface())
	}
	if t.Kind() == reflect.Pointer {
		if isNull(raw) {
			return nil
		}
		p := reflect.New(t.Elem())
		if err := value(raw, p.Elem(), at, tag); err != nil {
			return err
		}
		v.Set(p)
		return nil
	}
	if isNull(raw) {
		return fmt.Errorf("%s must not be null", at)
	}
	if t == reflect.TypeFor[json.RawMessage]() {
		v.SetBytes(bytes.Clone(raw))
		return nil
	}
	if reflect.PointerTo(t).Implements(unmarshaler) {
		if err := json.Unmarshal(raw, v.Addr().Interface()); err != nil {
			return fmt.Errorf("%s: %w", at, err)
		}
		return nil
	}
	switch t.Kind() {
	case reflect.Struct:
		return decode(raw, v.Addr(), at)
	case reflect.Slice:
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil {
			return fmt.Errorf("%s must be a list", at)
		}
		v.Set(reflect.MakeSlice(t, len(list), len(list)))
		for i, one := range list {
			if err := value(one, v.Index(i), fmt.Sprintf("%s[%d]", at, i), tag); err != nil {
				return err
			}
		}
	case reflect.Map:
		var of map[string]json.RawMessage
		if json.Unmarshal(raw, &of) != nil {
			return fmt.Errorf("%s must be an object", at)
		}
		v.Set(reflect.MakeMap(t))
		for k, one := range of {
			x := reflect.New(t.Elem()).Elem()
			if err := value(one, x, at+"."+k, tag); err != nil {
				return err
			}
			v.SetMapIndex(reflect.ValueOf(k), x)
		}
	case reflect.String:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return fmt.Errorf("%s must be text", at)
		}
		if one := strings.Fields(tag.Get("one")); len(one) > 0 && !slices.Contains(one, s) {
			return fmt.Errorf("%s is %q, which is none of %s", at, s, strings.Join(one, ", "))
		}
		if tag.Get("line") != "" && strings.ContainsAny(s, "\n\r") {
			return fmt.Errorf("%s must be one line", at)
		}
		v.SetString(s)
	case reflect.Bool:
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return fmt.Errorf("%s must be true or false", at)
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int64:
		n, err := strconv.ParseInt(string(raw), 10, 64)
		if err != nil {
			return fmt.Errorf("%s must be a whole number", at)
		}
		if lowest, err := strconv.ParseInt(tag.Get("min"), 10, 64); err == nil && n < lowest {
			return fmt.Errorf("%s is %d, less than %d", at, n, lowest)
		}
		v.SetInt(n)
	case reflect.Float64:
		var x float64
		if json.Unmarshal(raw, &x) != nil {
			return fmt.Errorf("%s must be a number", at)
		}
		v.SetFloat(x)
	default:
		return fmt.Errorf("%s: a field of the type %s cannot be read", at, t)
	}
	return nil
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

// whole says why line is not one JSON value alone, in which no object has a name
// twice and every text is one that UTF-8 can hold.
func whole(line []byte) error {
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	if err := names(d, ""); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || err.Error() == "unexpected end of JSON input" {
			return errors.New("it ends in the middle")
		}
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("something stands after its end")
	}
	return halves(line)
}

// names reads one value and refuses a name that stands twice in an object.
func names(d *json.Decoder, at string) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	open, ok := t.(json.Delim)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	for i := 0; d.More(); i++ {
		in := fmt.Sprintf("%s[%d]", at, i)
		if open == '{' {
			k, err := d.Token()
			if err != nil {
				return err
			}
			name, _ := k.(string)
			in = strings.TrimPrefix(at+"."+name, ".")
			if seen[name] {
				return fmt.Errorf("%s stands twice", in)
			}
			seen[name] = true
		}
		if err := names(d, in); err != nil {
			return err
		}
	}
	_, err = d.Token() // its end
	return err
}

// halves refuses a \u escape that is half of a character: JSON lets it stand, and
// no text in UTF-8 can hold it. The line is one JSON value.
func halves(line []byte) error {
	unit := func(i int) (uint64, bool) {
		if i+6 > len(line) || line[i] != '\\' || line[i+1] != 'u' {
			return 0, false
		}
		n, err := strconv.ParseUint(string(line[i+2:i+6]), 16, 16)
		return n, err == nil
	}
	for i := 0; i < len(line); i++ {
		if line[i] != '\\' {
			continue
		}
		n, ok := unit(i)
		if !ok {
			i++ // the character escaped
			continue
		}
		i += 5
		if n < 0xD800 || n > 0xDFFF {
			continue
		}
		low, ok := unit(i + 1)
		if n >= 0xDC00 || !ok || low < 0xDC00 || low > 0xDFFF {
			return fmt.Errorf("\\u%04x is half of a character", n)
		}
		i += 6
	}
	return nil
}
