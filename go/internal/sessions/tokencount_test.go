package sessions_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/logx"
)

// callIn writes a transcript with one call of session at a time, under
// the config folder the services use.
func (w *world) callIn(session string, at time.Time) {
	w.t.Helper()
	path := filepath.Join(w.Layout.ConfigDir, "projects", "-srv-web", session+".jsonl")
	text := `{"type":"session-owner","sessionId":"` + session + `","organizationUuid":"acme"}` + "\n" +
		`{"type":"assistant","sessionId":"` + session + `","timestamp":"` + at.UTC().Format(time.RFC3339Nano) + `","message":{"id":"m-` + session +
		`","model":"large","usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":9,` +
		`"cache_creation":{"ephemeral_1h_input_tokens":4}}}}` + "\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		w.t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		w.t.Fatal(err)
	}
}

func TestTheTokensOfAnHourComeFromTheServicesTranscripts(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	hour := w.Clock.Now().UTC().Truncate(time.Hour)
	w.callIn("s1", hour.Add(20*time.Minute))
	rows, err := core.CountTokens(w.c, hour, hour.Add(time.Hour))(context.Background())
	if err != nil || len(rows) != 1 {
		t.Fatalf("%+v %v", rows, err)
	}
	r := rows[0]
	if r.Organization != claudecli.HashID("acme") || r.Hour != hour.Format(time.RFC3339) || r.Login != nil || r.Model != "large" || r.Calls != 1 ||
		r.Input != 1 || r.Output != 2 || r.CacheRead != 3 || r.CacheWrite5m != 5 || r.CacheWrite1h != 4 {
		t.Fatalf("%+v", r)
	}
}

func TestTurnsWithoutAnyCallAreACountThatFailedAndNotNothingUsed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	hour := w.Clock.Now().UTC().Truncate(time.Hour) // the clock starts on the hour
	count := func(from, to time.Duration) (int, string) {
		rows, err := core.CountTokens(w.c, hour.Add(from), hour.Add(to))(context.Background())
		return len(rows), logx.CodeOf(err)
	}
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Advance(20 * time.Minute)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]any{"prompt": "x"})
	w.Signal("web", "cse_a", "Stop", nil)
	w.Advance(3 * time.Hour)
	if n, code := count(0, time.Hour); n != 0 || code != "no_calls" {
		t.Fatalf("the hour of the turn: %d rows, %q", n, code)
	}
	if n, code := count(time.Hour, 3*time.Hour); n != 0 || code != "" {
		t.Fatalf("hours without a turn: %d rows, %q", n, code)
	}
	// Just after the hour its last answers can still be missing.
	if n, code := count(0, 65*time.Minute); n != 0 || code != "" {
		t.Fatalf("five minutes after the hour: %d rows, %q", n, code)
	}
	w.callIn("s1", hour.Add(21*time.Minute))
	if n, code := count(0, time.Hour); n != 1 || code != "" {
		t.Fatalf("with the call: %d rows, %q", n, code)
	}
	// A turn an early look recorded in this hour can be of the one before.
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]any{"prompt": "x"})
	w.Signal("web", "cse_a", "Stop", nil)
	w.Advance(time.Hour) // from 12:20 on; the look that sees the turn is minutes later
	if n, code := count(3*time.Hour, 4*time.Hour); n != 0 || code != "no_calls" {
		t.Fatalf("the next hour with a turn: %d rows, %q", n, code)
	}
}

func TestATurnClaudeCodeAnsweredItselfUsedNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	hour := w.Clock.Now().UTC().Truncate(time.Hour)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Advance(20 * time.Minute)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]any{"prompt": "x"})
	w.Signal("web", "cse_a", "Stop", nil)
	w.Advance(3 * time.Hour)
	path := filepath.Join(w.Layout.ConfigDir, "projects", "-srv-web", "s1.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"type":"assistant","sessionId":"s1","timestamp":"`+hour.Add(20*time.Minute).Format(time.RFC3339)+
		`","message":{"id":"x","model":"<synthetic>","usage":{}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, hour.Add(20*time.Minute), hour.Add(20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if rows, err := core.CountTokens(w.c, hour, hour.Add(time.Hour))(context.Background()); err != nil || len(rows) != 0 {
		t.Fatalf("%v %v", rows, err)
	}
}

func TestACountInAFormNotKnownSaysSo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	hour := w.Clock.Now().UTC().Truncate(time.Hour)
	path := filepath.Join(w.Layout.ConfigDir, "projects", "-srv-web", "s1.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"type":"assistant","message":{}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, hour, hour); err != nil {
		t.Fatal(err)
	}
	if _, err := core.CountTokens(w.c, hour, hour.Add(time.Hour))(context.Background()); logx.CodeOf(err) != "form_unknown" {
		t.Fatalf("%v", err)
	}
}

// One line that no version reads keeps the hours since unknown for a week and not for good:
// then every hour but that one is given, and the log names it once.
func TestAnHourThatNoVersionReadsIsGivenUpAfterAWeek(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	hour := w.Clock.Now().UTC().Truncate(time.Hour)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Advance(20 * time.Minute)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]any{"prompt": "x"})
	w.Signal("web", "cse_a", "Stop", nil)
	w.callIn("s1", hour.Add(20*time.Minute))
	w.callIn("s2", hour.Add(80*time.Minute))
	bad := filepath.Join(w.Layout.ConfigDir, "projects", "-srv-web", "s3.jsonl")
	if err := os.WriteFile(bad, []byte(`{"type":"assistant","timestamp":"`+hour.Add(25*time.Minute).Format(time.RFC3339)+`","message":{}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(bad, hour.Add(25*time.Minute), hour.Add(25*time.Minute)); err != nil {
		t.Fatal(err)
	}
	count := func(to time.Duration) (hours []string, code string) {
		rows, err := core.CountTokens(w.c, hour, hour.Add(to))(context.Background())
		for _, r := range rows {
			hours = append(hours, r.Hour)
		}
		return hours, logx.CodeOf(err)
	}
	said := func() int { return len(w.Logs.Find("", "sessions.tokens", "", "")) }
	w.Clock.Sleep(7*24*time.Hour + 39*time.Minute) // a minute less than the hour is over for a week
	w.Settle()
	if hours, code := count(3 * time.Hour); len(hours) != 0 || code != "form_unknown" || said() != 0 {
		t.Fatalf("within the week: %v %q, %d lines in the log", hours, code, said())
	}
	w.Clock.Sleep(time.Minute)
	w.Settle()
	for range 2 {
		if hours, code := count(3 * time.Hour); len(hours) != 1 || hours[0] != hour.Add(time.Hour).Format(time.RFC3339) || code != "" || said() != 1 {
			t.Fatalf("after it: %v %q, %d lines in the log", hours, code, said())
		}
	}
	// That the hour had turns is no reason to find no count.
	if hours, code := count(time.Hour); len(hours) != 0 || code != "" {
		t.Fatalf("the hour alone: %v %q", hours, code)
	}
}

func TestTheCostIsAtThePricesClaudeCodeKeepsAndWithoutThemTheTokensAreGivenAllTheSame(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	hour := w.Clock.Now().UTC().Truncate(time.Hour)
	path := filepath.Join(w.Layout.ConfigDir, "projects", "-srv-web", "s1.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"type":"assistant","sessionId":"s1","timestamp":"`+hour.Add(20*time.Minute).Format(time.RFC3339)+
		`","message":{"id":"m1","model":"large","usage":{"speed":"standard","input_tokens":1000,"output_tokens":2000,"cache_read_input_tokens":0,`+
		`"cache_creation_input_tokens":0}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, hour, hour); err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		file string
		want float64 // 0: not known
		logs int     // so far
	}{
		{"", 0, 1},
		{`{"additionalModelCostsCache":{"large":{"inputTokens":100,"outputTokens":200}}}`, 0.5, 1},
		{`{"additionalModelCostsCache":{"large":{"inputTokens":200,"outputTokens":400}}}`, 1, 1},
		{`{"additionalModelCostsCache":{"small":{"inputTokens":200,"outputTokens":400}}}`, 0, 1},
		{`{"additionalModelCostsCache":"later"}`, 0, 2},
		{`{"additionalMod`, 0, 3},
	} {
		if c.file != "" {
			if err := os.WriteFile(w.Layout.GlobalConfig(), []byte(c.file), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		rows, err := core.CountTokens(w.c, hour, hour.Add(time.Hour))(context.Background())
		if err != nil || len(rows) != 1 || rows[0].Output != 2000 || (rows[0].CostUSD != nil) != (c.want != 0) ||
			c.want != 0 && *rows[0].CostUSD != c.want {
			t.Errorf("%d: %+v %v", i, rows, err)
		}
		if n := len(w.Logs.Find("", "sessions.prices", "", "")); n != c.logs {
			t.Errorf("%d: %d lines in the log, want %d", i, n, c.logs)
		}
	}
}
