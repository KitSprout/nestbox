package claudecli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/logx"
)

// The reasons a usage read gives no figures that come from the read itself.
// The reasons that stop a read before it starts (no usable Claude Code, an
// invalid login, a renewal under way) are the caller's.
const (
	ReasonNotAvailable = "not_available" // no plan limits: not a claude.ai login, plan not known, usage-based billing
	ReasonRateLimited  = "rate_limited"  // plan limits apply, but the usage backend gave no figures: mostly its rate limit; the answer does not say
	ReasonTimeout      = "timeout"       // no answer in time: the process group was ended
	ReasonStartFailed  = "start_failed"  // Claude Code did not start, or ended with nothing printed
	ReasonUnreadable   = "unreadable"    // a stream or answer nestbox cannot read
	ReasonSpentUsage   = "spent_usage"   // the read ran a model or cost something
)

// UsageReadTimeout is the limit of one usage read.
//
//nestbox:fixed usage_read_timeout
const UsageReadTimeout = 20 * time.Second

// UsageFlags are the options a usage read starts Claude Code with: print mode
// with stream-json in and out, no session kept, no MCP server, only the
// project's settings, the cheapest model should it ever become a model turn,
// one turn, no tool.
var UsageFlags = []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
	"--no-session-persistence", "--strict-mcp-config", "--setting-sources", "project", "--model", "haiku",
	"--max-turns", "1", "--disallowedTools", "*"}

// The ids of the control requests a read sends.
const (
	startRequestID   = "start"
	versionRequestID = "version"
	usageRequestID   = "usage"
)

// usageRequests are the stream-json lines a read sends: the one a session
// starts with, whose answer names the account's plan; which version answers;
// and the data behind /usage. None is a message, so no model can run. The
// scan of the last seven days' transcripts that /usage adds is left out: it is
// most of the work of a /usage and nestbox shows nothing of it.
const usageRequests = `{"type":"control_request","request_id":"` + startRequestID + `","request":{"subtype":"initialize"}}` + "\n" +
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

// UsageResult is one usage read. A read that worked has OK and its quotas
// (maybe none: the backend listed none); the others have a Reason.
type UsageResult struct {
	OK     bool
	Reason string
	ReadAt time.Time  // when the read ended
	Source string     // the Claude Code version that answered, as it said
	Cached *time.Time // when the answer says its figures were fetched; nil when it does not say
	Quotas []Quota
	Plan   string          // the account's plan, as Claude Code names it; "" when it did not say
	Answer json.RawMessage // of a read that worked, the whole usage answer as it came
}

// Usage reads the account's usage with one fresh start of Claude Code in dir
// (run/usage/ of the data location), which is emptied first: anything left
// there, a settings file whose hooks the read would run included, is removed.
// It asks for the data behind /usage and reads the answer, within
// UsageReadTimeout.
// The environment is the CLI's without the plugin variable, with Claude
// Code's own updates off. The process group is ended after the read, so
// nothing it started stays.
func (c *CLI) Usage(ctx context.Context, dir string) UsageResult {
	res := c.usage(ctx, dir)
	res.ReadAt = c.clk.Now()
	return res
}

func (c *CLI) usage(ctx context.Context, dir string) UsageResult {
	if err := c.emptyDir(dir); err != nil {
		c.log.WarnErr("claude.usage", logx.Code(err, ReasonStartFailed), "usage read not started")
		return UsageResult{Reason: ReasonStartFailed}
	}
	run, err := c.run(ctx, runSpec{args: UsageFlags, dir: dir, env: usageEnv(c.env), stdin: []byte(usageRequests), timeout: UsageReadTimeout})
	switch {
	case errors.Is(err, ErrNoAnswer):
		return UsageResult{Reason: ReasonTimeout}
	case err != nil:
		c.log.WarnErr("claude.usage", logx.Code(err, ReasonStartFailed), "usage read did not run")
		return UsageResult{Reason: ReasonStartFailed}
	}
	if len(bytes.TrimSpace(run.stdout)) == 0 && run.code != 0 {
		c.log.Warn("claude.usage", ReasonStartFailed, "Claude Code ended before it printed anything", "exit", run.code)
		return UsageResult{Reason: ReasonStartFailed}
	}
	res, perr := ParseUsage(run.stdout)
	if perr != nil {
		c.log.WarnErr("claude.usage", logx.Code(perr, ReasonUnreadable), "the usage answer cannot be read", "exit", run.code)
	}
	return res
}

// emptyDir makes dir an empty folder: its entries are removed, and a dir
// that is not a folder (a link planted there) is removed and made anew.
func (c *CLI) emptyDir(dir string) error {
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return os.MkdirAll(dir, 0o700)
	case err != nil:
		return err
	case !fi.IsDir():
		if err := os.Remove(dir); err != nil {
			return err
		}
		c.log.Info("claude.usage", "the usage folder was not a folder; replaced it")
		return os.MkdirAll(dir, 0o700)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	if len(ents) > 0 {
		c.log.Info("claude.usage", "emptied the usage folder before the read", "entries", len(ents))
	}
	return nil
}

// usageEnv is a read's environment: env without CLAUDE_CODE_PLUGIN_DIRS (a
// read loads none of nestbox's plugin or hooks), with Claude Code's own
// updates off as on a service.
func usageEnv(env []string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k != "CLAUDE_CODE_PLUGIN_DIRS" && k != "DISABLE_AUTOUPDATER" && k != "DISABLE_UPDATES" {
			out = append(out, kv)
		}
	}
	return append(out, "DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1")
}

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
// ReasonUnreadable and an error saying why; the other outcomes give no error.
// ReadAt is left to the caller.
func ParseUsage(stream []byte) (UsageResult, error) {
	var (
		res     UsageResult
		answer  json.RawMessage
		refused bool
		why     string
		spent   bool
	)
	sc := bufio.NewScanner(bytes.NewReader(stream))
	sc.Buffer(make([]byte, 0, 64<<10), outputCap)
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
			refused, why = true, firstLine([]byte(l.Error))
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
		res.Reason = ReasonSpentUsage
		return res, nil
	}
	switch {
	case refused:
		return unreadable(res, fmt.Errorf("the usage request was refused: %s", why))
	case usage == nil:
		return unreadable(res, errors.New("no answer to the usage request"))
	}
	rows, reason, err := limitsOf(usage)
	if err != nil {
		return unreadable(res, err)
	}
	if reason != "" {
		res.Reason = reason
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
	res.OK, res.Quotas, res.Answer = true, quotas, answer
	res.Cached = cachedAt(answer)
	return res, nil
}

func unreadable(res UsageResult, err error) (UsageResult, error) {
	res.OK, res.Reason, res.Quotas = false, ReasonUnreadable, nil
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
		return nil, ReasonNotAvailable, nil
	}
	rl, ok := usage["rate_limits"]
	if !ok {
		return nil, "", errors.New("the usage answer has no rate_limits")
	}
	if string(rl) == "null" {
		return nil, ReasonRateLimited, nil
	}
	lim := fieldsOf(rl)
	if lim == nil {
		return nil, "", errors.New("the usage answer's rate_limits is not an object")
	}
	l, ok := lim["limits"]
	switch {
	case !ok:
		return nil, ReasonRateLimited, nil
	case string(l) == "null":
		return nil, ReasonNotAvailable, nil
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
