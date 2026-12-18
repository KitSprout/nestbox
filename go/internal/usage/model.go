package usage

import (
	"encoding/json"
	"strings"
	"time"

	"nestbox/internal/claudecli"
)

// The reasons a read gives no figures. Those a read itself ends with are
// claudecli's; these stop a read before it starts.
const (
	reasonClaudeUnavailable = "claude_unavailable" // no usable Claude Code
	reasonLoginInvalid      = "login_invalid"      // the login is not valid
	reasonRenewing          = "renewing"           // a login renewal is under way
	reasonUnreachable       = "unreachable"        // the network probe does not reach the backend
)

// The triggers of a reading.
const (
	triggerRecord = "record"
	triggerDirect = "direct"
)

// The reasons a result is reused.
const (
	reuseShort = "short"
	reuseCap   = "cap"
)

// reading is one usage reading as the module holds it: the result of a read
// and the account it was read for (the whole hash; replies give its first
// eight digits).
type reading struct {
	claudecli.UsageResult
	Account string
}

// QuotaOut is one quota in a reply; a value Claude Code does not give is null.
type QuotaOut struct {
	Kind     string          `json:"kind"`
	Scope    *string         `json:"scope"`
	Percent  *float64        `json:"percent"`
	ResetsAt *string         `json:"resets_at"`
	Severity *string         `json:"severity"`
	Raw      json.RawMessage `json:"raw,omitempty"`
}

// LoginOut is the reading of one login in a reply.
type LoginOut struct {
	Login       *string    `json:"login"`
	State       string     `json:"state"`
	Reason      *string    `json:"reason"`
	ReadAt      string     `json:"read_at"`
	Reused      bool       `json:"reused"`
	ReuseReason *string    `json:"reuse_reason"`
	Cached      *string    `json:"cached"`
	Source      *string    `json:"source"`
	Quotas      []QuotaOut `json:"quotas"`
}

// UsageReply is the answer to a usage query.
type UsageReply struct {
	Schema     int        `json:"schema"`
	Host       string     `json:"host"`
	ObservedAt string     `json:"observed_at"`
	Logins     []LoginOut `json:"logins"`
}

// Record is one recorded reading: the login's shape with its id and trigger.
type Record struct {
	ID      int64  `json:"id"`
	Trigger string `json:"trigger"`
	// Summary is the figures in one line (each quota's percent), or the
	// reason there are none.
	Summary string `json:"summary"`
	LoginOut
}

// Recording is the recording's settings as a reply states them;
// SessionReadsPerHour is a number, or "off".
type Recording struct {
	On                  bool   `json:"on"`
	Interval            string `json:"interval"`
	Retention           string `json:"retention"`
	SessionReadsPerHour any    `json:"session_reads_per_hour"`
}

// HistoryReply is the answer to a history query.
type HistoryReply struct {
	Schema    int       `json:"schema"`
	Host      string    `json:"host"`
	Truncated bool      `json:"truncated"`
	Total     int       `json:"total"`
	Records   []Record  `json:"records"`
	Recording Recording `json:"recording"`
}

// TimeReply is the answer to a time query.
type TimeReply struct {
	Schema    int    `json:"schema"`
	Host      string `json:"host"`
	Now       string `json:"now"`
	UTC       string `json:"utc"`
	TimeZone  string `json:"time_zone"`
	UTCOffset string `json:"utc_offset"`
}

func strOrNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// utc writes a time as RFC 3339 in UTC to the second, as structured output
// gives times.
func utc(t time.Time) string { return t.UTC().Round(time.Second).Format(time.RFC3339) }

// login8 is the first eight hex digits of an account hash, "" when it has none.
func login8(hash string) string {
	h := strings.ToLower(hash)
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

// loginOut shapes a reading for a reply; why, when not empty, says the
// reading is an earlier one given again.
func loginOut(r reading, why string) LoginOut {
	l := LoginOut{Login: strOrNull(login8(r.Account)), State: "ok", ReadAt: utc(r.ReadAt), Quotas: []QuotaOut{}}
	if !r.OK {
		l.State, l.Reason = "unavailable", strOrNull(r.Reason)
	}
	if r.Source != "" {
		l.Source = strOrNull("claude /usage (" + r.Source + ")")
	}
	if r.Cached != nil {
		c := utc(*r.Cached)
		l.Cached = &c
	}
	if why != "" {
		l.Reused, l.ReuseReason = true, strOrNull(why)
	}
	for _, q := range r.Quotas {
		o := QuotaOut{Kind: q.Kind, Scope: strOrNull(q.Scope), Percent: q.Percent, Severity: strOrNull(q.Severity)}
		if q.ResetsAt != nil {
			s := utc(*q.ResetsAt)
			o.ResetsAt = &s
		}
		if len(q.Raw) > 0 {
			o.Raw = q.Raw
		}
		l.Quotas = append(l.Quotas, o)
	}
	return l
}
