package events

import (
	"fmt"
	"regexp"
	"strings"

	"nestbox/internal/decl"
)

// The two kinds of event: an action event needs the user and stays open
// until its cause clears or someone marks it handled; a record event never
// opens, has no state, and is seen only on query.
const (
	Action = decl.ActionEvent
	Record = decl.RecordEvent
)

// Code is one event code, defined once by the module that owns it and passed
// by value wherever the event is emitted, so a code is never a bare string.
type Code struct {
	name, doc string
	brief     string
	kind      decl.EventKind
	shared    bool
	forms     []Form
	folder    bool
}

var _ decl.Code = (*Code)(nil)

// Option tunes a code's definition.
type Option func(*Code)

// Doc is the code's one-line meaning, shown in the generated reference.
func Doc(s string) Option { return func(c *Code) { c.doc = s } }

// Brief is the event's state in a few words, as the default status shows it
// beside the folder or in the host's event table: never a sentence and
// without what to do. {name} parts are filled from the event's fields
// ("{free_pct}% free (limit {limit_pct}%)").
func Brief(s string) Option { return func(c *Code) { c.brief = s } }

// PerFolder marks a code whose events always belong to a folder: every view
// shows the folder beside the text, so the text never names it.
func PerFolder() Option { return func(c *Code) { c.folder = true } }

// Shared marks a code that more than one module emits.
func Shared() Option { return func(c *Code) { c.shared = true } }

var codeName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Define defines an event code. It is called once per code, at package
// level; a malformed name or kind is a programming error and panics.
func Define(name string, kind decl.EventKind, opts ...Option) *Code {
	if !codeName.MatchString(name) {
		panic(fmt.Sprintf("event code %q: not a lowercase name", name))
	}
	if kind != Action && kind != Record {
		panic(fmt.Sprintf("event code %q: no kind", name))
	}
	c := &Code{name: name, kind: kind}
	for _, o := range opts {
		o(c)
	}
	return c
}

func (c *Code) Name() string         { return c.name }
func (c *Code) Kind() decl.EventKind { return c.kind }
func (c *Code) Doc() string          { return c.doc }
func (c *Code) Shared() bool         { return c.shared }
func (c *Code) Brief() string        { return c.brief }
func (c *Code) OfFolder() bool       { return c.folder }

var reasonCode = regexp.MustCompile(`^[a-z]+(_[a-z]+)+$`)

var briefPart = regexp.MustCompile(`\{([a-z0-9_]+)\}`)

// BriefOf fills a code's short phrase from an event's fields. A field the
// event does not carry leaves its part out; an empty template is the code's
// name in words.
func BriefOf(template, code string, fields map[string]string) string {
	if template == "" {
		return strings.ReplaceAll(code, "_", " ")
	}
	out := briefPart.ReplaceAllStringFunc(template, func(m string) string {
		v := fields[m[1:len(m)-1]]
		if reasonCode.MatchString(v) {
			v = strings.ReplaceAll(v, "_", " ") // a reason code reads as words
		}
		return v
	})
	out = strings.Join(strings.Fields(out), " ")
	out = strings.NewReplacer("( ", "(", " )", ")", "()", "").Replace(out)
	return strings.Trim(strings.Join(strings.Fields(out), " "), " :;,")
}
