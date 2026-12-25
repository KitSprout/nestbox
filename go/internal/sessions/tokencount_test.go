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
	w := newWorld(t, "2.1.336", nil)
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
	w := newWorld(t, "2.1.336", nil)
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
	w := newWorld(t, "2.1.336", nil)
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
	w := newWorld(t, "2.1.336", nil)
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
