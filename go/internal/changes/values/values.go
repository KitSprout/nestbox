// Package values reads nestbox's settings keys by name, with their values as
// the settings files write them, and words those values, and Claude Code's, for
// a person.
package values

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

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
	if items, ok := Items(toml); ok {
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

// Items reads a list of texts as the settings files write it.
func Items(toml string) ([]string, bool) {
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
	a, okA := Items(old)
	b, okB := Items(now)
	if okA && okB {
		var parts []string
		if added := Missing(b, a); len(added) > 0 {
			parts = append(parts, "add "+strings.Join(added, ", "))
		}
		if dropped := Missing(a, b); len(dropped) > 0 {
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

// Missing are the items of a that b lacks.
func Missing(a, b []string) []string {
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

// shownMax is how many characters of a value a sentence holds; a longer one stands
// in a row of its own.
const shownMax = 60

// Shown is a Claude Code value in a text that is read line by line: a text without
// its quotes where that is clear, else as JSON writes it, on one line.
func Shown(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return Plain(compactJSON(raw))
	}
	return ShownText(s)
}

// ShownText is a text as Shown gives it: quoted where it reads as another kind of
// value, or as more than one.
func ShownText(s string) string {
	if s == "" || json.Valid([]byte(s)) || strings.TrimSpace(s) != s || strings.Contains(s, ", ") {
		return strconv.Quote(s)
	}
	return Plain(s)
}

// Plain is s, quoted where it holds what does not show, such as a line break.
func Plain(s string) string {
	if strings.ContainsFunc(s, func(r rune) bool { return !strconv.IsPrint(r) }) {
		return strconv.Quote(s)
	}
	return s
}

// Short is a value for a sentence; false when it is too long for one, and then its
// length is said.
func Short(s string) (string, bool) {
	if n := utf8.RuneCountInString(s); n > shownMax {
		return fmt.Sprintf("a value of %d characters", n), false
	}
	return s, true
}

// Names lists items in a sentence: the whole ones that fit, at least one, and how
// many more there are.
func Names(items []string) string { return NamesOf(nil, items) }

// NamesOf is Names with items that stand first and are never counted away.
func NamesOf(first, rest []string) string {
	items := append(slices.Clone(first), rest...)
	out, long := "", 0
	for i, it := range items {
		if long += utf8.RuneCountInString(it) + 2; i > 0 && i >= len(first) && long > shownMax {
			return fmt.Sprintf("%s and %d more", out, len(items)-i)
		}
		if i > 0 {
			out += ", "
		}
		out += it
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
