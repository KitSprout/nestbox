package usage_test

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
	"nestbox/internal/usage"
)

// render prints a command's reply as the command does, in UTC.
func render(t *testing.T, h *coretest.Harness, command string, reply any) string {
	t.Helper()
	old := time.Local
	time.Local = time.UTC
	defer func() { time.Local = old }()
	b, err := json.Marshal(reply)
	must(t, err)
	for _, d := range h.W.Declarations() {
		if d.Module() != usage.Name {
			continue
		}
		for _, c := range d.Commands() {
			if c.Name == command {
				var out bytes.Buffer
				if c.JSON != nil && c.Shaped() && !c.TextOfReply {
					b = coretest.AnswerOf(t, d, command, string(b))
				}
				must(t, c.Render(b, textfmt.New(&out, textfmt.Plain, 0)))
				return out.String()
			}
		}
	}
	t.Fatalf("no command %q", command)
	return ""
}

func TestCommandTextGivesEachQuotaWithPercentResetAndSource(t *testing.T) {
	w, h := newWorld(t)
	text := render(t, h, "usage", query(t, h))
	// The only login needs no column; a quota is named as Claude Code's
	// /usage names it.
	for _, want := range []string{"QUOTA  USED  RESETS  SEVERITY\n", "Current session  42%  2026-12-01 14:00  ok\n",
		"\nRead 2026-12-01 09:00 by Claude Code 2.1.350 /usage.\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in\n%s", want, text)
		}
	}
	_ = w
}

func TestCommandTextSaysWhyAReadFailedAndThatAnEarlierFigureIsOne(t *testing.T) {
	w, h := newWorld(t)
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonRateLimited})
	text := render(t, h, "usage", query(t, h))
	if !regexp.MustCompile(`(?m)^Usage not read at 2026-12-01 09:00: the usage backend gave no figures this time; run 'nestbox usage' again later\.$`).MatchString(text) {
		t.Fatal(text)
	}
	// Given again a moment later, its time says it is the same reading.
	h.Advance(5 * time.Second)
	if text := render(t, h, "usage", query(t, h)); strings.Contains(text, "earlier") || !strings.Contains(text, "Usage not read at 2026-12-01 09:00:") {
		t.Fatal(text)
	}
}

func TestTheHistoryCommandIsAListCutAtFiftyWithTheFiltersAsOptions(t *testing.T) {
	_, h := newWorld(t)
	for _, d := range h.W.Declarations() {
		if d.Module() != usage.Name {
			continue
		}
		for _, c := range d.Commands() {
			if c.Name != "usage history" {
				continue
			}
			if c.List == nil || c.List.Rows != "records" || c.List.Limit != 50 || c.Render != nil {
				t.Fatalf("list %+v", c.List)
			}
			var names []string
			for _, f := range c.Flags {
				names = append(names, f.Name)
			}
			if strings.Join(names, " ") != "since until kind login" {
				t.Fatalf("options %v", names)
			}
			return
		}
	}
	t.Fatal("no usage history command")
}

func TestTheTimeCommandGivesTheZone(t *testing.T) {
	_, h := newWorld(t)
	var tm usage.TimeReply
	h.Decode(h.Call(coretest.Terminal(), false, usage.OpTime, nil), &tm)
	text := render(t, h, "time", tm)
	// The time with its seconds, then the zone once: its offset and name.
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d  zone [+-]\d\d:\d\d \(` + regexp.QuoteMeta(tm.TimeZone) + `\)\n$`).MatchString(text) {
		t.Errorf("the time's form: %q", text)
	}
}

func TestEveryCommandNamesAnOperationAndIsAListOrHasARenderer(t *testing.T) {
	_, h := newWorld(t)
	for _, d := range h.W.Declarations() {
		if d.Module() != usage.Name {
			continue
		}
		for _, c := range d.Commands() {
			if c.Kind != decl.CommandQuery || c.Render == nil && c.List == nil || !strings.HasPrefix(c.Synopsis, "nestbox "+c.Name) {
				t.Fatalf("%+v", c)
			}
		}
	}
}

// A reset time before the reading is not shown as the next one: the text
// says it has passed, so the figure is older than that reset.
func TestAResetTimeBeforeTheReadingIsShownAsPassed(t *testing.T) {
	_, h := newWorld(t)
	reply := map[string]any{"schema": 1, "host": "box", "logins": []any{map[string]any{
		"state": "ok", "read_at": "2026-12-16T11:22:58Z", "source": "claude /usage (2.1.350)",
		"quotas": []any{
			map[string]any{"kind": "weekly_all", "percent": 12, "resets_at": "2026-12-01T11:59:59Z", "severity": "normal"},
			map[string]any{"kind": "weekly_scoped", "scope": "Fable", "percent": 68, "resets_at": "2026-12-22T12:00:00Z", "severity": "normal"},
			map[string]any{"kind": "session", "percent": 3, "resets_at": "2026-12-16T14:00:00Z", "severity": "warning"}}}}}
	text := render(t, h, "usage", reply)
	// Claude Code's /usage marks no severity while it is normal.
	for _, want := range []string{"Current week (all models)  12%  2026-12-01 11:59  -\n",
		"Current week (Fable)  68%  2026-12-22 12:00  -\n",
		"Current session  3%  2026-12-16 14:00  warning\n",
		"warning: the reset time of Current week (all models) has passed; Claude Code gave figures from before it\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
}
