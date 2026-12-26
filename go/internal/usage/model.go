package usage

import (
	"encoding/json"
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
	Kind     string          `json:"kind" doc:"Claude Code's name of the limit, such as session or weekly_all"`
	Scope    *string         `json:"scope" doc:"what it is limited to, such as a model"`
	Percent  *float64        `json:"percent" doc:"how much is used, 0 to 100"`
	ResetsAt *string         `json:"resets_at" doc:"when it starts again" is:"time"`
	Severity *string         `json:"severity" doc:"Claude Code's word for it, such as normal or warning"`
	Raw      json.RawMessage `json:"raw,omitempty" doc:"the limit as Claude Code gave it, whose form may change"`
}

// LoginOut is the reading of one login in a reply.
type LoginOut struct {
	Login       *string    `json:"login" doc:"a short name made from the account, the same for the same account"`
	State       string     `json:"state" doc:"ok or unavailable"`
	Reason      *string    `json:"reason" doc:"why there are no figures"`
	ReadAt      string     `json:"read_at" doc:"when it was read" is:"time"`
	Reused      bool       `json:"reused" doc:"whether an earlier reading is given again"`
	ReuseReason *string    `json:"reuse_reason" doc:"short (read a moment ago) or cap (read too often)"`
	Cached      *string    `json:"cached" as:"figures_at" doc:"the time of the figures, when Claude Code gave earlier ones" is:"time"`
	Source      *string    `json:"source" doc:"what told it"`
	Plan        *string    `json:"plan" doc:"the account's plan, as Claude Code names it"`
	Quotas      []QuotaOut `json:"quotas" doc:"the limits of the account"`
}

// UsageReply is the answer to a usage query.
type UsageReply struct {
	Schema     int        `json:"schema" doc:"the version of this answer's form"`
	Host       string     `json:"host" doc:"this host's name"`
	ObservedAt string     `json:"observed_at" doc:"when this was answered" is:"time"`
	Logins     []LoginOut `json:"logins" as:"rows" doc:"one reading for each login"`
}

// Record is one recorded reading: the login's shape with its id and trigger.
type Record struct {
	ID      int64  `json:"id" doc:"the reading's number"`
	Trigger string `json:"trigger" doc:"record (by the interval) or direct (asked for)"`
	// Summary is the figures in one line (each quota's percent), or the
	// reason there are none, for the table.
	Summary string `json:"summary" doc:"-"`
	LoginOut
	Answer json.RawMessage `json:"answer" doc:"Claude Code's whole usage answer, kept once a day for each login, whose form may change; else null" is:"any or null"`
}

// Recording is the recording's settings as a reply states them;
// SessionReadsPerHour is a number, or "off".
type Recording struct {
	On                  bool   `json:"on" doc:"whether readings are recorded"`
	Interval            string `json:"interval" doc:"the time between two readings"`
	Retention           string `json:"retention" doc:"how long they are kept; null when they are not deleted" is:"text or null" words:"off="`
	SessionReadsPerHour any    `json:"session_reads_per_hour" doc:"how often sessions may read within an hour; null when there is no cap" is:"number or null" words:"off="`
}

// HistoryReply is the answer to a history query.
type HistoryReply struct {
	Schema    int       `json:"schema" doc:"the version of this answer's form"`
	Host      string    `json:"host" doc:"this host's name"`
	Truncated bool      `json:"truncated" doc:"whether rows were left out at the limit"`
	Total     int       `json:"total" doc:"how many rows match, those left out included"`
	Records   []Record  `json:"records" as:"rows" doc:"the readings, newest first"`
	Recording Recording `json:"recording" doc:"the settings of this record"`
}

// TimeReply is the answer to a time query.
type TimeReply struct {
	Schema    int    `json:"schema" doc:"the version of this answer's form"`
	Host      string `json:"host" doc:"this host's name"`
	Now       string `json:"now" doc:"the time in the host's zone" is:"time"`
	UTC       string `json:"utc" doc:"the same time in UTC" is:"time"`
	TimeZone  string `json:"time_zone" doc:"the zone's name"`
	UTCOffset string `json:"utc_offset" doc:"its offset, as +08:00"`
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

// loginOut shapes a reading for a reply; why, when not empty, says the
// reading is an earlier one given again.
func loginOut(r reading, why string) LoginOut {
	l := LoginOut{Login: strOrNull(claudecli.ShortName(r.Account)), State: "ok", ReadAt: utc(r.ReadAt), Quotas: []QuotaOut{}}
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
	l.Plan = strOrNull(r.Plan)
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
