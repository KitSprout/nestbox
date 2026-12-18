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
	ReasonNotAvailable = "not_available" // no structured report: not a claude.ai login, plan not known, usage-based billing
	ReasonRateLimited  = "rate_limited"  // the answer says the usage backend was rate limited
	ReasonTimeout      = "timeout"       // no answer in time: the process group was ended
	ReasonStartFailed  = "start_failed"  // Claude Code did not start, or ended with nothing printed
	ReasonUnreadable   = "unreadable"    // a stream or report nestbox cannot read
	ReasonSpentUsage   = "spent_usage"   // the read ran a model turn or cost something
)

// usageReadTimeout is the limit of one usage read.
const usageReadTimeout = 20 * time.Second

// UsageFlags are the options a usage read starts Claude Code with: print mode
// with stream-json in and out, no session kept, no MCP server, only the
// project's settings, the cheapest model should it ever become a model turn,
// one turn, no tool.
var UsageFlags = []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
	"--no-session-persistence", "--strict-mcp-config", "--setting-sources", "project", "--model", "haiku",
	"--max-turns", "1", "--disallowedTools", "*"}

// usageMessage is the one stream-json message a read sends.
const usageMessage = `{"type":"user","message":{"role":"user","content":"/usage"}}` + "\n"

// Quota is one quota the usage report lists.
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
	Cached *time.Time // when the report says its figures were fetched; nil when it does not say
	Quotas []Quota
}

// Usage reads the account's usage with one fresh start of Claude Code in dir
// (run/usage/ of the data location), which is emptied first: anything left
// there, a settings file whose hooks the read would run included, is removed.
// It sends /usage and reads the structured report, within usageReadTimeout.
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
	run, err := c.run(ctx, runSpec{args: UsageFlags, dir: dir, env: usageEnv(c.env), stdin: []byte(usageMessage), timeout: usageReadTimeout})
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

// streamLine is the part of a stream-json line the parser looks at. Each
// field is decoded on its own, so one field of an unexpected type leaves the
// others readable.
type streamLine struct {
	Type, Subtype, Version, Error string
	UsageReport, Message          json.RawMessage
	RateLimitStatus               string
	NumTurns, TotalCostUSD        float64
}

func lineOf(b []byte) (streamLine, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil || m == nil {
		return streamLine{}, false
	}
	str := func(k string) string {
		var s string
		_ = json.Unmarshal(m[k], &s)
		return s
	}
	l := streamLine{Type: str("type"), Subtype: str("subtype"), Version: str("claude_code_version"), Error: str("error"),
		UsageReport: m["usage_report"], Message: m["message"], NumTurns: number(m["num_turns"]), TotalCostUSD: number(m["total_cost_usd"])}
	var info struct {
		Status json.RawMessage `json:"status"`
	}
	if json.Unmarshal(m["rate_limit_info"], &info) == nil {
		_ = json.Unmarshal(info.Status, &l.RateLimitStatus)
	}
	return l, true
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

// ParseUsage reads the stream-json Claude Code printed for one /usage
// message: the report attached to the assistant message (usage_report), its
// rate_limits.limits rows as quotas, and the result line's num_turns and
// total_cost_usd: a read that ran a model turn or cost anything spent usage
// and gives no figures, whatever the report says. Lines that are not JSON are
// skipped. A stream nestbox cannot read gives ReasonUnreadable and an error
// saying why; the other outcomes give no error. ReadAt is left to the caller.
func ParseUsage(stream []byte) (UsageResult, error) {
	var (
		res        UsageResult
		haveResult bool
		turns      float64
		cost       float64
		assistant  bool
		report     json.RawMessage
		texts      []string
		limited    bool
	)
	sc := bufio.NewScanner(bytes.NewReader(stream))
	sc.Buffer(make([]byte, 0, 64<<10), outputCap)
	for sc.Scan() {
		b := bytes.TrimSpace(sc.Bytes())
		if len(b) == 0 || b[0] != '{' {
			continue
		}
		l, ok := lineOf(b)
		if !ok {
			continue
		}
		switch l.Type {
		case "system":
			if l.Subtype == "init" && l.Version != "" {
				res.Source = l.Version
			}
		case "assistant":
			assistant = true
			if l.Error == "rate_limit" {
				limited = true
			}
			if len(l.UsageReport) > 0 && report == nil {
				report = append(json.RawMessage(nil), l.UsageReport...)
			}
			texts = append(texts, messageText(l.Message))
		case "rate_limit_event":
			if l.RateLimitStatus == "rejected" {
				limited = true
			}
		case "result":
			haveResult = true
			turns, cost = l.NumTurns, l.TotalCostUSD
		}
	}
	if err := sc.Err(); err != nil {
		return unreadable(res, fmt.Errorf("reading the stream: %w", err))
	}
	switch {
	case haveResult && (turns != 0 || cost != 0):
		res.Reason = ReasonSpentUsage
		return res, nil
	case !haveResult:
		return unreadable(res, errors.New("no result line"))
	case !assistant:
		return unreadable(res, errors.New("no assistant message (the /usage answer)"))
	}
	rows, present, err := limitsOf(report)
	if err != nil {
		return unreadable(res, err)
	}
	if limited || (!present && mentionsRateLimit(texts)) {
		res.Reason = ReasonRateLimited
		return res, nil
	}
	if !present {
		res.Reason = ReasonNotAvailable
		return res, nil
	}
	quotas := make([]Quota, 0, len(rows))
	for i, raw := range rows {
		q, err := quotaOf(raw)
		if err != nil {
			return unreadable(res, fmt.Errorf("usage_report row %d: %w", i+1, err))
		}
		quotas = append(quotas, q)
	}
	res.OK, res.Quotas = true, quotas
	res.Cached = cachedAt(report)
	return res, nil
}

func unreadable(res UsageResult, err error) (UsageResult, error) {
	res.OK, res.Reason, res.Quotas = false, ReasonUnreadable, nil
	return res, err
}

// limitsOf returns the report's rate_limits.limits rows; present is false
// when there is no report, or its rate_limits or limits is null (Claude Code
// has no rows to report). A report of another shape is an error.
func limitsOf(report json.RawMessage) (rows []json.RawMessage, present bool, err error) {
	if report == nil || string(report) == "null" {
		return nil, false, nil
	}
	var r map[string]json.RawMessage
	if json.Unmarshal(report, &r) != nil {
		return nil, false, errors.New("usage_report is not an object")
	}
	rl, ok := r["rate_limits"]
	if !ok {
		return nil, false, errors.New("usage_report has no rate_limits")
	}
	if string(rl) == "null" {
		return nil, false, nil
	}
	var lim map[string]json.RawMessage
	if json.Unmarshal(rl, &lim) != nil {
		return nil, false, errors.New("usage_report.rate_limits is not an object")
	}
	l, ok := lim["limits"]
	if !ok {
		return nil, false, errors.New("usage_report.rate_limits has no limits")
	}
	if string(l) == "null" {
		return nil, false, nil
	}
	if json.Unmarshal(l, &rows) != nil {
		return nil, false, errors.New("usage_report.rate_limits.limits is not a list")
	}
	return rows, true, nil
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

// cachedAt is when the report says its figures were fetched. The report as
// seen has no such field; a cached_at or fetched_at time beside the rows or
// at the report's top is taken should Claude Code add one. Nil when there is
// none.
func cachedAt(report json.RawMessage) *time.Time {
	var r struct {
		CachedAt   string `json:"cached_at"`
		FetchedAt  string `json:"fetched_at"`
		RateLimits *struct {
			CachedAt  string `json:"cached_at"`
			FetchedAt string `json:"fetched_at"`
		} `json:"rate_limits"`
	}
	if json.Unmarshal(report, &r) != nil {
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

// messageText is the text of an assistant message's content.
func messageText(m json.RawMessage) string {
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(m, &msg) != nil {
		return ""
	}
	var s string
	if json.Unmarshal(msg.Content, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(msg.Content, &blocks)
	var b strings.Builder
	for _, bl := range blocks {
		if bl.Type == "text" {
			b.WriteString(bl.Text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// mentionsRateLimit: the /usage text, given without rows, says it was rate
// limited (the wording of such an answer has not been seen; these words are
// a guess).
func mentionsRateLimit(texts []string) bool {
	t := strings.ToLower(strings.Join(texts, "\n"))
	for _, w := range []string{"rate limit", "rate-limit", "too many requests"} {
		if strings.Contains(t, w) {
			return true
		}
	}
	return false
}
