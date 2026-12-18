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

const (
	initLine   = `{"type":"system","subtype":"init","session_id":"s","claude_code_version":"2.1.323"}`
	resultZero = `{"type":"result","subtype":"success","is_error":false,"num_turns":0,"session_id":"s","total_cost_usd":0}`
)

func assistantWith(report string) string {
	m := `{"type":"assistant","session_id":"s","parent_tool_use_id":null,"message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"usage"}]}`
	if report != "" {
		m += `,"usage_report":` + report
	}
	return m + "}"
}

func sampleAssistant(t *testing.T) string {
	t.Helper()
	for _, l := range strings.Split(string(sample(t, "usage-report-2.1.323.jsonl")), "\n") {
		if strings.Contains(l, `"usage_report"`) {
			return l
		}
	}
	t.Fatal("no assistant line in the sample")
	return ""
}

// The 2.1.323 report: one quota per row, percent, resets_at and severity
// read, the scope's display name kept, each row's JSON kept as it came; the
// source is the init line's version.
func TestParseUsageReport(t *testing.T) {
	r, err := ParseUsage(sample(t, "usage-report-2.1.323.jsonl"))
	if err != nil || !r.OK || r.Reason != "" {
		t.Fatalf("result %+v, err %v", r, err)
	}
	if r.Source != "2.1.323" || r.Cached != nil {
		t.Fatalf("source %q cached %v", r.Source, r.Cached)
	}
	if len(r.Quotas) != 2 {
		t.Fatalf("quotas %+v", r.Quotas)
	}
	reset := time.Date(2026, 12, 1, 11, 59, 59, 0, time.UTC)
	q := r.Quotas[0]
	if q.Kind != "weekly_all" || q.Scope != "" || q.Percent == nil || *q.Percent != 74 || q.ResetsAt == nil || !q.ResetsAt.Equal(reset) || q.Severity != "normal" {
		t.Fatalf("first quota %+v", q)
	}
	q = r.Quotas[1]
	if q.Kind != "weekly_scoped" || q.Scope != "Fable" || q.Percent == nil || *q.Percent != 4 || q.Severity != "normal" {
		t.Fatalf("second quota %+v", q)
	}
	var raw map[string]any
	if err := json.Unmarshal(q.Raw, &raw); err != nil || raw["is_active"] != false || raw["group"] != "weekly" {
		t.Fatalf("raw %s (%v)", q.Raw, err)
	}

	// Fields the parser does not know stay in raw; a missing field is null.
	r, err = ParseUsage(lines(initLine, assistantWith(`{"session":{},"rate_limits":{"limits":[`+
		`{"kind":"session","group":"session","percent":12.5,"resets_at":"2026-11-30T18:00:00+08:00","severity":"warning","is_active":true,"label_x":{"new":1}},`+
		`{"kind":"weekly_all"}]}}`), resultZero))
	if err != nil || !r.OK || len(r.Quotas) != 2 {
		t.Fatalf("result %+v err %v", r, err)
	}
	q = r.Quotas[0]
	if *q.Percent != 12.5 || !q.ResetsAt.Equal(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)) || q.Severity != "warning" || !strings.Contains(string(q.Raw), `"label_x":{"new":1}`) {
		t.Fatalf("quota %+v raw %s", q, q.Raw)
	}
	q = r.Quotas[1]
	if q.Kind != "weekly_all" || q.Percent != nil || q.ResetsAt != nil || q.Severity != "" || q.Scope != "" || string(q.Raw) != `{"kind":"weekly_all"}` {
		t.Fatalf("quota with missing fields %+v raw %s", q, q.Raw)
	}

	// A surface scope is named by its display name too; an empty limits
	// list is a report with no quotas.
	r, _ = ParseUsage(lines(initLine, assistantWith(`{"rate_limits":{"limits":[{"kind":"weekly_scoped","percent":1,"scope":{"model":null,"surface":{"display_name":"Claude Code"}}}]}}`), resultZero))
	if !r.OK || r.Quotas[0].Scope != "Claude Code" {
		t.Fatalf("surface scope: %+v", r)
	}
	r, _ = ParseUsage(lines(initLine, assistantWith(`{"rate_limits":{"limits":[]}}`), resultZero))
	if !r.OK || len(r.Quotas) != 0 {
		t.Fatalf("no rows: %+v", r)
	}
}

// What Claude Code gives instead of a report.
func TestParseNotAvailable(t *testing.T) {
	for name, s := range map[string][]byte{
		"no report":        lines(initLine, assistantWith(""), resultZero),
		"rate_limits null": lines(initLine, assistantWith(`{"session":{},"rate_limits":null}`), resultZero),
		"limits null":      lines(initLine, assistantWith(`{"session":{},"rate_limits":{"limits":null}}`), resultZero),
	} {
		r, err := ParseUsage(s)
		if err != nil || r.OK || r.Reason != ReasonNotAvailable || len(r.Quotas) != 0 {
			t.Errorf("%s: %+v err %v", name, r, err)
		}
	}
}

// Rate limited, where it shows: the sample's text beside a report without
// rows, an assistant message marked rate_limit, a rejected rate_limit_event.
func TestParseRateLimited(t *testing.T) {
	r, err := ParseUsage(sample(t, "rate-limited.jsonl"))
	if err != nil || r.OK || r.Reason != ReasonRateLimited {
		t.Fatalf("sample: %+v err %v", r, err)
	}
	marked := `{"type":"assistant","session_id":"s","error":"rate_limit","message":{"role":"assistant","content":[{"type":"text","text":"x"}]}}`
	if r, _ := ParseUsage(lines(initLine, marked, resultZero)); r.Reason != ReasonRateLimited {
		t.Fatalf("error rate_limit: %+v", r)
	}
	ev := `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected"},"session_id":"s"}`
	if r, _ := ParseUsage(lines(initLine, ev, assistantWith(""), resultZero)); r.Reason != ReasonRateLimited {
		t.Fatalf("rejected event: %+v", r)
	}
	allowed := `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed"},"session_id":"s"}`
	if r, _ := ParseUsage(lines(initLine, allowed, sampleAssistant(t), resultZero)); !r.OK {
		t.Fatalf("allowed event: %+v", r)
	}
}

// A format nestbox does not know is unreadable, with an error saying why.
func TestParseUnreadable(t *testing.T) {
	for name, s := range map[string][]byte{
		"unknown shape sample": sample(t, "unknown-shape.jsonl"),
		"empty":                nil,
		"not json":             []byte("Error: something\n"),
		"no result":            lines(initLine, sampleAssistant(t)),
		"no assistant":         lines(initLine, resultZero),
		"report not object":    lines(initLine, assistantWith(`[1,2]`), resultZero),
		"limits not array":     lines(initLine, assistantWith(`{"rate_limits":{"limits":{"kind":"x"}}}`), resultZero),
		"row not object":       lines(initLine, assistantWith(`{"rate_limits":{"limits":[3]}}`), resultZero),
		"percent a string":     lines(initLine, assistantWith(`{"rate_limits":{"limits":[{"kind":"x","percent":"74%"}]}}`), resultZero),
		"resets_at not a time": lines(initLine, assistantWith(`{"rate_limits":{"limits":[{"kind":"x","resets_at":"soon"}]}}`), resultZero),
		"kind a number":        lines(initLine, assistantWith(`{"rate_limits":{"limits":[{"kind":7}]}}`), resultZero),
	} {
		r, err := ParseUsage(s)
		if err == nil || r.OK || r.Reason != ReasonUnreadable || len(r.Quotas) != 0 {
			t.Errorf("%s: %+v err %v", name, r, err)
		}
	}
	// A line that is not JSON beside a readable stream is skipped.
	s := append([]byte("warning: something printed\n"), sample(t, "usage-report-2.1.323.jsonl")...)
	if r, err := ParseUsage(s); err != nil || !r.OK {
		t.Fatalf("stray line: %+v %v", r, err)
	}
}

// A read that spent usage (a model turn or any cost) is spent_usage, with
// no figures, whatever else the stream holds.
func TestParseSpent(t *testing.T) {
	r, err := ParseUsage(sample(t, "spent-turn.jsonl"))
	if err != nil || r.OK || r.Reason != ReasonSpentUsage || len(r.Quotas) != 0 {
		t.Fatalf("sample: %+v err %v", r, err)
	}
	cost := `{"type":"result","subtype":"success","num_turns":0,"total_cost_usd":0.0001}`
	r, _ = ParseUsage(lines(initLine, sampleAssistant(t), cost))
	if r.OK || r.Reason != ReasonSpentUsage || len(r.Quotas) != 0 {
		t.Fatalf("cost only: %+v", r)
	}
	turn := `{"type":"result","subtype":"success","num_turns":1,"total_cost_usd":0}`
	r, _ = ParseUsage(lines(initLine, sampleAssistant(t), turn))
	if r.OK || r.Reason != ReasonSpentUsage || len(r.Quotas) != 0 {
		t.Fatalf("one turn: %+v", r)
	}
}

// One field of an unexpected type does not drop its line: numbers given as
// strings still count (any non-zero is spent), and an assistant line whose
// error is an object still delivers its report.
func TestParseLenientFields(t *testing.T) {
	for name, res := range map[string]string{
		"num_turns a string":      `{"type":"result","subtype":"success","num_turns":"1","total_cost_usd":0}`,
		"total_cost_usd a string": `{"type":"result","subtype":"success","num_turns":0,"total_cost_usd":"0.01"}`,
		"both strings":            `{"type":"result","subtype":"success","num_turns":"1","total_cost_usd":"0.01"}`,
		"other field odd":         `{"type":"result","subtype":7,"num_turns":1,"total_cost_usd":0,"session_id":{}}`,
	} {
		r, err := ParseUsage(lines(initLine, sampleAssistant(t), res))
		if err != nil || r.OK || r.Reason != ReasonSpentUsage {
			t.Errorf("%s: %+v err %v", name, r, err)
		}
	}
	zero := `{"type":"result","subtype":"success","num_turns":"0","total_cost_usd":"0"}`
	if r, err := ParseUsage(lines(initLine, sampleAssistant(t), zero)); err != nil || !r.OK {
		t.Errorf("zero as strings: %+v err %v", r, err)
	}
	withErr := strings.Replace(sampleAssistant(t), `{"type":"assistant",`, `{"type":"assistant","error":{"type":"unknown","message":"x"},`, 1)
	if !strings.Contains(withErr, `"error":{`) {
		t.Fatal("the sample's assistant line did not take the error")
	}
	if r, err := ParseUsage(lines(initLine, withErr, resultZero)); err != nil || !r.OK || len(r.Quotas) == 0 {
		t.Errorf("assistant error an object: %+v err %v", r, err)
	}
	if r, _ := ParseUsage(lines(initLine, withErr, `{"type":"result","num_turns":"1"}`)); r.Reason != ReasonSpentUsage {
		t.Errorf("assistant error an object, one turn as a string: %+v", r)
	}
}

// The stream of Claude Code 2.1.328: a session row and two weekly rows, reset
// times with fractions of a second kept as given.
func TestParse2_1_328(t *testing.T) {
	r, err := ParseUsage(sample(t, "usage-report-2.1.328.jsonl"))
	if err != nil || !r.OK || r.Source != "2.1.328" || r.Cached != nil {
		t.Fatalf("result %+v err %v", r, err)
	}
	want := []struct {
		kind, scope string
		pct         float64
		resets      time.Time
	}{
		{"session", "", 37, time.Date(2026, 12, 10, 3, 29, 59, 512340000, time.UTC)},
		{"weekly_all", "", 52, time.Date(2026, 12, 14, 11, 59, 59, 512360000, time.UTC)},
		{"weekly_scoped", "Fable", 0, time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)},
	}
	if len(r.Quotas) != len(want) {
		t.Fatalf("%d quotas, want %d: %+v", len(r.Quotas), len(want), r.Quotas)
	}
	for i, w := range want {
		q := r.Quotas[i]
		if q.Kind != w.kind || q.Scope != w.scope || q.Percent == nil || *q.Percent != w.pct || q.ResetsAt == nil ||
			!q.ResetsAt.Equal(w.resets) || q.Severity != "normal" || !json.Valid(q.Raw) {
			t.Errorf("quota %d: %+v (percent %v, resets %v), want %+v", i, q, q.Percent, q.ResetsAt, w)
		}
	}
}
