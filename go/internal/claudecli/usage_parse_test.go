package claudecli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sample(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// lines joins stream-json lines.
func lines(l ...string) []byte { return []byte(strings.Join(l, "\n") + "\n") }

const versionLine = `{"type":"control_response","response":{"subtype":"success","request_id":"version","response":{"version":"2.1.330"}}}`

// answered is the answer to the usage request with this payload.
func answered(payload string) string {
	return `{"type":"control_response","response":{"subtype":"success","request_id":"usage","response":` + payload + `}}`
}

// withLimits is the payload of a read whose rate_limits holds these rows.
func withLimits(limits string) string {
	return `{"session":{"total_cost_usd":0,"model_usage":{}},"rate_limits_available":true,"rate_limits":{"limits":` + limits + `}}`
}

// The answer of 2.1.352: one quota per row in the backend's order, the reset
// times with their fractions, the scope's display name, each row's JSON as it
// came; the source is the version that answered.
func TestParseUsageAnswer(t *testing.T) {
	r, err := ParseUsage(sample(t, "usage-2.1.352.jsonl"))
	if err != nil || !r.OK || r.Reason != "" || r.Source != "2.1.352" || r.Cached != nil {
		t.Fatalf("result %+v, err %v", r, err)
	}
	want := []struct {
		kind, scope string
		pct         float64
		resets      time.Time
	}{
		{"session", "", 37, time.Date(2026, 12, 10, 3, 29, 59, 512340000, time.UTC)},
		{"weekly_all", "", 52, time.Date(2026, 12, 14, 11, 59, 59, 512360000, time.UTC)},
		{"weekly_scoped", "Fable", 4, time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)},
	}
	if len(r.Quotas) != len(want) {
		t.Fatalf("%d quotas, want %d: %+v", len(r.Quotas), len(want), r.Quotas)
	}
	for i, w := range want {
		q := r.Quotas[i]
		if q.Kind != w.kind || q.Scope != w.scope || q.Percent == nil || *q.Percent != w.pct || q.ResetsAt == nil ||
			!q.ResetsAt.Equal(w.resets) || q.Severity != "normal" {
			t.Errorf("quota %d: %+v (percent %v, resets %v), want %+v", i, q, q.Percent, q.ResetsAt, w)
		}
	}
	var raw map[string]any
	if err := json.Unmarshal(r.Quotas[2].Raw, &raw); err != nil || raw["is_active"] != false || raw["group"] != "weekly" {
		t.Fatalf("raw %s (%v)", r.Quotas[2].Raw, err)
	}
}

// Fields the parser does not know stay in raw; a missing field is null.
func TestParseRowsWithOtherFields(t *testing.T) {
	r, err := ParseUsage(lines(versionLine, answered(withLimits(`[`+
		`{"kind":"session","group":"session","percent":12.5,"resets_at":"2026-11-30T18:00:00+08:00","severity":"warning","is_active":true,"label_x":{"new":1}},`+
		`{"kind":"weekly_all"}]`))))
	if err != nil || !r.OK || len(r.Quotas) != 2 {
		t.Fatalf("result %+v err %v", r, err)
	}
	q := r.Quotas[0]
	if *q.Percent != 12.5 || !q.ResetsAt.Equal(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)) || q.Severity != "warning" || !strings.Contains(string(q.Raw), `"label_x":{"new":1}`) {
		t.Fatalf("quota %+v raw %s", q, q.Raw)
	}
	q = r.Quotas[1]
	if q.Kind != "weekly_all" || q.Percent != nil || q.ResetsAt != nil || q.Severity != "" || q.Scope != "" || string(q.Raw) != `{"kind":"weekly_all"}` {
		t.Fatalf("quota with missing fields %+v raw %s", q, q.Raw)
	}
}

// A surface scope is named by its display name too; an empty list of rows is
// an answer with no quotas.
func TestParseSurfaceScopeAndNoRows(t *testing.T) {
	r, _ := ParseUsage(lines(answered(withLimits(`[{"kind":"weekly_scoped","percent":1,"scope":{"model":null,"surface":{"display_name":"Claude Code"}}}]`))))
	if !r.OK || r.Quotas[0].Scope != "Claude Code" {
		t.Fatalf("surface scope: %+v", r)
	}
	r, _ = ParseUsage(lines(answered(withLimits(`[]`))))
	if !r.OK || len(r.Quotas) != 0 {
		t.Fatalf("no rows: %+v", r)
	}
}

// A login without plan limits has no usage to read.
func TestParseNotAvailable(t *testing.T) {
	for name, payload := range map[string]string{
		"no plan limits":       `{"session":{},"rate_limits_available":false,"rate_limits":null}`,
		"the backend: no rows": withLimits(`null`),
	} {
		r, err := ParseUsage(lines(versionLine, answered(payload)))
		if err != nil || r.OK || r.Reason != ReasonNotAvailable || len(r.Quotas) != 0 {
			t.Errorf("%s: %+v err %v", name, r, err)
		}
	}
}

// Plan limits apply, but the backend gave no rows this time: the figures
// Claude Code then puts beside them are of an earlier time it does not say,
// so none is taken.
func TestParseRowsNotFetched(t *testing.T) {
	for name, s := range map[string][]byte{
		"earlier figures only": sample(t, "usage-not-fetched.jsonl"),
		"nothing at all":       lines(versionLine, answered(`{"session":{},"rate_limits_available":true,"rate_limits":null}`)),
	} {
		r, err := ParseUsage(s)
		if err != nil || r.OK || r.Reason != ReasonRateLimited || len(r.Quotas) != 0 || r.Source == "" {
			t.Errorf("%s: %+v err %v", name, r, err)
		}
	}
}

// A format nestbox does not know is unreadable, with an error saying why.
func TestParseUnreadable(t *testing.T) {
	for name, s := range map[string][]byte{
		"unknown shape sample": sample(t, "unknown-shape.jsonl"),
		"empty":                nil,
		"not json":             []byte("Error: something\n"),
		"only the version":     lines(versionLine),
		"answer not object":    lines(answered(`[1,2]`)),
		"no answer in it":      lines(`{"type":"control_response","response":{"subtype":"success","request_id":"usage"}}`),
		"no rate_limits":       lines(answered(`{"session":{},"rate_limits_available":true}`)),
		"rate_limits a list":   lines(answered(`{"session":{},"rate_limits_available":true,"rate_limits":[]}`)),
		"limits not array":     lines(answered(withLimits(`{"kind":"x"}`))),
		"row not object":       lines(answered(withLimits(`[3]`))),
		"percent a string":     lines(answered(withLimits(`[{"kind":"x","percent":"74%"}]`))),
		"resets_at not a time": lines(answered(withLimits(`[{"kind":"x","resets_at":"soon"}]`))),
		"kind a number":        lines(answered(withLimits(`[{"kind":7}]`))),
	} {
		r, err := ParseUsage(s)
		if err == nil || r.OK || r.Reason != ReasonUnreadable || len(r.Quotas) != 0 {
			t.Errorf("%s: %+v err %v", name, r, err)
		}
	}
	// A line that is not JSON beside a readable answer is skipped.
	s := append([]byte("warning: something printed\n"), sample(t, "usage-2.1.352.jsonl")...)
	if r, err := ParseUsage(s); err != nil || !r.OK {
		t.Fatalf("stray line: %+v %v", r, err)
	}
}

// A refused request says why in the error, an e-mail address left out.
func TestParseRefusedRequest(t *testing.T) {
	r, err := ParseUsage(lines(versionLine, `{"type":"control_response","response":{"subtype":"error","request_id":"usage","error":"unknown subtype for a@example.com"}}`))
	if r.OK || r.Reason != ReasonUnreadable || err == nil || !strings.Contains(err.Error(), "unknown subtype") || strings.Contains(err.Error(), "example.com") {
		t.Fatalf("%+v err %v", r, err)
	}
}

// The version is not needed to read the figures.
func TestParseWithoutTheVersion(t *testing.T) {
	refused := `{"type":"control_response","response":{"subtype":"error","request_id":"version","error":"unknown subtype"}}`
	if r, err := ParseUsage(lines(refused, answered(withLimits(`[{"kind":"weekly_all","percent":1}]`)))); err != nil || !r.OK || r.Source != "" {
		t.Fatalf("%+v err %v", r, err)
	}
}

// A read that ran a model or cost anything is spent_usage, with no figures,
// whatever else the stream holds.
func TestParseSpent(t *testing.T) {
	ok := answered(withLimits(`[{"kind":"weekly_all","percent":1}]`))
	for name, s := range map[string][]byte{
		"sample":      sample(t, "usage-spent.jsonl"),
		"cost":        lines(answered(`{"session":{"total_cost_usd":0.0001},"rate_limits_available":true,"rate_limits":{"limits":[]}}`)),
		"cost a text": lines(answered(`{"session":{"total_cost_usd":"0.01"},"rate_limits_available":true,"rate_limits":{"limits":[]}}`)),
		"a model":     lines(answered(`{"session":{"total_cost_usd":0,"model_usage":{"m":{"inputTokens":1}}},"rate_limits_available":true,"rate_limits":{"limits":[]}}`)),
		"a turn":      lines(ok, `{"type":"result","subtype":"success","num_turns":1,"total_cost_usd":0}`),
		"a result":    lines(ok, `{"type":"result","subtype":7,"num_turns":"0","total_cost_usd":"0.01"}`),
		"no answer":   lines(`{"type":"result","num_turns":1}`),
	} {
		r, err := ParseUsage(s)
		if err != nil || r.OK || r.Reason != ReasonSpentUsage || len(r.Quotas) != 0 {
			t.Errorf("%s: %+v err %v", name, r, err)
		}
	}
	if r, err := ParseUsage(lines(ok, `{"type":"result","num_turns":"0","total_cost_usd":"0"}`)); err != nil || !r.OK {
		t.Errorf("a result that spent nothing: %+v err %v", r, err)
	}
}

// started is the answer to the first request, with this account.
func started(account string) string {
	return `{"type":"control_response","response":{"subtype":"success","request_id":"start","response":{"account":` + account + `,"models":[]}}}`
}

// The plan is Claude Code's name of it, and the usage answer is kept as it
// came.
func TestParseThePlanAndTheWholeAnswer(t *testing.T) {
	payload := withLimits(`[{"kind":"weekly_all","percent":1}]`)
	r, err := ParseUsage(lines(started(`{"email":"dana@example.com","subscriptionType":" Claude Max "}`), versionLine, answered(payload)))
	if err != nil || !r.OK || r.Plan != "Claude Max" || string(r.Answer) != payload {
		t.Fatalf("%+v err %v", r, err)
	}
	// No figures this time: the plan is known all the same.
	r, err = ParseUsage(lines(started(`{"subscriptionType":"Claude Max"}`), answered(`{"session":{},"rate_limits_available":true,"rate_limits":null}`)))
	if err != nil || r.OK || r.Reason != ReasonRateLimited || r.Plan != "Claude Max" || len(r.Answer) != 0 {
		t.Fatalf("without figures: %+v err %v", r, err)
	}
}

// A plan that is not given costs the reading nothing.
func TestParseWithoutThePlan(t *testing.T) {
	limits := answered(withLimits(`[{"kind":"weekly_all","percent":1}]`))
	for name, line := range map[string]string{
		"not answered":      versionLine,
		"refused":           `{"type":"control_response","response":{"subtype":"error","request_id":"start","error":"unknown subtype"}}`,
		"no account":        started(`null`),
		"no plan":           started(`{"email":"dana@example.com"}`),
		"of another type":   started(`{"subscriptionType":{"name":"Claude Max"}}`),
		"an account a list": started(`[]`),
	} {
		if r, err := ParseUsage(lines(line, limits)); err != nil || !r.OK || r.Plan != "" || len(r.Quotas) != 1 {
			t.Errorf("%s: %+v err %v", name, r, err)
		}
	}
}
