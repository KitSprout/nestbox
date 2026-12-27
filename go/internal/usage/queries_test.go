package usage_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/coretest"
	"nestbox/internal/usage"
)

func TestTimeGivesDateTimeZoneAndOffset(t *testing.T) {
	t.Setenv("TZ", "Asia/Taipei")
	_, h := newWorld(t)
	var r usage.TimeReply
	h.Decode(h.Call(coretest.Terminal(), false, usage.OpTime, nil), &r)
	now, err := time.Parse(time.RFC3339, r.Now)
	if err != nil || !now.Equal(h.Clock.Now()) {
		t.Fatalf("now %q: %v", r.Now, err)
	}
	if r.UTC != "2026-12-01T09:00:00Z" || r.TimeZone != "Asia/Taipei" || r.Schema != 1 || r.Host != "box" ||
		!strings.HasSuffix(r.Now, r.UTCOffset) && r.UTCOffset != "+00:00" {
		t.Fatalf("%+v", r)
	}
}

func TestStructuredReplyFieldsAreTheDocumentedOnes(t *testing.T) {
	w, h := newWorld(t)
	w.record(h, "10m")
	keys := func(op string, args any) map[string]any {
		t.Helper()
		var m map[string]any
		h.Decode(h.Call(coretest.Terminal(), false, op, args), &m)
		return m
	}
	has := func(what string, m map[string]any, want ...string) {
		t.Helper()
		got := make([]string, 0, len(m))
		for k := range m {
			got = append(got, k)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("%s fields %v, want %v", what, got, want)
		}
	}
	u := keys(usage.OpUsage, nil)
	has("usage", u, "schema", "host", "observed_at", "logins")
	login := u["logins"].([]any)[0].(map[string]any)
	has("login", login, "login", "state", "reason", "read_at", "reused", "reuse_reason", "cached", "source", "plan", "quotas")
	has("quota", login["quotas"].([]any)[0].(map[string]any), "kind", "scope", "percent", "resets_at", "severity", "raw")
	hist := keys(usage.OpHistory, nil)
	has("history", hist, "schema", "host", "truncated", "total", "records", "recording")
	has("recording", hist["recording"].(map[string]any), "on", "interval", "retention", "session_reads_per_hour")
	rec := hist["records"].([]any)[0].(map[string]any)
	has("record", rec, "id", "trigger", "summary", "login", "state", "reason", "read_at", "reused", "reuse_reason", "cached", "source", "plan", "quotas", "answer")
	has("time", keys(usage.OpTime, nil), "schema", "host", "now", "utc", "time_zone", "utc_offset")
	// A value Claude Code does not give stays, as null.
	var raw map[string]json.RawMessage
	h.Decode(h.Call(coretest.Terminal(), false, usage.OpUsage, nil), &raw)
	if !strings.Contains(string(raw["logins"]), `"scope":null`) || !strings.Contains(string(raw["logins"]), `"reason":null`) {
		t.Fatalf("%s", raw["logins"])
	}
}

func TestToolsGiveTextAndTheirOperationsAreQueriesNeedingNoConfirmation(t *testing.T) {
	inZonePlus8(t)
	_, h := newWorld(t)
	text := toolQuery(t, h, "entry", "session-a")
	for _, want := range []string{"Current session  42%", "42%", "2026-12-01 22:00", "ok", "Host ", "observed "} {
		if !strings.Contains(text, want) {
			t.Fatalf("a tool's text carries %q:\n%s", want, text)
		}
	}
	for _, d := range h.W.Declarations() {
		if d.Module() != usage.Name {
			continue
		}
		for _, op := range d.Ops() {
			if op.Kind.String() != "query" {
				t.Fatalf("%s is not a query", op.Name)
			}
		}
		if len(d.Tools()) != 2 || len(d.Commands()) != 3 {
			t.Fatalf("tools %d commands %d", len(d.Tools()), len(d.Commands()))
		}
		for _, tl := range d.Tools() {
			if tl.EntryOnly || tl.Confirm != 0 {
				t.Fatalf("tool %s must be open to every session without confirmation", tl.Name)
			}
		}
	}
}

func TestHistoryFiltersByTimeLoginKindAndLimit(t *testing.T) {
	w, h := newWorld(t)
	w.record(h, "10m")
	two := good(10)
	pct := 90.0
	two.Quotas = append(two.Quotas, claudetext.Quota{Kind: "seven_day", Percent: &pct, Severity: "warn"})
	w.SetUsage(two)
	h.Advance(10 * time.Minute)
	w.SetAuth(claudecli.Auth{LoggedIn: true, Method: claudecli.MethodClaudeAI, EmailHash: "ffffffff00000000"})
	h.Advance(time.Hour)
	all := history(t, h, usage.HistoryArgs{})
	if len(all.Records) != 8 || all.Truncated {
		t.Fatalf("%d records", len(all.Records))
	}
	if all.Total != 8 {
		t.Fatalf("total %d", all.Total)
	}
	if r := history(t, h, usage.HistoryArgs{Limit: 3}); len(r.Records) != 3 || !r.Truncated || r.Total != 8 {
		t.Fatalf("%+v", r)
	}
	if r := history(t, h, usage.HistoryArgs{Since: "30m"}); len(r.Records) != 4 {
		t.Fatalf("since 30m: %d", len(r.Records))
	}
	if r := history(t, h, usage.HistoryArgs{Until: "2026-12-01T09:10:00Z"}); len(r.Records) != 2 {
		t.Fatalf("until: %d", len(r.Records))
	}
	if r := history(t, h, usage.HistoryArgs{Since: "2026-12-01T09:05:00Z", Until: "2026-12-01T09:15:00Z"}); len(r.Records) != 1 {
		t.Fatalf("range: %d", len(r.Records))
	}
	r := history(t, h, usage.HistoryArgs{Kind: "seven_day"})
	if len(r.Records) != 7 || len(r.Records[0].Quotas) != 1 || r.Records[0].Quotas[0].Kind != "seven_day" {
		t.Fatalf("a kind keeps the readings that have it and its quotas only: %d %+v", len(r.Records), r.Records[0].Quotas)
	}
	if r := history(t, h, usage.HistoryArgs{Login: "FFFFFFFF"}); len(r.Records) != 6 || *r.Records[0].Login != "ffffffff" {
		t.Fatalf("%+v", r.Records)
	}
	if r := history(t, h, usage.HistoryArgs{Login: "01234567"}); len(r.Records) != 2 {
		t.Fatalf("%d", len(r.Records))
	}
}

func TestAToolCallIsCutAtFiftyRowsAndACommandGetsEveryRow(t *testing.T) {
	w, h := newWorld(t)
	w.record(h, "5m")
	h.Advance(5 * time.Minute * 54)
	r := history(t, h, usage.HistoryArgs{})
	if len(r.Records) != 55 || r.Truncated {
		t.Fatalf("a command call: %d records, truncated %v", len(r.Records), r.Truncated)
	}
	text := toolText(t, h, "entry", "session-a", usage.OpHistory, usage.HistoryArgs{})
	if n := strings.Count(text, "Current session 42%"); n != 50 {
		t.Fatalf("a tool call: %d rows\n%s", n, text)
	}
	if !strings.Contains(text, "5 more") {
		t.Fatalf("a tool call tells what is left out:\n%s", text)
	}
	for _, a := range []usage.HistoryArgs{{Limit: -1}, {Since: "yesterday-ish"}, {Until: "-5m"}} {
		if e := failure(t, h.Call(coretest.Terminal(), false, usage.OpHistory, a)); e.Exit != api.ExitUsage {
			t.Fatalf("%+v: %+v", a, e)
		}
	}
	viaTool := toolText(t, h, "entry", "session-a", usage.OpHistory, usage.HistoryArgs{Limit: 2})
	if !strings.Contains(viaTool, "53 more") || !strings.Contains(viaTool, "Recording is on") {
		t.Fatalf("%s", viaTool)
	}
}

func TestNoSessionChangesOrDeletesUsageRecords(t *testing.T) {
	_, h := newWorld(t)
	for _, d := range h.W.Declarations() {
		if d.Module() != usage.Name {
			continue
		}
		for _, op := range d.Ops() {
			if strings.Contains(op.Name, "delete") || strings.Contains(op.Name, "set") || strings.Contains(op.Name, "clear") {
				t.Fatalf("operation %s", op.Name)
			}
		}
	}
}

func TestAToolAnswersTextCarryingTheFields(t *testing.T) {
	inZonePlus8(t)
	w, h := newWorld(t)
	w.record(h, "10m")
	for _, tool := range []string{usage.OpUsage, usage.OpHistory} {
		resp := h.Tool("entry", "session-a", tool, map[string]any{})
		var text string
		h.Decode(resp, &text)
		if !resp.OK || text == "" || strings.HasPrefix(text, "{") {
			t.Errorf("%s: %s", tool, resp.Data)
		}
	}
	var text string
	h.Decode(h.Tool("entry", "session-a", usage.OpHistory, map[string]any{}), &text)
	if !strings.Contains(text, "FIGURES") || !strings.Contains(text, "Current session 42% (resets 2026-12-01 22:00, ok)") ||
		!strings.Contains(text, "Recording is on (every 10m, kept 90d)") {
		t.Errorf("history text:\n%s", text)
	}
	// A tool never answers structured data, whatever it is given.
	var asked string
	h.Decode(h.Tool("entry", "session-a", usage.OpHistory, map[string]any{"json": true}), &asked)
	if strings.HasPrefix(asked, "{") {
		t.Errorf("json: %s", asked)
	}
	for _, d := range h.W.Declarations() {
		for _, tl := range d.Tools() {
			if d.Module() == usage.Name && strings.Contains(string(tl.Schema), `"json"`) {
				t.Errorf("tool %s has a json argument", tl.Name)
			}
		}
	}
}

func TestOnlyAToolsLimitIsBoundedByTheLargestValue(t *testing.T) {
	_, h := newWorld(t)
	if r := h.Tool("entry", "session-a", usage.OpHistory, map[string]any{"limit": 501}); r.OK {
		t.Error("a tool's limit above the largest is refused")
	}
	if r := h.Call(coretest.Terminal(), false, usage.OpHistory, usage.HistoryArgs{Limit: 501}); !r.OK {
		t.Errorf("a command's limit above the largest is taken: %+v", r.Error)
	}
	if r := h.Call(coretest.Terminal(), false, usage.OpHistory, usage.HistoryArgs{Limit: -1}); r.OK {
		t.Error("a negative limit is refused")
	}
}
