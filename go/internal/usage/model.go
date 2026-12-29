package usage

import (
	"encoding/json"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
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

// The states of a reading.
const (
	stateOK      = "ok"
	stateUnknown = "unknown" // it could not be read
)

// reading is one usage reading as the module holds it: the result of a read,
// the login that was read, by its config folder, and the account that login was
// of (the whole hash; replies give its first eight digits).
type reading struct {
	claudecli.UsageResult
	Login   string
	Account string
}

// QuotaOut is one quota in a reply. A value that Claude Code does not give is null
// and in NotRead; one that it says there is none of is null alone.
type QuotaOut struct {
	Kind     string          `json:"kind" doc:"Claude Code's name of the limit, such as session or weekly_all"`
	Scope    *string         `json:"scope" doc:"what it is limited to, such as a model; null for the whole account"`
	Percent  *float64        `json:"percent" doc:"how much is used, 0 to 100"`
	ResetsAt *string         `json:"resets_at" doc:"when it starts again" is:"time"`
	Severity *string         `json:"severity" doc:"Claude Code's word for it, such as normal or warning"`
	Raw      json.RawMessage `json:"raw,omitempty" doc:"the limit as Claude Code gave it, whose form may change"`
	NotRead  []string        `json:"not_read" doc:"the names of the fields of this limit that Claude Code did not give"`
}

// LoginOut is the reading of one login in a reply.
type LoginOut struct {
	Login       string     `json:"login" doc:"the login that was read: default for the one that all services share"`
	Account     *string    `json:"account" doc:"the id of the account it was of, as in nestbox login; null when it is not known"`
	State       string     `json:"state" doc:"ok, or unknown when it could not be read" unsure:"unknown"`
	Reason      *string    `json:"reason" doc:"why there are no figures"`
	ReadAt      string     `json:"read_at" doc:"when it was read" is:"time"`
	Reused      bool       `json:"reused" doc:"whether an earlier reading is given again"`
	ReuseReason *string    `json:"reuse_reason" doc:"short (read a moment ago) or cap (read too often)"`
	Source      *string    `json:"source" doc:"what told it"`
	Plan        *string    `json:"plan" doc:"the account's plan, as Claude Code names it; null when it did not say"`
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
	LoginOut
	Answer json.RawMessage `json:"answer" doc:"Claude Code's whole usage answer, kept once a day for each account, whose form may change; else null" is:"any or null"`
}

// Recording is the recording's settings as a reply states them.
type Recording struct {
	On        bool   `json:"on" doc:"whether readings are recorded"`
	Interval  string `json:"interval" doc:"the time between two readings"`
	Retention string `json:"retention" doc:"how long they are kept; null when they are not deleted" is:"text or null" words:"off="`
}

// HistoryReply is the answer to a history query.
type HistoryReply struct {
	Schema    int    `json:"schema" doc:"the version of this answer's form"`
	Host      string `json:"host" doc:"this host's name"`
	Truncated bool   `json:"truncated" doc:"whether rows were left out at the limit"`
	Total     int    `json:"total" doc:"how many rows match, those left out at the limit included"`
	// OfOtherAccounts are those that match and are of another account than the one in use.
	OfOtherAccounts int       `json:"of_other_accounts" doc:"how many readings match and are left out since they are of another account than the one in use; they are not in total"`
	Records         []Record  `json:"records" as:"rows" doc:"the readings, newest first"`
	Recording       Recording `json:"recording" doc:"the settings of this record"`
}

// TimeReply is the answer to a time query.
type TimeReply struct {
	Schema   int    `json:"schema" doc:"the version of this answer's form"`
	Host     string `json:"host" doc:"this host's name"`
	Now      string `json:"now" doc:"the time in the host's zone, with its offset from UTC" is:"time"`
	TimeZone string `json:"time_zone" doc:"the zone's name"`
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
	l := LoginOut{Login: r.Login, Account: strOrNull(claudecli.ShortName(r.Account)), State: stateOK, ReadAt: utc(r.ReadAt), Quotas: []QuotaOut{}}
	if !r.OK {
		l.State, l.Reason = stateUnknown, strOrNull(r.Reason)
	}
	if r.Source != "" {
		l.Source = strOrNull("claude /usage (" + r.Source + ")")
	}
	if why != "" {
		l.Reused, l.ReuseReason = true, strOrNull(why)
	}
	l.Plan = strOrNull(r.Plan)
	for _, q := range r.Quotas {
		l.Quotas = append(l.Quotas, quotaOut(q))
	}
	return l
}

// quotaOut shapes a quota for a reply. Of what it has no value for, the row as Claude
// Code gave it tells whether there is none (a null) or Claude Code does not say; a
// quota always has a percent.
func quotaOut(q claudetext.Quota) QuotaOut {
	o := QuotaOut{Kind: q.Kind, Scope: strOrNull(q.Scope), Percent: q.Percent, Severity: strOrNull(q.Severity), NotRead: []string{}}
	if q.ResetsAt != nil {
		s := utc(*q.ResetsAt)
		o.ResetsAt = &s
	}
	if len(q.Raw) > 0 {
		o.Raw = q.Raw
	}
	var given map[string]json.RawMessage
	_ = json.Unmarshal(q.Raw, &given)
	for _, f := range []struct {
		name string
		has  bool
	}{{"scope", o.Scope != nil}, {"percent", o.Percent != nil}, {"resets_at", o.ResetsAt != nil}, {"severity", o.Severity != nil}} {
		if none := string(given[f.name]) == "null" && f.name != "percent"; !f.has && !none {
			o.NotRead = append(o.NotRead, f.name)
		}
	}
	return o
}
