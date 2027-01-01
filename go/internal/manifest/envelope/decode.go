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
	"unicode/utf8"
)

// quoteMax is the most characters of what came that a refusal repeats.
const quoteMax = 40

// quoted is a text from outside as a refusal repeats it.
func quoted(s string) string { return strconv.Quote(short(s)) }

func short(s string) string {
	if len(s) <= quoteMax {
		return s
	}
	n := 0
	for i := range s {
		if n++; n > quoteMax {
			return s[:i] + "..."
		}
	}
	return s
}

// placed is what is wrong with a field, at its place in the envelope. The place is
// put together only where something is wrong, from the inside out.
type placed struct {
	at  string
	why string // follows the place
}

func (p *placed) Error() string { return strings.TrimPrefix(p.at, ".") + p.why }

func wrong(why string, a ...any) error { return &placed{why: " " + fmt.Sprintf(why, a...)} }

// within puts a step before the place of err: .name of a field, [3] of a list's
// member.
func within(step string, err error) error {
	var p *placed
	if errors.As(err, &p) {
		p.at = short(step) + p.at
		return p
	}
	return &placed{at: step, why: ": " + err.Error()}
}

// decode reads the fields of an object into the struct that v points to and
// holds each to its tags. The error names the field.
func decode(raw json.RawMessage, v reflect.Value) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return wrong("must be an object")
	}
	return object(fields, v.Elem())
}

func object(fields map[string]json.RawMessage, v reflect.Value) error {
	t := v.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
			if err := object(fields, v.Field(i)); err != nil {
				return err
			}
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		raw, ok := fields[name]
		if ok && isNull(raw) && !takesNull(f) {
			ok = false
		}
		if !ok {
			if f.Tag.Get("need") != "" {
				return within("."+name, wrong("is missing"))
			}
			continue
		}
		if err := value(raw, v.Field(i), f.Tag); err != nil {
			return within("."+name, err)
		}
	}
	return nil
}

var unmarshaler = reflect.TypeFor[json.Unmarshaler]()

// orNull is an OrNull of any type.
type orNull interface {
	Inner() reflect.Type
}

// takesNull says whether null in a field means something: in a pointer that is
// always there, and in an OrNull.
func takesNull(f reflect.StructField) bool {
	return f.Type.Implements(reflect.TypeFor[orNull]()) || f.Type.Kind() == reflect.Pointer && f.Tag.Get("need") != ""
}

// value reads one value into v and holds it to the tags of its field.
func value(raw json.RawMessage, v reflect.Value, tag reflect.StructTag) error {
	t := v.Type()
	if inner, ok := v.Interface().(orNull); ok {
		v.FieldByName("Given").SetBool(true)
		if isNull(raw) {
			return nil
		}
		p := reflect.New(inner.Inner())
		if err := value(raw, p.Elem(), tag); err != nil {
			return err
		}
		v.FieldByName("Value").Set(p)
		return nil
	}
	if t.Kind() == reflect.Pointer {
		if isNull(raw) {
			return nil
		}
		p := reflect.New(t.Elem())
		if err := value(raw, p.Elem(), tag); err != nil {
			return err
		}
		v.Set(p)
		return nil
	}
	if isNull(raw) {
		return wrong("must not be null")
	}
	if t == reflect.TypeFor[json.RawMessage]() {
		v.SetBytes(bytes.Clone(raw))
		return nil
	}
	if reflect.PointerTo(t).Implements(unmarshaler) {
		if err := json.Unmarshal(raw, v.Addr().Interface()); err != nil {
			return fmt.Errorf("%w", err)
		}
		return nil
	}
	switch t.Kind() {
	case reflect.Struct:
		return decode(raw, v.Addr())
	case reflect.Slice:
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil {
			return wrong("must be a list")
		}
		v.Set(reflect.MakeSlice(t, len(list), len(list)))
		for i, one := range list {
			if err := value(one, v.Index(i), tag); err != nil {
				return within(fmt.Sprintf("[%d]", i), err)
			}
		}
	case reflect.Map:
		var of map[string]json.RawMessage
		if json.Unmarshal(raw, &of) != nil {
			return wrong("must be an object")
		}
		v.Set(reflect.MakeMap(t))
		for k, one := range of {
			x := reflect.New(t.Elem()).Elem()
			if err := value(one, x, tag); err != nil {
				return within("."+k, err)
			}
			v.SetMapIndex(reflect.ValueOf(k), x)
		}
	case reflect.String:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return wrong("must be text")
		}
		if one := strings.Fields(tag.Get("one")); len(one) > 0 && !slices.Contains(one, s) {
			return wrong("is %s, which is none of %s", quoted(s), strings.Join(one, ", "))
		}
		if tag.Get("line") != "" && strings.ContainsAny(s, "\n\r") {
			return wrong("must be one line")
		}
		v.SetString(s)
	case reflect.Bool:
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return wrong("must be true or false")
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int64:
		n, err := strconv.ParseInt(string(raw), 10, 64)
		if err != nil {
			return wrong("must be a whole number")
		}
		if lowest, err := strconv.ParseInt(tag.Get("min"), 10, 64); err == nil && n < lowest {
			return wrong("is %d, less than %d", n, lowest)
		}
		v.SetInt(n)
	case reflect.Float64:
		var x float64
		if json.Unmarshal(raw, &x) != nil {
			return wrong("must be a number")
		}
		v.SetFloat(x)
	default:
		return wrong("has the type %s, which cannot be read", t)
	}
	return nil
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

// depthMax is the most objects and lists that may stand inside one another.
const depthMax = 64

// whole says why line is not one JSON value alone, in which no object has a name
// twice and every text is one that UTF-8 can hold.
func whole(line []byte) error {
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	if err := names(d, 0); err != nil {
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
func names(d *json.Decoder, depth int) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	open, ok := t.(json.Delim)
	if !ok {
		return nil
	}
	if depth++; depth > depthMax {
		return fmt.Errorf("more than %d objects and lists stand inside one another", depthMax)
	}
	seen := map[string]bool{}
	for i := 0; d.More(); i++ {
		name := ""
		if open == '{' {
			k, err := d.Token()
			if err != nil {
				return err
			}
			if name, _ = k.(string); seen[name] {
				return within("."+name, wrong("stands twice"))
			}
			seen[name] = true
		}
		if err := names(d, depth); err != nil {
			var p *placed
			switch {
			case !errors.As(err, &p):
				return err
			case open == '{':
				return within("."+name, err)
			}
			return within(fmt.Sprintf("[%d]", i), err)
		}
	}
	_, err = d.Token() // its end
	return err
}

// idIn is the id of a line that was refused as a whole, where it begins with an
// object that has one id; "" where it does not.
func idIn(line []byte) string {
	d := json.NewDecoder(bytes.NewReader(line))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return ""
	}
	id, ids := "", 0
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return ""
		}
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return ""
		}
		if k == "id" {
			ids++
			if json.Unmarshal(v, &id) != nil {
				return ""
			}
		}
	}
	if _, err := d.Token(); err != nil || ids != 1 || utf8.RuneCountInString(id) > idMax {
		return ""
	}
	return id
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
