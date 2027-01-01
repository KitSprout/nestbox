package textfmt

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"nestbox/internal/pattern"
)

// TimeLayout is how a time is written in text: the host's local time to
// the minute, with its year and without a zone; the host's zone is given
// once, on the host line of the default status.
const TimeLayout = "2006-01-02 15:04"

// Time writes t in zone as text reads it, "2026-12-16 20:57"; the zero time
// is "".
func Time(t time.Time, zone *time.Location) string {
	if t.IsZero() {
		return ""
	}
	if zone == nil {
		zone = time.Local
	}
	return t.In(zone).Format(TimeLayout)
}

// Zone writes the offset of zone at t, "UTC+08:00".
func Zone(t time.Time, zone *time.Location) string {
	if zone == nil {
		zone = time.Local
	}
	_, sec := t.In(zone).Zone()
	sign := '+'
	if sec < 0 {
		sign, sec = '-', -sec
	}
	return fmt.Sprintf("%c%02d:%02d", sign, sec/3600, sec%3600/60)
}

// Span writes a duration for a person to read, in its largest whole unit up
// to days: "3m", "36h", "90d". The settings accept this form; their stored
// form and JSON keep Duration's.
func Span(d time.Duration) string {
	const day = 24 * time.Hour
	switch {
	case d == 0:
		return "0s"
	case d%day == 0:
		return fmt.Sprintf("%dd", d/day)
	}
	return Duration(d)
}

// Measured writes a span that was measured, not configured: its largest
// unit up to days, and the next smaller unit when that is not zero, in
// whole units ("41s", "10h 9m", "2d 3h", "2d"). A configured value keeps its
// own form (Span, Duration).
func Measured(d time.Duration) string {
	units := []struct {
		d    time.Duration
		name string
	}{{24 * time.Hour, "d"}, {time.Hour, "h"}, {time.Minute, "m"}, {time.Second, "s"}}
	d = d.Truncate(time.Second)
	for i, u := range units {
		if d < u.d && u.d != time.Second {
			continue
		}
		out := fmt.Sprintf("%d%s", d/u.d, u.name)
		if i+1 < len(units) {
			if next := d % u.d / units[i+1].d; next > 0 {
				out += fmt.Sprintf(" %d%s", next, units[i+1].name)
			}
		}
		return out
	}
	return "0s"
}

// DiagnosticText is an error's or a warning's sentence as the command line
// prints it: one line, `<what happened>; <what to do>`, lower case where a
// sentence starts (a name such as Claude Code or JSON keeps its case), its
// sentences joined by semicolons, with no final period.
func DiagnosticText(s string) string {
	s = strings.Join(strings.Fields(clean(s)), " ")
	s = strings.TrimSuffix(s, ".")
	s = sentenceBreak().ReplaceAllStringFunc(s, func(m string) string {
		i := strings.Index(m, ". ")
		return m[:i] + "; " + lowerStart(m[i+2:])
	})
	return lowerStart(s)
}

// sentenceBreak is the end of a sentence and the start of the next.
var sentenceBreak = pattern.Late(`[\p{Ll}\d")\]'>]\. \p{Lu}\S*`)

// lowerStart writes the first letter of text in lower case, unless its first
// word is a name that keeps its case: one with a capital after its first
// letter (JSON, PATH, CLAUDE_CONFIG_DIR), Claude, Remote (Control).
func lowerStart(text string) string {
	word, _, _ := strings.Cut(text, " ")
	if word == "" || keepsCase(word) {
		return text
	}
	r, n := utf8.DecodeRuneInString(text)
	return string(unicode.ToLower(r)) + text[n:]
}

func keepsCase(word string) bool {
	switch strings.TrimRight(word, ",:;") {
	case "Claude", "Remote", "I":
		return true
	}
	for _, r := range word[1:] {
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

// Count is a count of things, such as tokens, read at a glance: as it is
// below a thousand, in whole thousands with k below a million (102k), in
// millions with one decimal from there (1.0M).
func Count(n int64) string {
	if n < 1000 {
		return strconv.FormatInt(n, 10)
	}
	if k := (n + 500) / 1000; k < 1000 {
		return strconv.FormatInt(k, 10) + "k"
	}
	tenths := (n + 50000) / 100000
	return fmt.Sprintf("%d.%dM", tenths/10, tenths%10)
}

// Size writes a number of bytes for a person to read, in its largest unit
// of 1024 with the unit: "10 B", "1.5 KB", "120 MB"; one decimal below ten.
func Size(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	for _, unit := range []string{"KB", "MB", "GB", "TB"} {
		v /= 1024
		if v < 1024 || unit == "TB" {
			if v < 10 {
				return fmt.Sprintf("%.1f %s", v, unit)
			}
			return fmt.Sprintf("%.0f %s", v, unit)
		}
	}
	return fmt.Sprintf("%d B", n)
}

// HomePath writes a path under the home folder with "~", as a person
// writes it: "~/backups"; another path, or no home, is left as it is. A path
// written by its real place counts as under a home folder named through a
// link (macOS /tmp is /private/tmp).
func HomePath(p, home string) string {
	if home == "" || home == "/" {
		return p
	}
	if s, ok := underHome(p, home); ok {
		return s
	}
	if real, err := filepath.EvalSymlinks(home); err == nil && real != home {
		if s, ok := underHome(p, real); ok {
			return s
		}
	}
	return p
}

func underHome(p, home string) (string, bool) {
	switch {
	case p == home:
		return "~", true
	case strings.HasPrefix(p, home+"/"):
		return "~" + strings.TrimPrefix(p, home), true
	}
	return "", false
}

// Millis writes how long an operation of the program took, given in
// milliseconds: two decimals under 10 ms, where most are, else whole ones.
func Millis(ms float64) string {
	if ms < 10 {
		return fmt.Sprintf("%.2fms", ms)
	}
	return fmt.Sprintf("%.0fms", ms)
}
