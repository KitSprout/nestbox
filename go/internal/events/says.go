package events

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/textfmt"
)

// Form is one wording of a code's text: what happened, with its cause where
// known, and what to do ("" when nothing). {name} parts are filled from the
// occurrence's fields; {name:time} reads the field as a time (RFC 3339) and
// writes it as every text writes a time, local and to the minute; {name:path}
// writes a path under the home folder in its ~ form, as every output does; {name:stage}
// writes the stage of a switch in words, to stand after "failed", and {name:words} a code.
// The fields themselves keep the full path.
//
// A text says only what its line does not already show: the folder and the
// host are beside it in every view, so a form never names them, nor the
// code. A command to run is written run '<command>'.
type Form struct {
	Name string
	What string
	ToDo string
}

// Parts are the field names the form fills, in the order they appear.
func (f Form) Parts() []string {
	var out []string
	for _, m := range sayPart.FindAllStringSubmatch(f.What+" "+f.ToDo, -1) {
		out = append(out, m[1])
	}
	return out
}

// Says adds a form of the code's text. The form named "" is the one an
// occurrence gets when it names none.
func Says(form, what, todo string) Option {
	return func(c *Code) { c.forms = append(c.forms, Form{Name: form, What: what, ToDo: todo}) }
}

// Forms are the code's wordings, in the order they were declared.
func (c *Code) Forms() []Form { return c.forms }

// Messages are the code's wordings as every view shows them, each once, with
// <name> in the place of a field's value.
func (c *Code) Messages() []string {
	var out []string
	for _, f := range c.forms {
		if m := sayPart.ReplaceAllString(Compose(f.What, f.ToDo), "<$1>"); !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

var sayPart = regexp.MustCompile(`\{([a-z0-9_]+)(:time|:path|:address|:stage|:words)?\}`)

// Compose fills the form named from fields: what happened and what to do,
// a path under home written in its ~ form, and an address, or a list of them, without
// the names of this host, which are hosts. An unknown form or a part whose
// field is missing is an error of the program that emits it.
func (c *Code) Compose(form string, fields map[string]string, home string, hosts ...string) (what, todo string, err error) {
	for _, f := range c.forms {
		if f.Name != form {
			continue
		}
		if what, err = fill(f.What, fields, home, hosts); err == nil {
			todo, err = fill(f.ToDo, fields, home, hosts)
		}
		if err != nil {
			return "", "", fmt.Errorf("event %s, form %q: %w", c.name, form, err)
		}
		return what, todo, nil
	}
	return "", "", fmt.Errorf("event %s: no form %q", c.name, form)
}

func fill(template string, fields map[string]string, home string, hosts []string) (string, error) {
	var missing []string
	out := sayPart.ReplaceAllStringFunc(template, func(m string) string {
		p := sayPart.FindStringSubmatch(m)
		v, ok := fields[p[1]]
		if !ok {
			missing = append(missing, p[1])
			return m
		}
		switch p[2] {
		case ":time":
			if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
				v = textfmt.Time(t, time.Local)
			}
		case ":path":
			v = textfmt.HomePath(v, home)
		case ":address":
			v = textfmt.AddressList(hosts, v)
		case ":stage":
			v = api.StageFailed(v)
		case ":words":
			v = strings.ReplaceAll(v, "_", " ")
		}
		return v
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("no field %s", strings.Join(missing, ", "))
	}
	return out, nil
}

// Compose is an event's text as every view shows it, one line: what
// happened, then after a colon what to do, `Free disk 9.4% (limit 10%):
// free some space.` With nothing to do it is the first part alone.
func Compose(what, todo string) string {
	what = strings.TrimSuffix(strings.TrimSpace(what), ".")
	todo = strings.TrimSuffix(strings.TrimSpace(todo), ".")
	if todo == "" {
		return what + "."
	}
	return what + ": " + lowerFirst(todo) + "."
}

// Text is the event's text, as Compose writes it.
func (e Event) Text() string { return Compose(e.What, e.ToDo) }

// lowerFirst writes a sentence's first word in lower case when it is an
// ordinary word ("Free", "Run"), so the sentence can follow a colon; a name
// ("Claude", "nestbox", "web") is kept as it is.
func lowerFirst(s string) string {
	word, _, _ := strings.Cut(s, " ")
	if len(word) < 2 || word[0] < 'A' || word[0] > 'Z' || strings.ToLower(word[1:]) != word[1:] {
		return s
	}
	switch word {
	case "Claude", "Remote", "Unraid", "Linux", "macOS":
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}
