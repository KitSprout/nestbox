package usage_test

import (
	"fmt"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/store"
)

// limitNow is the usage limit that others are told, by its hours after the start.
func (w *world) limitNow() string {
	w.t.Helper()
	var l records.UsageLimit
	if err := w.c.Tx(func(tx *store.Tx) error { l = records.UsageLimitOf(w.c, tx); return nil }); err != nil {
		w.t.Fatal(err)
	}
	if !l.Met {
		return "none"
	}
	hours := func(t time.Time) string {
		if t.IsZero() {
			return "?"
		}
		return fmt.Sprint(t.Sub(coretest.Start).Round(time.Minute).Hours())
	}
	return "since " + hours(l.Since) + " until " + hours(l.Reset)
}

type quota struct {
	percent float64
	scope   string
	reset   float64 // in hours after the start; 0: not said
}

func quotas(list ...quota) claudecli.UsageResult {
	r := claudecli.UsageResult{OK: true, Source: "2.1.350"}
	for i, q := range list {
		out := claudetext.Quota{Kind: fmt.Sprint("limit", i), Scope: q.scope, Percent: &q.percent}
		if q.reset > 0 {
			at := coretest.Start.Add(time.Duration(q.reset * float64(time.Hour)))
			out.ResetsAt = &at
		}
		r.Quotas = append(r.Quotas, out)
	}
	return r
}

func TestAReadingTellsOfTheLimitThatIsMetUntilItsReset(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		what, want string
		read       claudecli.UsageResult
	}{
		{"not used up", "none", quotas(quota{99, "", 5}, quota{40, "", 90})},
		{"used up", "since 0 until 5", quotas(quota{100, "", 5}, quota{40, "", 90})},
		{"two of them", "since 0 until 90", quotas(quota{100, "", 5}, quota{101, "", 90})},
		{"one without an end", "since 0 until ?", quotas(quota{100, "", 5}, quota{100, "", 0})},
		{"a model's alone", "none", quotas(quota{100, "Opus", 5}, quota{40, "", 90})},
	} {
		w, h := newWorld(t)
		w.SetUsage(c.read)
		query(t, h)
		if got := w.limitNow(); got != c.want {
			t.Errorf("%s: %s, want %s", c.what, got, c.want)
		}
	}
}

func TestTheLimitStandsOverAReadThatFailsAndARestartAndGoesWithItsReset(t *testing.T) {
	t.Parallel()
	w, h := newWorldWith(t, "[usage]\nrecord = true\ninterval = \"1h\"\n")
	told := 0
	w.c.On(core.OnNotify(core.NotifyUsageLimit, core.Act, func(any) { told++ }))
	w.SetUsage(quotas(quota{100, "", 5}))
	h.Advance(time.Hour + time.Minute)
	was := w.limitNow()
	if was == "none" || told != 1 {
		t.Fatalf("read: %s, told %d times", was, told)
	}
	w.SetUsage(quotas(quota{100, "", 5.005})) // the backend's reset moves by moments
	h.Advance(time.Hour)
	if got := w.limitNow(); got != was {
		t.Errorf("read again: %s, before %s", got, was)
	}
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonRateLimited})
	h.Advance(time.Hour)
	h.Restart()
	h.Settle()
	if got := w.limitNow(); got == "none" {
		t.Errorf("after a read that failed and a restart: %s", got)
	}
	h.Advance(2 * time.Hour)
	if got := w.limitNow(); got != "none" {
		t.Errorf("after its reset: %s", got)
	}
}

func TestTheLimitIsThatOfTheAccountInUse(t *testing.T) {
	t.Parallel()
	w, h := newWorld(t)
	w.use(h, first)
	w.SetUsage(quotas(quota{100, "", 5}))
	query(t, h)
	w.use(h, second)
	if got := w.limitNow(); got != "none" {
		t.Errorf("of another account: %s", got)
	}
	w.use(h, first)
	if got := w.limitNow(); got == "none" {
		t.Error("of the account that is in use again: none")
	}
}

func TestAReadThatFailsLeavesTheLimitAndOneWithoutAnEndCountsAnew(t *testing.T) {
	t.Parallel()
	w, h := newWorld(t)
	w.SetUsage(quotas(quota{100, "", 0}))
	query(t, h)
	h.Advance(2 * time.Hour)
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonRateLimited})
	query(t, h)
	if got := w.limitNow(); got != "since 0 until ?" {
		t.Errorf("after a read that failed: %s", got)
	}
	h.Advance(time.Hour)
	w.SetUsage(quotas(quota{100, "", 0}))
	query(t, h)
	if got := w.limitNow(); got != "since 3 until ?" {
		t.Errorf("still met: %s", got)
	}
}
