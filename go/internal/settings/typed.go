package settings

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/decl"
)

// Form is how a key's value is given where a person chooses in a menu.
type Form string

const (
	FormSwitch Form = "switch" // true or false
	FormChoice Form = "choice" // one of the key's choices
	FormItems  Form = "items"  // items in order, on a page of their own
	FormList   Form = "list"   // texts or numbers, typed with commas
	FormTable  Form = "table"  // a table or a list of tables
	FormText   Form = "text"   // anything else, typed
)

// Placed is what a key tells a menu beside its declaration.
type Placed interface {
	// Own is the value the key's own place holds, as TOML text: the folder
	// short's entry for a folder key, else the host's or the rules file; ""
	// when it holds none.
	Own(s *Set, short string) string
	// Under is the value that counts when the key's own place holds none,
	// and whether the host's settings give it rather than the default.
	Under(s *Set) (text string, fromHost bool)
	// Parent is the host's key that gives that value; "" for none.
	Parent() string
	// Form is how the value is given, with the choices it is picked from.
	Form() (Form, []string)
	// Page is the page of a value given as FormItems.
	Page() decl.ListPage
}

// OnPage gives a list whose order counts a page of its own in the settings menu.
func OnPage(p decl.ListPage) Option { return func(b *base) { b.page = p } }

func (b *base) Page() decl.ListPage { return b.page }

// Read reads a value written as its file writes it, "" as the default.
func (k *Key[T]) Read(text string) (T, error) {
	if text == "" {
		return k.defaultValue(), nil
	}
	raw, err := parseValue(text)
	if err != nil {
		return k.defaultValue(), err
	}
	return k.decode(raw)
}

func (k *Key[T]) Own(s *Set, short string) string {
	if k.scope != decl.Folder {
		short = ""
	}
	raw, ok := s.lookup(fileOf(k.scope), short, k.path())
	if !ok {
		return ""
	}
	v, err := k.decode(raw)
	if err != nil {
		return ""
	}
	return k.Text(v)
}

func (k *Key[T]) Under(s *Set) (string, bool) {
	if k.parent == nil {
		return k.Text(k.defaultValue()), false
	}
	_, written := k.parent.WrittenAt(s, "")
	return k.parent.Text(k.parent.Get(s)), written
}

func (k *Key[T]) Parent() string {
	if k.parent == nil {
		return ""
	}
	return k.parent.name
}

func (b *base) Form() (Form, []string) {
	switch {
	case b.page.Op != "":
		return FormItems, nil
	case b.inner == reflect.TypeFor[bool]():
		return FormSwitch, nil
	case b.one && len(b.choices) > 0:
		return FormChoice, b.choices
	case b.inner == reflect.TypeFor[[]string](), b.inner == reflect.TypeFor[[]int]():
		return FormList, nil
	case len(b.choices) > 0:
		return FormChoice, b.choices
	}
	switch b.inner {
	case reflect.TypeFor[string](), reflect.TypeFor[int](), reflect.TypeFor[float64](), reflect.TypeFor[time.Duration]():
		return FormText, nil
	}
	return FormTable, nil
}

// Typed is a value's TOML text as a person types it: a text without its
// quotes, a length of time in its largest whole unit, a list with commas
// between its items, or as it is when that would not read back; "" for none.
func Typed(text string) string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "[") {
		return typedList(text)
	}
	s, err := strconv.Unquote(text)
	if err != nil {
		return text
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return spanText(d)
	}
	return s
}

func typedList(text string) string {
	raw, err := parseValue(text)
	list, ok := raw.([]any)
	if err != nil || !ok {
		return text
	}
	items := make([]string, len(list))
	for i, it := range list {
		switch v := it.(type) {
		case string:
			if v == "" || v != strings.TrimSpace(v) || strings.ContainsAny(v, ",[") {
				return text
			}
			items[i] = v
		case int64:
			items[i] = strconv.FormatInt(v, 10)
		default:
			return text
		}
	}
	return strings.Join(items, ", ")
}

// ParseTyped is ParseText for a value typed as Typed shows it.
func ParseTyped(k decl.Key, typed string) (string, error) {
	p, ok := k.(Placed)
	if !ok || strings.HasPrefix(strings.TrimSpace(typed), "[") {
		return ParseText(k, typed)
	}
	if form, _ := p.Form(); form != FormList {
		return ParseText(k, typed)
	}
	numbers := strings.HasPrefix(k.Values(), "a list of whole numbers")
	var items []string
	for _, it := range strings.Split(typed, ",") {
		if it = strings.TrimSpace(it); it == "" {
			continue
		}
		if _, err := strconv.Atoi(it); err != nil || !numbers {
			b, _ := json.Marshal(it)
			it = string(b)
		}
		items = append(items, it)
	}
	return ParseText(k, "["+strings.Join(items, ", ")+"]")
}

// Quoted is a text as a settings file writes it.
func Quoted(s string) string { return quote(s) }

// TextsOf are the texts of a value that is one text or a list of them, as TOML text.
func TextsOf(text string) []string {
	raw, err := parseValue(text)
	if err != nil {
		return nil
	}
	return textsOf(raw)
}
