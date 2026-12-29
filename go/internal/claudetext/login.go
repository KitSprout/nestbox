package claudetext

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Login is what `claude auth status --json` prints of the login, as it gives
// it. The address and the names are the user's: a caller that keeps or logs
// them takes care of that itself.
type Login struct {
	LoggedIn bool
	// Method is the login's method; HasMethod says that there was a text for it.
	Method                string
	HasMethod             bool
	Ends                  *time.Time // the later end of the window in which the login ends, in UTC; nil when not given
	Email, OrgID, OrgName string     // "" when not given
	// HasEnds and HasAccount say whether the answer has the field of the end, and
	// those that name the account.
	HasEnds, HasAccount Has
}

// Has says whether an answer of Claude Code has something that nestbox reads.
type Has int

const (
	// HasUntold is no verdict: the answer is of a login that has no such thing, or
	// gives the thing as empty.
	HasUntold Has = iota
	HasIt
	HasNot
)

// has is whether an answer has the field: not where it is not there or cannot be
// read, and no verdict where it is there and empty.
func has(doc map[string]json.RawMessage, key string, read bool) Has {
	raw, ok := doc[key]
	switch v := string(bytes.TrimSpace(raw)); {
	case read:
		return HasIt
	case ok && (v == "null" || v == `""`):
		return HasUntold
	}
	return HasNot
}

// Format prints a login without the address and the names, whatever the verb.
func (l Login) Format(f fmt.State, _ rune) {
	fmt.Fprintf(f, "login (logged in: %v, method: %q)", l.LoggedIn, l.Method)
}

// MethodClaudeAI is the method of a login that Remote Control takes.
const MethodClaudeAI = "claude.ai"

// ErrNoLoggedIn says that a status does not tell whether anyone is logged in.
var ErrNoLoggedIn = errors.New("no boolean loggedIn")

// ParseLogin reads the status JSON. Unknown keys are ignored; a missing
// loggedIn is an error. What looks like an e-mail address is masked in an error.
func ParseLogin(out []byte) (Login, error) {
	doc, err := jsonObject(out)
	if err != nil {
		return Login{}, err
	}
	var l Login
	var ok bool
	if l.LoggedIn, ok = boolField(doc, "loggedIn"); !ok {
		return Login{}, ErrNoLoggedIn
	}
	l.Method, l.HasMethod = stringField(doc, "authMethod")
	// Only the later end of the window is in the JSON; the earlier end comes
	// from the text line.
	if v, ok := stringField(doc, "loginExpiresAt"); ok {
		if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(v)); err == nil {
			t = t.UTC()
			l.Ends = &t
		}
	}
	l.Email, _ = stringField(doc, "email")
	l.OrgID, _ = stringField(doc, "orgId")
	l.OrgName, _ = stringField(doc, "orgName")
	if l.LoggedIn && l.Method == MethodClaudeAI {
		l.HasEnds = has(doc, "loginExpiresAt", l.Ends != nil)
		l.HasAccount = has(doc, "email", l.Email != "")
		if org := has(doc, "orgId", l.OrgID != ""); l.HasAccount == HasIt && org != HasIt {
			l.HasAccount = HasUntold // a login need not have an organisation
			if l.OrgName != "" {
				l.HasAccount = org
			}
		}
	}
	return l, nil
}

// jsonObject parses out as one JSON object.
func jsonObject(out []byte) (map[string]json.RawMessage, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(out), &doc); err != nil || doc == nil {
		return nil, fmt.Errorf("not a JSON object: %q", FirstLine(out))
	}
	return doc, nil
}

func boolField(doc map[string]json.RawMessage, key string) (v, ok bool) {
	switch string(bytes.TrimSpace(doc[key])) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

func stringField(doc map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := doc[key]
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

// loginMethodLine begins the first line of `claude auth status --text`.
const loginMethodLine = "Login method:"

// IsLoginText tells whether an output is that of `claude auth status --text`, and
// not an error in its place.
func IsLoginText(text []byte) bool { return bytes.Contains(text, []byte(loginMethodLine)) }

// HasEarlyEnd tells whether what `claude auth status --text` printed of a claude.ai
// login gives the day from which it can end. Without it the text says so only of a
// login whose end is known, as ends says.
func HasEarlyEnd(text []byte, ends bool, loc *time.Location) Has {
	switch early, _ := ParseLoginWindow(string(text), loc); {
	case early != nil:
		return HasIt
	case !ends || !IsLoginText(text):
		return HasUntold
	}
	return HasNot
}

// signInEnds begins the line about the login's end.
const signInEnds = "Sign-in ends:"

// windowPresent finds a line about the login's end, readable or not.
var windowPresent = regexp.MustCompile(`(?mi)^\s*` + signInEnds + `.*$`)

// LoginWindowLine is the line of `claude auth status --text` about the login's
// end, readable or not; ok is false when there is none.
func LoginWindowLine(text []byte) (line []byte, ok bool) {
	line = windowPresent.Find(text)
	return line, line != nil
}

// windowLine finds the line that gives the login's end as a window, with the
// exact later end in brackets when Claude Code adds it.
var windowLine = regexp.MustCompile(`(?mi)^\s*` + signInEnds + `\s*between\s+(.+?)\s+and\s+(.+?)(?:\s*\(([^)]*)\))?\.?\s*$`)

// windowLayouts are the forms of a time the window line may use. A form
// without a zone is read in the host's zone; a form without a time of day
// gives the start of that day for the earlier end (so reminders come early
// rather than late) and the start of the next day for the later end, so the
// window never shrinks.
var windowLayouts = []struct {
	layout  string
	dayOnly bool
}{
	{time.RFC3339Nano, false},
	{"2006-01-02T15:04:05", false},
	{"2006-01-02 15:04:05 MST", false},
	{"2006-01-02 15:04 MST", false},
	{"2006-01-02 15:04:05", false},
	{"2006-01-02 15:04", false},
	{"Jan 2, 2006, 3:04 PM", false},
	{"Jan 2, 2006 3:04 PM", false},
	{"January 2, 2006, 3:04 PM", false},
	{"January 2, 2006 3:04 PM", false},
	{"2006-01-02", true},
	{"Jan 2, 2006", true},
	{"January 2, 2006", true},
	{"Mon, Jan 2, 2006", true},
	{"Mon Jan 2 2006", true},
}

// ParseLoginWindow reads both ends of the window line; nil, nil when there is no
// such line or either end is not a time it knows, or the later end comes
// before the earlier one.
func ParseLoginWindow(text string, loc *time.Location) (earlier, later *time.Time) {
	m := windowLine.FindStringSubmatch(text)
	if m == nil {
		return nil, nil
	}
	e, _, ok1 := parseWindowTime(m[1], loc)
	l, lDay, ok2 := parseWindowTime(m[2], loc)
	if !ok1 || !ok2 {
		return nil, nil
	}
	if lDay {
		l = l.AddDate(0, 0, 1)
	}
	if m[3] != "" {
		if x, xDay, ok := parseWindowTime(m[3], loc); ok && !xDay {
			l = x
		}
	}
	if l.Before(e) {
		return nil, nil
	}
	e, l = e.UTC(), l.UTC()
	return &e, &l
}

func parseWindowTime(s string, loc *time.Location) (t time.Time, dayOnly, ok bool) {
	s = strings.TrimSpace(s)
	for _, f := range windowLayouts {
		if t, err := time.ParseInLocation(f.layout, s, loc); err == nil {
			return t, f.dayOnly, true
		}
	}
	return time.Time{}, false, false
}

// The terminal's escape sequences taken out of the output before the URL is
// looked for: CSI (colours, cursor moves), OSC ended by BEL or ST (a
// hyperlink's target is kept as text), and the two-character ones; an
// unfinished CSI or OSC is left, its ESC ending any URL before it.
var (
	csiSeq = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	oscSeq = regexp.MustCompile(`\x1b\]([^\x07\x1b]*)(?:\x07|\x1b\\)`)
	escSeq = regexp.MustCompile(`\x1b[ -/]*[0-Z\\^-~]`)
	urlRe  = regexp.MustCompile(`https://[A-Za-z0-9\-._~:/?#\[\]@!$&'()*+,;=%]+`)
)

// Plain is out without the terminal's escape sequences.
func Plain(out []byte) []byte {
	t := oscSeq.ReplaceAll(out, []byte(" $1 "))
	t = csiSeq.ReplaceAll(t, nil)
	return escSeq.ReplaceAll(t, nil)
}

// LoginURL is the login URL in what `claude auth login` printed so far: the
// first https URL that names an OAuth authorization ("oauth" or "authorize" in
// it) and is complete (some other character follows it, so the next read cannot
// make it longer), without punctuation that only ends a sentence; "" when there
// is none yet.
func LoginURL(out []byte) string {
	t := Plain(out)
	for _, loc := range urlRe.FindAllIndex(t, -1) {
		if loc[1] >= len(t) {
			continue // it may go on in the next read
		}
		u := strings.TrimRight(string(t[loc[0]:loc[1]]), ".,;:!?'\")]")
		if l := strings.ToLower(u); strings.Contains(l, "oauth") || strings.Contains(l, "authorize") {
			return u
		}
	}
	return ""
}

// emailLike matches a word that may be an e-mail address.
var emailLike = regexp.MustCompile(`[^\s"'<>()\[\]{},;:]+@[^\s"'<>()\[\]{},;:]+`)

// WithoutAddresses is b with "<email>" in the place of anything that looks like
// an e-mail address.
func WithoutAddresses(b []byte) []byte { return emailLike.ReplaceAll(b, []byte("<email>")) }

// FirstLine shortens output for an error message. Anything that looks like
// an e-mail address becomes "<email>": error messages reach logs and
// terminals, where the account's address has no place.
func FirstLine(b []byte) string {
	s := strings.TrimSpace(string(b))
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	s = string(WithoutAddresses([]byte(s)))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
