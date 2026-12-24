package claudecli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"nestbox/internal/logx"
)

// MethodClaudeAI is the login method Remote Control needs.
const MethodClaudeAI = "claude.ai"

// Auth is the login state `claude auth status` reports. The account is known
// by the hashes of its e-mail address and its organisation's id; Owner says
// whose it is in plain words.
type Auth struct {
	LoggedIn bool
	Method   string // authMethod; Remote Control needs MethodClaudeAI
	// Earlier and Later are the two ends of the window in which the login
	// ends, as Claude Code gives it; nil when unknown.
	Earlier, Later *time.Time
	// EmailHash and OrgHash are the hex SHA-256 of the e-mail address
	// (trimmed, lower case) and of the organisation id; "" when not given.
	EmailHash, OrgHash string
	Owner              Owner
}

// Owner is whose a login is, as Claude Code gives it, each "" when it does
// not. It is for the report of the host alone; everything else goes by the
// hashes.
type Owner struct {
	Email        logx.Secret // no log line shows it
	Organization string      // its name
	Plan         string      // subscriptionType, such as max
	PlanTier     string      // planTier
}

// Valid reports whether the login is one Remote Control can use: logged in
// with claude.ai.
func (a Auth) Valid() bool { return a.LoggedIn && a.Method == MethodClaudeAI }

// Account names the login's account and tells nothing of it; "" when no
// address was given. One address can have an account of its own and one in an
// organisation, each with a quota of its own, so the name is made of both.
func (a Auth) Account() string {
	if a.EmailHash == "" || a.OrgHash == "" {
		return a.EmailHash
	}
	return hash(a.EmailHash + a.OrgHash)
}

// Login runs `claude auth status --json` for the login state and the account.
// Exit code 1 with loggedIn false is a logged-out state, not an error; a
// failed, timed-out or unreadable read is an error, which is not an invalid
// login. Of the window in which the login ends it has the later end at most.
func (c *CLI) Login(ctx context.Context) (Auth, error) {
	res, err := c.run(ctx, runSpec{args: []string{"auth", "status", "--json"}, timeout: commandTimeout})
	if err != nil {
		return Auth{}, err
	}
	if res.code != 0 && res.code != 1 {
		return Auth{}, fmt.Errorf("auth status --json exited %d: %s", res.code, firstLine(res.stderr))
	}
	a, err := parseAuth(res.stdout)
	if err != nil {
		return Auth{}, fmt.Errorf("auth status --json: %w", err)
	}
	return a, nil
}

// AuthStatus is Login, then `claude auth status --text` for the window in
// which the login ends. A window that cannot be read is unknown, not an error.
func (c *CLI) AuthStatus(ctx context.Context) (Auth, error) {
	a, err := c.Login(ctx)
	if err != nil || !a.LoggedIn {
		return a, err
	}
	text, err := c.run(ctx, runSpec{args: []string{"auth", "status", "--text"}, timeout: commandTimeout})
	if err != nil {
		if ctx.Err() != nil {
			return Auth{}, err
		}
		c.log.WarnErr("claude.auth", logx.Code(err, "window_unread"), "the login window was not read")
		return a, nil
	}
	jsonLater := a.Later
	a.Earlier, a.Later = parseWindow(string(text.stdout), time.Local)
	if jsonLater != nil {
		// The JSON gives the later end with its time; the text line gives
		// only its day.
		a.Later = jsonLater
		if a.Earlier != nil && a.Earlier.After(*a.Later) {
			a.Earlier = nil
		}
	}
	switch {
	case a.Earlier != nil:
	case windowPresent.Match(text.stdout):
		// A line in a form this version does not read: the login reminders
		// cannot work until it does, so it is not left at debug level.
		c.log.Warn("claude.auth", "login_window_unparsed", "the login window line could not be read",
			"line", firstLine(windowPresent.Find(text.stdout)))
	default:
		c.log.Debug("claude.auth", "no login window in the text status")
	}
	return a, nil
}

// parseAuth reads the status JSON. Unknown keys are ignored; a missing
// loggedIn is an error.
func parseAuth(out []byte) (Auth, error) {
	doc, err := jsonObject(out)
	if err != nil {
		return Auth{}, err
	}
	loggedIn, ok := boolField(doc, "loggedIn")
	if !ok {
		return Auth{}, errors.New("no boolean loggedIn")
	}
	a := Auth{LoggedIn: loggedIn}
	a.Method, _ = stringField(doc, "authMethod")
	// Only the later end of the window is in the JSON; the earlier end comes
	// from the text line.
	if v, ok := stringField(doc, "loginExpiresAt"); ok {
		if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(v)); err == nil {
			t = t.UTC()
			a.Later = &t
		}
	}
	if e, ok := stringField(doc, "email"); ok {
		a.EmailHash = hash(strings.ToLower(strings.TrimSpace(e)))
		a.Owner.Email = logx.Secret(strings.TrimSpace(e))
	}
	if o, ok := stringField(doc, "orgId"); ok {
		a.OrgHash = HashID(o)
	}
	for name, to := range map[string]*string{"orgName": &a.Owner.Organization, "subscriptionType": &a.Owner.Plan, "planTier": &a.Owner.PlanTier} {
		v, _ := stringField(doc, name)
		*to = strings.TrimSpace(v)
	}
	return a, nil
}

// HashID is the hash nestbox keeps of an id Claude Code gives, as
// Auth.OrgHash is of the organisation's; "" of none.
func HashID(id string) string { return hash(strings.TrimSpace(id)) }

func hash(s string) string {
	if s == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ShortName is an account as nestbox shows it: the first eight digits of its
// hash; "" when it is none.
func ShortName(account string) string {
	h := strings.ToLower(account)
	if len(h) < 8 {
		return ""
	}
	h = h[:8]
	for _, r := range h {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return ""
		}
	}
	return h
}

// windowPresent finds a line about the login's end, readable or not.
var windowPresent = regexp.MustCompile(`(?mi)^\s*Sign-in ends:.*$`)

// windowLine finds the line that gives the login's end as a window, with the
// exact later end in brackets when Claude Code adds it.
var windowLine = regexp.MustCompile(`(?mi)^\s*Sign-in ends:\s*between\s+(.+?)\s+and\s+(.+?)(?:\s*\(([^)]*)\))?\.?\s*$`)

// windowLayouts are the forms of a time the window line may use. A form
// without a zone is read in the host's zone; a form without a time of day
// gives the start of that day for the earlier end (so reminders come early
// rather than late) and the start of the next
// day for the later end, so the window never shrinks.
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

// parseWindow reads both ends of the window line; nil, nil when there is no
// such line or either end is not a time it knows, or the later end comes
// before the earlier one.
func parseWindow(text string, loc *time.Location) (earlier, later *time.Time) {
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

// jsonObject parses out as one JSON object.
func jsonObject(out []byte) (map[string]json.RawMessage, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(out), &doc); err != nil || doc == nil {
		return nil, fmt.Errorf("not a JSON object: %q", firstLine(out))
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
