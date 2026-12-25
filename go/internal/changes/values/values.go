// Package values reads nestbox's settings keys by name, with their values as
// the settings files write them, and words those values, and Claude Code's, for
// a person.
package values

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// spanText is a duration as the settings store it, "2160h".
var spanText = regexp.MustCompile(`^[0-9]+[hms]$`)

// Person is a setting's value, as the settings files write it, in the
// form a person reads and types: a text without its quotes, a path under the
// home folder with ~, a duration in its largest whole unit up to days, a list
// as its items in brackets ("[messages]", "[]"); "unset" for an empty text.
func Person(toml string) string {
	toml = strings.TrimSpace(toml)
	if items, ok := listItems(toml); ok {
		return "[" + strings.Join(items, ", ") + "]"
	}
	s, err := strconv.Unquote(toml)
	if err != nil {
		if toml == "" {
			return "unset"
		}
		return toml
	}
	switch {
	case s == "":
		return "unset"
	case spanText.MatchString(s):
		if d, err := settings.ParseDuration(s); err == nil {
			return textfmt.Span(d)
		}
	}
	return Home(s)
}

// Home writes a path under the home folder with ~.
func Home(s string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return s
	}
	return textfmt.HomePath(s, home)
}

// listItems reads a list of texts as the settings files write it.
func listItems(toml string) ([]string, bool) {
	if !strings.HasPrefix(toml, "[") {
		return nil, false
	}
	var items []any
	if json.Unmarshal([]byte(toml), &items) != nil {
		return nil, false
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		if s, ok := it.(string); ok {
			out = append(out, s)
			continue
		}
		b, _ := json.Marshal(it)
		out = append(out, string(b))
	}
	return out, true
}

// Change says what a setting's change does: "host -> folder", or
// for a list the items it adds and drops, "add --beta".
func Change(old, now string) string {
	a, okA := listItems(old)
	b, okB := listItems(now)
	if okA && okB {
		var parts []string
		if added := missing(b, a); len(added) > 0 {
			parts = append(parts, "add "+strings.Join(added, ", "))
		}
		if dropped := missing(a, b); len(dropped) > 0 {
			parts = append(parts, "drop "+strings.Join(dropped, ", "))
		}
		if len(parts) > 0 {
			return strings.Join(parts, "; ")
		}
	}
	return Listed(old) + " -> " + Listed(now)
}

// Listed is a value in a list or a description, where an unset value is
// "-" as in a table.
func Listed(toml string) string {
	if v := Person(toml); v != "unset" {
		return v
	}
	return "-"
}

// missing are the items of a that b lacks.
func missing(a, b []string) []string {
	var out []string
	for _, x := range a {
		found := false
		for _, y := range b {
			found = found || x == y
		}
		if !found {
			out = append(out, x)
		}
	}
	return out
}

// Cell is a Claude Code value as a cell: a text without its quotes,
// anything else as JSON writes it.
func Cell(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return compactJSON(raw)
}

func compactJSON(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Counted is a count with its noun, "1 rule", "3 rules".
func Counted(n int, noun [2]string) string {
	return fmt.Sprintf("%d %s", n, Plural(n, noun[0], noun[1]))
}

// Plural is the word for n things.
func Plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
