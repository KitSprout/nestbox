package claudetext

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Why an answer about the usage gives no figures.
const (
	UsageNotAvailable = "not_available" // no plan limits: not a claude.ai login, plan not known, usage-based billing
	UsageRateLimited  = "rate_limited"  // plan limits apply, but the usage backend gave no figures: mostly its rate limit; the answer does not say
	UsageUnreadable   = "unreadable"    // a stream or answer nestbox cannot read
	UsageSpent        = "spent_usage"   // the read ran a model or cost something
)

// The ids of the control requests a read sends.
const (
	startRequestID   = "start"
	versionRequestID = "version"
	usageRequestID   = "usage"
)

// UsageRequests are the stream-json lines a read sends: the one a session
// starts with, whose answer names the account's plan; which version answers;
// and the data behind /usage. None is a message, so no model can run. The
// scan of the last seven days' transcripts that /usage adds is left out: it is
// most of the work of a /usage and nestbox shows nothing of it.
const UsageRequests = `{"type":"control_request","request_id":"` + startRequestID + `","request":{"subtype":"initialize"}}` + "\n" +
	`{"type":"control_request","request_id":"` + versionRequestID + `","request":{"subtype":"get_binary_version"}}` + "\n" +
	`{"type":"control_request","request_id":"` + usageRequestID + `","request":{"subtype":"get_usage","skip_behaviors":true}}` + "\n"

// Quota is one quota the usage answer lists.
type Quota struct {
	Kind     string
	Scope    string     // the model's or the surface's display name; "" for the whole account
	Percent  *float64   // nil when not given
	ResetsAt *time.Time // UTC; nil when not given
	Severity string
	Raw      json.RawMessage // the row as it came, unknown fields included
}

// UsageAnswer is what Claude Code printed for UsageRequests. With OK it has its
// quotas (maybe none: the backend listed none), else a Reason.
type UsageAnswer struct {
	OK     bool
	Reason string
	Source string     // the Claude Code version that answered, as it said
	Cached *time.Time // when the answer says its figures were fetched; nil when it does not say
	Quotas []Quota
	Plan   string          // the account's plan, as Claude Code names it; "" when it did not say
	Answer json.RawMessage // with OK, the whole usage answer as it came
	// Has says whether an answer to the usage request came in the form known; untold
	// where none came whole, or an error in its place.
	Has Has
}

// OutputMax is the most of what a command prints that is kept, and so the
// longest line of a stream there can be.
const OutputMax = 4 << 20

// streamLine is the part of a stream-json line the parser looks at: a control
// response, and what a result line says was spent. Each field is decoded on
// its own, so one field of an unexpected type leaves the others readable.
type streamLine struct {
	Type                   string
	Subtype, ID, Error     string // of a control response
	Answer                 json.RawMessage
	NumTurns, TotalCostUSD float64 // of a result
}

func lineOf(b []byte) (streamLine, bool) {
	m := fieldsOf(b)
	if m == nil {
		return streamLine{}, false
	}
	r := fieldsOf(m["response"])
	return streamLine{Type: text(m["type"]), Subtype: text(r["subtype"]), ID: text(r["request_id"]), Error: text(r["error"]),
		Answer: r["response"], NumTurns: number(m["num_turns"]), TotalCostUSD: number(m["total_cost_usd"])}, true
}

// fieldsOf is a JSON object's fields; nil when raw is no object.
func fieldsOf(raw json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

// text is a JSON string; "" otherwise.
func text(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// number is a JSON number, or a string holding one; 0 otherwise.
func number(raw json.RawMessage) float64 {
	var f float64
	if json.Unmarshal(raw, &f) == nil {
		return f
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return f
		}
	}
	return 0
}

// ParseUsage reads the stream-json Claude Code printed for a read's requests:
// the account's plan and the version that answered, each "" when not said,
// and from the usage answer its
// rate_limits.limits rows as quotas. A read whose session ran a model or cost
// anything spent usage and gives no figures, whatever else was answered.
// Lines that are not JSON are skipped. A stream nestbox cannot read gives
// UsageUnreadable and an error saying why; the other outcomes give no error.
func ParseUsage(stream []byte) (UsageAnswer, error) {
	var (
		res     UsageAnswer
		answer  json.RawMessage
		refused bool
		why     string
		spent   bool
	)
	sc := bufio.NewScanner(bytes.NewReader(stream))
	sc.Buffer(make([]byte, 0, 64<<10), OutputMax)
	for sc.Scan() {
		l, ok := lineOf(append(json.RawMessage(nil), sc.Bytes()...))
		switch {
		case !ok:
		case l.Type == "result":
			spent = spent || l.NumTurns != 0 || l.TotalCostUSD != 0
		case l.Type != "control_response":
		case l.ID == startRequestID:
			// Its answer holds the e-mail address: nothing else of it is
			// read, and no error tells of it.
			res.Plan = strings.TrimSpace(text(fieldsOf(fieldsOf(l.Answer)["account"])["subscriptionType"]))
		case l.ID == versionRequestID:
			res.Source = text(fieldsOf(l.Answer)["version"])
		case l.ID == usageRequestID && l.Subtype == "error":
			refused, why = true, FirstLine([]byte(l.Error))
		case l.ID == usageRequestID:
			answer = l.Answer
		}
	}
	if err := sc.Err(); err != nil {
		return unreadable(res, fmt.Errorf("reading the stream: %w", err))
	}
	usage := fieldsOf(answer)
	session := fieldsOf(usage["session"])
	if spent || number(session["total_cost_usd"]) != 0 || len(fieldsOf(session["model_usage"])) > 0 {
		res.Reason = UsageSpent
		return res, nil
	}
	switch {
	case refused:
		return unreadable(res, fmt.Errorf("the usage request was refused: %s", why))
	case usage == nil:
		return unreadable(res, errors.New("no answer to the usage request"))
	}
	res.Has = HasNot
	rows, reason, err := limitsOf(usage)
	if err != nil {
		return unreadable(res, err)
	}
	if reason != "" {
		res.Reason, res.Has = reason, HasIt
		return res, nil
	}
	quotas := make([]Quota, 0, len(rows))
	for i, raw := range rows {
		q, err := quotaOf(raw)
		if err != nil {
			return unreadable(res, fmt.Errorf("usage row %d: %w", i+1, err))
		}
		quotas = append(quotas, q)
	}
	res.OK, res.Quotas, res.Answer, res.Has = true, quotas, answer, HasIt
	res.Cached = cachedAt(answer)
	return res, nil
}

func unreadable(res UsageAnswer, err error) (UsageAnswer, error) {
	res.OK, res.Reason, res.Quotas = false, UsageUnreadable, nil
	return res, err
}

// limitsOf returns the answer's rate_limits.limits rows, or the reason it has
// none: no plan limits apply to the login, or the backend gave none this time.
// In the second case Claude Code leaves limits out and may show earlier
// figures beside it; they do not say of when they are, so they are not taken.
func limitsOf(usage map[string]json.RawMessage) (rows []json.RawMessage, reason string, err error) {
	var available *bool
	if json.Unmarshal(usage["rate_limits_available"], &available) != nil || available == nil {
		return nil, "", errors.New("the usage answer does not say whether plan limits apply")
	}
	if !*available {
		return nil, UsageNotAvailable, nil
	}
	rl, ok := usage["rate_limits"]
	if !ok {
		return nil, "", errors.New("the usage answer has no rate_limits")
	}
	if string(rl) == "null" {
		return nil, UsageRateLimited, nil
	}
	lim := fieldsOf(rl)
	if lim == nil {
		return nil, "", errors.New("the usage answer's rate_limits is not an object")
	}
	l, ok := lim["limits"]
	switch {
	case !ok:
		return nil, UsageRateLimited, nil
	case string(l) == "null":
		return nil, UsageNotAvailable, nil
	case json.Unmarshal(l, &rows) != nil:
		return nil, "", errors.New("the usage answer's rate_limits.limits is not a list")
	}
	return rows, "", nil
}

// quotaOf reads one row: kind, percent, resets_at, severity and the scope's
// display name (the model's, else the surface's); a missing or null field
// stays empty, a field of another type is an error.
func quotaOf(raw json.RawMessage) (Quota, error) {
	if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '{' {
		return Quota{}, errors.New("not an object")
	}
	var r struct {
		Kind     *string         `json:"kind"`
		Percent  *float64        `json:"percent"`
		ResetsAt *string         `json:"resets_at"`
		Severity *string         `json:"severity"`
		Scope    json.RawMessage `json:"scope"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return Quota{}, fmt.Errorf("a field of an unexpected type: %v", err)
	}
	q := Quota{Percent: r.Percent, Raw: append(json.RawMessage(nil), raw...)}
	if r.Kind != nil {
		q.Kind = *r.Kind
	}
	if r.Severity != nil {
		q.Severity = *r.Severity
	}
	if r.ResetsAt != nil {
		t, err := time.Parse(time.RFC3339Nano, *r.ResetsAt)
		if err != nil {
			return Quota{}, fmt.Errorf("resets_at %q is not a time", *r.ResetsAt)
		}
		t = t.UTC()
		q.ResetsAt = &t
	}
	if len(r.Scope) > 0 && string(r.Scope) != "null" {
		var s struct {
			Model *struct {
				DisplayName string `json:"display_name"`
			} `json:"model"`
			Surface *struct {
				DisplayName string `json:"display_name"`
			} `json:"surface"`
		}
		if err := json.Unmarshal(r.Scope, &s); err != nil {
			return Quota{}, fmt.Errorf("scope: %v", err)
		}
		switch {
		case s.Model != nil && s.Model.DisplayName != "":
			q.Scope = s.Model.DisplayName
		case s.Surface != nil:
			q.Scope = s.Surface.DisplayName
		}
	}
	return q, nil
}

// cachedAt is when the answer says its figures were fetched. The answer as
// seen has no such field; a cached_at or fetched_at time beside the rows or
// at the answer's top is taken should Claude Code add one. Nil when there is
// none.
func cachedAt(answer json.RawMessage) *time.Time {
	var r struct {
		CachedAt   string `json:"cached_at"`
		FetchedAt  string `json:"fetched_at"`
		RateLimits *struct {
			CachedAt  string `json:"cached_at"`
			FetchedAt string `json:"fetched_at"`
		} `json:"rate_limits"`
	}
	if json.Unmarshal(answer, &r) != nil {
		return nil
	}
	cands := []string{r.CachedAt, r.FetchedAt}
	if r.RateLimits != nil {
		cands = append([]string{r.RateLimits.CachedAt, r.RateLimits.FetchedAt}, cands...)
	}
	for _, c := range cands {
		if t, err := time.Parse(time.RFC3339Nano, c); err == nil {
			t = t.UTC()
			return &t
		}
	}
	return nil
}
