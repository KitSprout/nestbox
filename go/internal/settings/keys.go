// Package settings reads nestbox's own settings files: config/host.toml,
// config/folders.toml and config/rules.toml. Each module declares its keys as
// typed values (name, default, scope, whether a change needs confirmation and
// when it takes effect); the registry built from them validates the files,
// sets aside keys this version does not know, lists the difference between
// two versions of the files, and edits one value at a time while keeping
// every other line and comment. A value is read only through its key:
// key.Get(set), or key.For(set, short) for a folder.
package settings

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"nestbox/internal/decl"
)

// File is one of nestbox's settings files.
type File int

const (
	HostFile    File = iota + 1 // host.toml: the host's keys and the entry's
	FoldersFile                 // folders.toml: one [[folder]] entry per listed folder
	RulesFile                   // rules.toml: the inbox rules, written without the rules. prefix
)

var allFiles = []File{HostFile, FoldersFile, RulesFile}

// Name is the file's name in the config folder.
func (f File) Name() string {
	switch f {
	case HostFile:
		return "host.toml"
	case FoldersFile:
		return "folders.toml"
	case RulesFile:
		return "rules.toml"
	}
	return fmt.Sprintf("File(%d)", int(f))
}

func fileOf(s decl.Scope) File {
	switch s {
	case decl.Folder:
		return FoldersFile
	case decl.Rules:
		return RulesFile
	}
	return HostFile
}

// Cap is a value the user may turn off with "off", such as a log cap.
type Cap[T any] struct {
	V   T
	Off bool
}

// On is a cap that is on with the value v; Off is a cap turned off.
func On[T any](v T) Cap[T] { return Cap[T]{V: v} }
func Off[T any]() Cap[T]   { return Cap[T]{Off: true} }

// Opt is a value that may be left unset, such as a start option whose unset
// value leaves Claude Code's own default.
type Opt[T any] struct {
	V   T
	Set bool
}

// Option tunes a key's declaration.
type Option func(*base)

// Doc is the key's one-line meaning, shown in help and the reference.
func Doc(s string) Option { return func(b *base) { b.doc = s } }

// Details is what a reader needs beyond Doc, as decl.Command's Details.
func Details(s string) Option { return func(b *base) { b.details = s } }

// Example is a value of the key as a person types it on the command line,
// quoted as a shell needs it, and what setting it does, in one sentence.
func Example(value, doc string) Option {
	return func(b *base) {
		line := "nestbox settings set " + b.name + " " + value
		if b.scope == decl.Folder {
			line += " --folder notes"
		}
		b.examples = append(b.examples, decl.Example{Line: line, Doc: doc})
	}
}

// Takes replaces the words for what the key takes, for a value whose form
// its type does not tell.
func Takes(s string) Option { return func(b *base) { b.takes = s } }

// Confirm says whether a change needs the user's confirmation; a key
// without this option needs it.
func Confirm(c decl.Confirm) Option { return func(b *base) { b.confirm = c } }

// Effect says when a change takes effect; a key without this option takes
// effect at once.
func Effect(e decl.Effect) Option { return func(b *base) { b.effect = e } }

// Reserved marks a key that is declared and has no effect, with the reason.
func Reserved(why string) Option { return func(b *base) { b.reserved = why } }

// KeptElsewhere marks a key whose value has a place of its own, in none of nestbox's
// files: a file that holds it is refused, naming the command that sets it. What reads
// its value here gets the default; the module that knows the place gives it.
func KeptElsewhere() Option { return func(b *base) { b.elsewhere = true } }

// Elsewhere says that a key's value is kept in none of nestbox's files.
func Elsewhere(k decl.Key) bool {
	s, ok := k.(setting)
	return ok && s.keptElsewhere()
}

// Required marks a key every entry must set (a folder's short name, path).
func Required() Option { return func(b *base) { b.required = true } }

// DefaultText replaces the default's text in help and the reference, for a
// default that is not a plain value ("absent", "none").
func DefaultText(s string) Option { return func(b *base) { b.defText = s } }

// Min and Max bound a number or a duration; on a cap or an optional value
// they bound the value when it is on or set.
func Min[T cmp.Ordered](v T) Option {
	c := check[T](func(x T) error {
		if x < v {
			return fmt.Errorf("must be at least %v", v)
		}
		return nil
	})
	return func(b *base) { c(b); b.min = boundText(v) }
}

func Max[T cmp.Ordered](v T) Option {
	c := check[T](func(x T) error {
		if x > v {
			return fmt.Errorf("must be at most %v", v)
		}
		return nil
	})
	return func(b *base) { c(b); b.max = boundText(v) }
}

// boundText is a bound as Values writes it; "" for a bound of zero time,
// which every duration keeps anyway.
func boundText(v any) string {
	d, ok := v.(time.Duration)
	if !ok {
		return fmt.Sprint(v)
	}
	if d == 0 {
		return ""
	}
	return spanText(d)
}

// OneOf limits a text value, or each item of a list of texts, to choices.
func OneOf(choices ...string) Option {
	return func(b *base) {
		one := func(s string) error {
			if !slices.Contains(choices, s) {
				return fmt.Errorf("%q is not one of %q", s, choices)
			}
			return nil
		}
		b.choices = choices
		switch b.inner {
		case reflect.TypeFor[string]():
			b.checks = append(b.checks, func(v any) error { return one(v.(string)) })
		case reflect.TypeFor[[]string]():
			b.checks = append(b.checks, func(v any) error {
				for _, s := range v.([]string) {
					if err := one(s); err != nil {
						return err
					}
				}
				return nil
			})
		default:
			panic(fmt.Sprintf("settings key %s: choices apply to text, not %v", b.name, b.inner))
		}
	}
}

// Valid adds a check of the key's value; T is the value's type (the inner
// type for a cap or an optional value).
func Valid[T any](f func(T) error) Option { return check(f) }

func check[T any](f func(T) error) Option {
	return func(b *base) {
		if b.inner != reflect.TypeFor[T]() {
			panic(fmt.Sprintf("settings key %s: a check of %v on a value of %v", b.name, reflect.TypeFor[T](), b.inner))
		}
		b.checks = append(b.checks, func(v any) error { return f(v.(T)) })
	}
}

// base is what every key has whatever its type.
type base struct {
	name, doc, reserved, defText string
	details, takes, min, max     string
	choices                      []string
	page                         decl.ListPage
	examples                     []decl.Example
	scope                        decl.Scope
	confirm                      decl.Confirm
	effect                       decl.Effect
	offAllowed, required         bool
	elsewhere                    bool
	one                          bool         // one text stands without a list
	inner                        reflect.Type // the type the checks see
	checks                       []func(any) error
}

func (b *base) Name() string             { return b.name }
func (b *base) Scope() decl.Scope        { return b.scope }
func (b *base) Confirm() decl.Confirm    { return b.confirm }
func (b *base) Effect() decl.Effect      { return b.effect }
func (b *base) Doc() string              { return b.doc }
func (b *base) Details() string          { return b.details }
func (b *base) Examples() []decl.Example { return b.examples }
func (b *base) OffAllowed() bool         { return b.offAllowed }
func (b *base) Reserved() string         { return b.reserved }

// Values says what the key takes, from its type and its checks: the choices,
// or the type with its bounds, and "off" where that turns it off.
func (b *base) Values() string {
	s := b.takes
	switch {
	case s != "":
	case len(b.choices) > 0:
		quoted := make([]string, len(b.choices))
		for i, c := range b.choices {
			quoted[i] = "`" + c + "`"
		}
		last := len(quoted) - 1
		s = strings.Join(quoted[:last], ", ") + " or " + quoted[last]
	default:
		switch b.inner {
		case reflect.TypeFor[bool]():
			s = "`true` or `false`"
		case reflect.TypeFor[int]():
			s = "a whole number"
		case reflect.TypeFor[float64]():
			s = "a number"
		case reflect.TypeFor[time.Duration]():
			s = "a length of time"
		case reflect.TypeFor[string]():
			s = "text"
		case reflect.TypeFor[[]string]():
			s = "a list of texts"
			if b.one {
				s = "a text or a list of texts"
			}
		case reflect.TypeFor[[]int]():
			s = "a list of whole numbers"
		case reflect.TypeFor[[]any]():
			s = "a list of words or tables"
		default:
			s = "a table"
		}
		switch {
		case b.min != "" && b.max != "":
			s += " from " + b.min + " to " + b.max
		case b.min != "":
			s += ", at least " + b.min
		case b.max != "":
			s += ", at most " + b.max
		}
	}
	if b.offAllowed {
		s += ", or `off`"
	}
	return s
}

// codec turns a value as the TOML library decodes it into a typed value and
// back.
type codec[T any] struct {
	decode func(raw any) (T, error)
	encode func(T) any // nil: the value is unset and its line is removed
	// inner gives what the checks see; false when off or unset.
	inner func(T) (any, bool)
}

// Key is one settings key of value type T.
type Key[T any] struct {
	base
	def    T
	defFn  func() T
	c      codec[T]
	parent *Key[T]
}

func newKey[T, I any](name string, def T, scope decl.Scope, c codec[T], opts []Option) *Key[T] {
	k := &Key[T]{base: base{name: name, scope: scope, confirm: decl.Confirmed, effect: decl.Now,
		inner: reflect.TypeFor[I]()}, def: def, c: c}
	for _, o := range opts {
		o(&k.base)
	}
	if v, ok := c.inner(def); ok && !k.required {
		if err := k.runChecks(v); err != nil {
			panic(fmt.Sprintf("settings key %s: the default %v", name, err))
		}
	}
	return k
}

// Default is the default as the reference writes it.
func (k *Key[T]) Default() string {
	switch {
	case k.defText != "":
		return SpanQuoted(k.defText)
	case k.required:
		return "required"
	case k.parent != nil:
		return "[defaults]"
	}
	if t := k.Text(k.def); t != "" {
		return SpanQuoted(t)
	}
	return "unset"
}

// SpanQuoted writes a quoted duration in its largest whole unit up to days
// ("2160h" reads "90d"); any other text stays as it is.
func SpanQuoted(t string) string {
	if in, ok := strings.CutPrefix(t, `"`); ok {
		if d, err := time.ParseDuration(strings.TrimSuffix(in, `"`)); err == nil && d > 0 {
			return `"` + spanText(d) + `"`
		}
	}
	return t
}

// spanText writes a duration in its largest whole unit up to days, the form
// a person reads and ParseDuration accepts: "1d", "36h", "10m".
func spanText(d time.Duration) string {
	for _, u := range []struct {
		d    time.Duration
		name string
	}{{24 * time.Hour, "d"}, {time.Hour, "h"}, {time.Minute, "m"}, {time.Second, "s"}} {
		if d > 0 && d%u.d == 0 {
			return strconv.FormatInt(int64(d/u.d), 10) + u.name
		}
	}
	return d.String()
}

// DefaultFrom makes the default computed when it is read (the host name
// defaults to the hostname); text is how help and the reference write it.
func (k *Key[T]) DefaultFrom(text string, f func() T) *Key[T] {
	if text == "" || f == nil {
		panic(fmt.Sprintf("settings key %s: a computed default needs its text and its function", k.name))
	}
	k.defText, k.defFn = text, f
	return k
}

func (k *Key[T]) defaultValue() T {
	if k.defFn != nil {
		return k.defFn()
	}
	return k.def
}

// Get is the key's value in s: the file's value, else the default. A folder
// key gives its host default here; read a folder's own value with For.
func (k *Key[T]) Get(s *Set) T {
	if k.scope != decl.Folder {
		if raw, ok := s.lookup(fileOf(k.scope), "", k.path()); ok {
			if v, err := k.decode(raw); err == nil {
				return v
			}
		}
	}
	if k.parent != nil {
		return k.parent.Get(s)
	}
	return k.defaultValue()
}

// For is the key's value for the folder short: the folder's own value, else
// the host default it inherits, else the default. For a key that is not
// a folder key it is Get.
func (k *Key[T]) For(s *Set, short string) T {
	if k.scope == decl.Folder {
		if raw, ok := s.lookup(FoldersFile, short, k.path()); ok {
			if v, err := k.decode(raw); err == nil {
				return v
			}
		}
	}
	return k.Get(s)
}

// WrittenAt is the scope of the file part the value For gives comes from:
// the folder's own entry (decl.Folder), the entry's table (decl.Entry) or the
// host's keys (decl.Host, a host default a key inherits included);
// false when no file writes it and the value is the default.
func (k *Key[T]) WrittenAt(s *Set, short string) (decl.Scope, bool) {
	written := func(f File, short string) bool {
		raw, ok := s.lookup(f, short, k.path())
		if !ok {
			return false
		}
		_, err := k.decode(raw)
		return err == nil
	}
	if k.scope == decl.Folder && written(FoldersFile, short) {
		return decl.Folder, true
	}
	if k.scope != decl.Folder && written(fileOf(k.scope), "") {
		return k.scope, true
	}
	if k.parent != nil {
		return k.parent.WrittenAt(s, short)
	}
	return 0, false
}

// Text is v written as a TOML value; "" for an unset value.
func (k *Key[T]) Text(v T) string {
	raw := k.c.encode(v)
	if raw == nil {
		return ""
	}
	s, err := encodeValue(raw)
	if err != nil {
		panic(fmt.Sprintf("settings key %s: %v", k.name, err))
	}
	return s
}

func (k *Key[T]) decode(raw any) (T, error) {
	v, err := k.c.decode(raw)
	if err != nil {
		return v, err
	}
	if in, ok := k.c.inner(v); ok {
		if err := k.runChecks(in); err != nil {
			return v, err
		}
	}
	return v, nil
}

func (b *base) runChecks(v any) error {
	for _, c := range b.checks {
		if err := c(v); err != nil {
			return err
		}
	}
	return nil
}

// path is where the key is written inside its file, or inside a folder's
// entry: rules keys and folder keys drop their first part.
func (b *base) path() string {
	switch b.scope {
	case decl.Folder, decl.Rules:
		if _, rest, ok := cutFirst(b.name); ok {
			return rest
		}
	}
	return b.name
}

// setting is what the registry needs of a key of any type.
type setting interface {
	decl.Key
	path() string
	isRequired() bool
	keptElsewhere() bool
	// canonical checks a raw value and gives its TOML text.
	canonical(raw any) (string, error)
}

func (b *base) isRequired() bool    { return b.required }
func (b *base) keptElsewhere() bool { return b.elsewhere }

func (k *Key[T]) canonical(raw any) (string, error) {
	v, err := k.decode(raw)
	if err != nil {
		return "", err
	}
	return k.Text(v), nil
}

// ParseText reads a value as a person types it (on the command line, say):
// TOML text, or plain text taken as a string, so 24h and "24h" are the same.
// It checks the value against the key and returns its TOML text.
func ParseText(k decl.Key, text string) (string, error) {
	s, ok := k.(setting)
	if !ok {
		return "", fmt.Errorf("settings key %s is not declared through the settings package", k.Name())
	}
	raw, err := parseValue(text)
	if err != nil {
		raw = text
	}
	out, err := s.canonical(raw)
	if _, read := raw.(string); err != nil && !read {
		// What TOML reads as a time or a number may be meant as text, as
		// a text key takes it (backup.schedule 03:00).
		if asText, terr := s.canonical(text); terr == nil {
			return asText, nil
		}
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", k.Name(), err)
	}
	return out, nil
}

// parseValue reads one TOML value written as text.
func parseValue(text string) (any, error) {
	var doc map[string]any
	if _, err := toml.Decode("v = "+text, &doc); err != nil {
		return nil, err
	}
	v, ok := doc["v"]
	if !ok {
		return nil, errors.New("no value")
	}
	return v, nil
}

// ValueJSON is a value written as a settings file writes it as JSON, a list
// or a table included; nil for an empty text, which is no value.
func ValueJSON(text string) json.RawMessage {
	if text == "" {
		return nil
	}
	v, err := parseValue(text)
	if err != nil {
		v = text
	}
	b, _ := json.Marshal(v)
	return b
}

// Key constructors, one per value form. Names are dotted paths as the
// reference writes them; a folder key starts with "folder.", a rules key with
// "rules.", an entry key with "entry.".

func Bool(name string, def bool, scope decl.Scope, opts ...Option) *Key[bool] {
	return newKey[bool, bool](name, def, scope, scalar(decodeBool), opts)
}

func Int(name string, def int, scope decl.Scope, opts ...Option) *Key[int] {
	return newKey[int, int](name, def, scope, scalar(decodeInt), opts)
}

func Float(name string, def float64, scope decl.Scope, opts ...Option) *Key[float64] {
	return newKey[float64, float64](name, def, scope, scalar(decodeFloat), opts)
}

func String(name, def string, scope decl.Scope, opts ...Option) *Key[string] {
	return newKey[string, string](name, def, scope, scalar(decodeString), opts)
}

// Duration is written as text such as "24h"; its default is shown in the
// same form as every value of the key, "60s" as "1m". It must be above zero.
func Duration(name, def string, scope decl.Scope, opts ...Option) *Key[time.Duration] {
	d := mustDuration(name, def)
	k := newKey[time.Duration, time.Duration](name, d, scope, durationCodec(), opts)
	if k.defText == "" {
		// Written as every value of the key is written: "60s" reads "1m".
		k.defText = quote(formatDuration(d))
	}
	return k
}

// DurationOrZero is a duration that may also be 0, written as a number or a
// text, for a wait that can be turned off. A bound is a Valid check that lets 0 by.
func DurationOrZero(name, def string, scope decl.Scope, opts ...Option) *Key[time.Duration] {
	c := durationCodec()
	decode, encode := c.decode, c.encode
	c.decode = func(raw any) (time.Duration, error) {
		if raw == "0" || raw == int64(0) {
			return 0, nil
		}
		if s, ok := raw.(string); ok {
			if d, err := ParseDuration(s); err == nil && d == 0 { // "0s"
				return 0, nil
			}
		}
		return decode(raw)
	}
	c.encode = func(d time.Duration) any {
		if d == 0 {
			return "0"
		}
		return encode(d)
	}
	return newKey[time.Duration, time.Duration](name, mustDuration(name, def), scope, c,
		append([]Option{func(b *base) {
			if b.defText == "" {
				b.defText = quote(formatDuration(mustDuration(name, def)))
			}
		}}, opts...))
}

// Strings is a list of texts; a free-form list (extra start options, the
// blacklists) is not checked item by item unless the declaration asks.
func Strings(name string, def []string, scope decl.Scope, opts ...Option) *Key[[]string] {
	return newKey[[]string, []string](name, def, scope, codec[[]string]{
		decode: listOf(decodeString), encode: func(v []string) any { return toAnyList(v) }, inner: plain[[]string],
	}, opts)
}

// Texts is one text or a list of them, written `"next_turn"` or `["git", "docs"]`; an
// empty list is as none given. With choices a menu has one of them picked.
func Texts(name string, def []string, scope decl.Scope, opts ...Option) *Key[[]string] {
	list := listOf(decodeString)
	k := newKey[[]string, []string](name, def, scope, codec[[]string]{
		decode: func(raw any) ([]string, error) {
			if s, ok := raw.(string); ok {
				return []string{s}, nil
			}
			if _, ok := raw.([]any); !ok {
				return nil, fmt.Errorf("must be text or a list of texts, not %s", typeName(raw))
			}
			return list(raw)
		},
		encode: func(v []string) any {
			if len(v) == 1 {
				return v[0]
			}
			return toAnyList(v)
		},
		inner: plain[[]string],
	}, opts)
	k.one = true
	return k
}

// Items is a list whose items are words (text) or tables, such as a list of
// delivery items written `[{ from = "docs", way = "next_turn" }]`. The
// value is kept as TOML decodes it: each item a string or a map; what an
// item may hold is checked by the declaration's Valid.
func Items(name string, def []any, scope decl.Scope, opts ...Option) *Key[[]any] {
	return newKey[[]any, []any](name, def, scope, codec[[]any]{
		decode: itemList, encode: func(v []any) any { return toAnyList(v) }, inner: plain[[]any],
	}, opts)
}

func itemList(raw any) ([]any, error) {
	var list []any
	switch l := raw.(type) {
	case []any:
		list = l
	case []map[string]any:
		for _, m := range l {
			list = append(list, m)
		}
	default:
		return nil, fmt.Errorf("must be a list, not %s", typeName(raw))
	}
	out := make([]any, 0, len(list))
	for i, e := range list {
		switch e.(type) {
		case string, map[string]any:
			out = append(out, e)
		default:
			return nil, fmt.Errorf("item %d must be a word or a table, not %s", i+1, typeName(e))
		}
	}
	return out, nil
}

func Ints(name string, def []int, scope decl.Scope, opts ...Option) *Key[[]int] {
	return newKey[[]int, []int](name, def, scope, codec[[]int]{
		decode: listOf(decodeInt), encode: func(v []int) any { return toAnyList(v) }, inner: plain[[]int],
	}, opts)
}

// IntOrOff is a number the user may turn off with "off".
func IntOrOff(name string, def Cap[int], scope decl.Scope, opts ...Option) *Key[Cap[int]] {
	k := newKey[Cap[int], int](name, def, scope, capCodec(scalar(decodeInt)), opts)
	k.offAllowed = true
	return k
}

// DurationOrOff is a duration the user may turn off with "off"; def is
// written as the reference writes it, "off" included.
func DurationOrOff(name, def string, scope decl.Scope, opts ...Option) *Key[Cap[time.Duration]] {
	d := Off[time.Duration]()
	if def != offText {
		d = On(mustDuration(name, def))
	}
	k := newKey[Cap[time.Duration], time.Duration](name, d, scope, capCodec(durationCodec()), opts)
	k.offAllowed = true
	if k.defText == "" {
		k.defText = quote(def)
		if def != offText {
			k.defText = quote(formatDuration(d.V))
		}
	}
	return k
}

// OptInt and OptString are values that are unset by default.
func OptInt(name string, scope decl.Scope, opts ...Option) *Key[Opt[int]] {
	return newKey[Opt[int], int](name, Opt[int]{}, scope, optCodec(scalar(decodeInt)), opts)
}

func OptString(name string, scope decl.Scope, opts ...Option) *Key[Opt[string]] {
	return newKey[Opt[string], string](name, Opt[string]{}, scope, optCodec(scalar(decodeString)), opts)
}

// Table is a structured value decoded into T with the TOML library's rules
// (struct fields tagged `toml:"..."`): an inline table, a list of tables, or
// [[name]] blocks. Fields T does not have are ignored.
func Table[T any](name string, def T, scope decl.Scope, opts ...Option) *Key[T] {
	return newKey[T, T](name, def, scope, tableCodec[T](), opts)
}

// OptTable is a structured value that is absent by default.
func OptTable[T any](name string, scope decl.Scope, opts ...Option) *Key[Opt[T]] {
	return newKey[Opt[T], T](name, Opt[T]{}, scope, optCodec(tableCodec[T]()), opts)
}

// Inherit is a folder or entry key whose absent value is the host default
// key parent, such as folder.capacity over defaults.capacity.
func Inherit[T any](name string, scope decl.Scope, parent *Key[T], opts ...Option) *Key[T] {
	k := &Key[T]{base: base{name: name, scope: scope, confirm: parent.confirm, effect: parent.effect,
		offAllowed: parent.offAllowed, inner: parent.inner, checks: slices.Clone(parent.checks),
		takes: parent.takes, min: parent.min, max: parent.max, choices: parent.choices, page: parent.page},
		def: parent.def, defFn: parent.defFn, c: parent.c, parent: parent}
	for _, o := range opts {
		o(&k.base)
	}
	return k
}

// The package's own key: the format version every nestbox settings file
// starts with. It is checked in all three files; the reference lists it once,
// under rules.toml.
var schemaKey = Int("rules.schema", FormatVersion, decl.Rules, Min(1),
	Doc("The format version; the first line of every nestbox settings file."),
	Details("nestbox writes it. Leave it as it is."))

// FormatVersion is the format version of the settings files this version
// reads and writes. A file of an earlier one is converted by a switch of
// versions (Convert).
const FormatVersion = decl.SettingsForm

// Keys are the keys the settings package declares itself.
func Keys() []decl.Key { return []decl.Key{schemaKey} }

const offText = "off"

func plain[T any](v T) (any, bool) { return v, true }

func scalar[T any](decode func(any) (T, error)) codec[T] {
	return codec[T]{decode: decode, encode: func(v T) any { return v }, inner: plain[T]}
}

func capCodec[T any](in codec[T]) codec[Cap[T]] {
	return codec[Cap[T]]{
		decode: func(raw any) (Cap[T], error) {
			if raw == offText {
				return Off[T](), nil
			}
			v, err := in.decode(raw)
			if err != nil {
				return Cap[T]{}, fmt.Errorf("%w, or \"off\"", err)
			}
			return On(v), nil
		},
		encode: func(v Cap[T]) any {
			if v.Off {
				return offText
			}
			return in.encode(v.V)
		},
		inner: func(v Cap[T]) (any, bool) { return v.V, !v.Off },
	}
}

func optCodec[T any](in codec[T]) codec[Opt[T]] {
	return codec[Opt[T]]{
		decode: func(raw any) (Opt[T], error) {
			v, err := in.decode(raw)
			return Opt[T]{V: v, Set: err == nil}, err
		},
		encode: func(v Opt[T]) any {
			if !v.Set {
				return nil
			}
			return in.encode(v.V)
		},
		inner: func(v Opt[T]) (any, bool) { return v.V, v.Set },
	}
}

func durationCodec() codec[time.Duration] {
	return codec[time.Duration]{
		decode: func(raw any) (time.Duration, error) {
			s, ok := raw.(string)
			if !ok {
				return 0, fmt.Errorf("must be a duration such as \"24h\", not %s", typeName(raw))
			}
			d, err := ParseDuration(s)
			if err != nil {
				return 0, fmt.Errorf("%q is not a duration such as \"24h\"", s)
			}
			if d <= 0 {
				return 0, fmt.Errorf("%q must be longer than zero", s)
			}
			return d, nil
		},
		encode: func(d time.Duration) any { return formatDuration(d) },
		inner:  plain[time.Duration],
	}
}

func tableCodec[T any]() codec[T] {
	return codec[T]{
		decode: func(raw any) (T, error) {
			var out struct {
				V T `toml:"v"`
			}
			if _, ok := raw.(map[string]any); !ok {
				if _, ok := raw.([]map[string]any); !ok {
					return out.V, fmt.Errorf("must be a table or a list of tables, not %s", typeName(raw))
				}
			}
			var b bytes.Buffer
			if err := toml.NewEncoder(&b).Encode(map[string]any{"v": raw}); err != nil {
				return out.V, err
			}
			if _, err := toml.Decode(b.String(), &out); err != nil {
				return out.V, fmt.Errorf("does not fit: %v", err)
			}
			return out.V, nil
		},
		encode: func(v T) any {
			var b bytes.Buffer
			if err := toml.NewEncoder(&b).Encode(struct {
				V T `toml:"v"`
			}{v}); err != nil {
				panic(err)
			}
			var doc map[string]any
			if _, err := toml.Decode(b.String(), &doc); err != nil {
				panic(err)
			}
			return doc["v"]
		},
		inner: plain[T],
	}
}

func decodeBool(raw any) (bool, error) {
	if b, ok := raw.(bool); ok {
		return b, nil
	}
	return false, fmt.Errorf("must be true or false, not %s", typeName(raw))
}

func decodeInt(raw any) (int, error) {
	if n, ok := raw.(int64); ok {
		return int(n), nil
	}
	return 0, fmt.Errorf("must be a whole number, not %s", typeName(raw))
}

func decodeFloat(raw any) (float64, error) {
	switch x := raw.(type) {
	case float64:
		return x, nil
	case int64:
		return float64(x), nil
	}
	return 0, fmt.Errorf("must be a number, not %s", typeName(raw))
}

func decodeString(raw any) (string, error) {
	if s, ok := raw.(string); ok {
		return s, nil
	}
	return "", fmt.Errorf("must be text, not %s", typeName(raw))
}

func listOf[T any](item func(any) (T, error)) func(any) ([]T, error) {
	return func(raw any) ([]T, error) {
		l, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("must be a list, not %s", typeName(raw))
		}
		out := make([]T, 0, len(l))
		for i, e := range l {
			v, err := item(e)
			if err != nil {
				return nil, fmt.Errorf("item %d %w", i+1, err)
			}
			out = append(out, v)
		}
		return out, nil
	}
}

func toAnyList[T any](v []T) any {
	out := make([]any, len(v))
	for i, e := range v {
		out[i] = e
	}
	return out
}

func typeName(raw any) string {
	switch raw.(type) {
	case string:
		return "text"
	case int64:
		return "a whole number"
	case float64:
		return "a number"
	case bool:
		return "true or false"
	case []any:
		return "a list"
	case map[string]any:
		return "a table"
	case []map[string]any:
		return "a list of tables"
	}
	return fmt.Sprintf("%T", raw)
}

func mustDuration(name, s string) time.Duration {
	d, err := ParseDuration(s)
	if err != nil || d <= 0 {
		panic(fmt.Sprintf("settings key %s: the default %q is not a duration", name, s))
	}
	return d
}

// formatDuration writes d in its largest whole unit, as a person would:
// "24h", "90m", "45s"; anything finer as Go writes it.
func formatDuration(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d%time.Second == 0:
		return fmt.Sprintf("%ds", d/time.Second)
	}
	return d.String()
}

func quote(s string) string { return quoteTOML(s) }

// ParseDuration reads a duration as Go writes one, with days ("90d",
// "1d12h") accepted as well, the form text shows a duration in.
func ParseDuration(s string) (time.Duration, error) {
	head, rest, ok := strings.Cut(s, "d")
	if !ok {
		return time.ParseDuration(s)
	}
	n, err := strconv.ParseInt(head, 10, 64)
	if err != nil || n < 0 || head == "" || strings.HasPrefix(head, "+") {
		return 0, fmt.Errorf("time: invalid duration %q", s)
	}
	d := time.Duration(n) * 24 * time.Hour
	if rest == "" {
		return d, nil
	}
	more, err := time.ParseDuration(rest)
	if err != nil {
		return 0, fmt.Errorf("time: invalid duration %q", s)
	}
	return d + more, nil
}
