package usage_test

import (
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/reportdoc"
)

func TestTheReportHasTheReadingBeforeItThoseThatDifferAndTheNewest(t *testing.T) {
	w, h := newWorld(t)
	begin := h.Clock.Now()
	w.record(h, "10m") // 42 % at 0
	for _, pct := range []float64{42, 42, 50, 50, 50} {
		w.SetUsage(good(pct))
		h.Advance(10 * time.Minute)
	}
	part := func(since, until time.Duration) reportdoc.Part[reportdoc.Usage] {
		return core.ReportParts(w.c, reportdoc.Period{Since: begin.Add(since), Until: begin.Add(until)}).Usage
	}
	at := func(p reportdoc.Part[reportdoc.Usage]) (out []string) {
		for _, r := range p.Rows {
			out = append(out, r.ReadAt)
		}
		return out
	}
	time := func(d time.Duration) string { return begin.Add(d).UTC().Format("2006-01-02T15:04:05Z") }
	const m = 60_000_000_000
	got := part(15*m, 55*m)
	if g := at(got); got.State != reportdoc.OK || len(g) != 3 || g[0] != time(10*m) || g[1] != time(30*m) || g[2] != time(50*m) {
		t.Fatalf("the readings of %v: %s", g, got.State)
	}
	if r := got.Rows[1]; *r.Login != "01234567" || r.State != "ok" || *r.Quotas[0].Percent != 50 || *r.Quotas[0].ResetsAt != "2026-12-01T14:00:00Z" ||
		r.Quotas[0].Kind != "five_hour" || *r.Quotas[0].Severity != "ok" {
		t.Fatalf("a row: %+v", r)
	}
	// With nothing new in the period the newest one says what still holds.
	if g := at(part(51*m, 55*m)); len(g) != 1 || g[0] != time(50*m) {
		t.Fatalf("nothing new: %v", g)
	}
	// A reading that failed is one that differs, with its reason.
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonTimeout})
	h.Advance(10 * m)
	if p := part(55*m, 60*m); len(p.Rows) != 2 || p.Rows[1].State != "unavailable" || *p.Rows[1].Reason != "timeout" || p.Rows[1].Quotas == nil {
		t.Fatalf("a failed reading: %+v", p.Rows)
	}
	w.settings(h, "[usage]\nrecord = false\n")
	if p := part(0, 60*m); p.State != reportdoc.Off || p.Rows == nil || len(p.Rows) != 0 {
		t.Fatalf("with the record off: %+v", p)
	}
}

func TestAPeriodBeforeAnyReadingHasAnEmptyList(t *testing.T) {
	w, h := newWorld(t)
	w.record(h, "10m")
	p := core.ReportParts(w.c, reportdoc.Period{Since: h.Clock.Now().Add(-2 * time.Hour), Until: h.Clock.Now().Add(-time.Hour)}).Usage
	if p.State != reportdoc.OK || p.Rows == nil || len(p.Rows) != 0 {
		t.Fatalf("%+v", p)
	}
}

func TestAReadingThatIsKeptIsTold(t *testing.T) {
	w, h := newWorld(t)
	w.record(h, "10m")
	told := 0
	w.c.On(core.OnNotify(core.NotifyUsageKept, core.Report, func(any) { told++ }))
	h.Advance(10 * time.Minute)
	if told != 1 {
		t.Fatalf("told %d times of one reading", told)
	}
	w.settings(h, "[usage]\nrecord = false\n")
	h.Advance(time.Minute)
	query(t, h)
	if told != 1 {
		t.Fatal("told of one that was not kept")
	}
}

func TestAReportMadeAtAReadingHasThatReading(t *testing.T) {
	w, h := newWorld(t)
	h.Advance(300 * time.Millisecond) // a reading comes within a second, and a report is made up to a whole one
	w.record(h, "10m")
	var newest float64
	w.c.On(core.OnNotify(core.NotifyUsageKept, core.Report, func(any) {
		rows := core.ReportParts(w.c, reportdoc.Period{Since: h.Clock.Now().Add(-time.Hour), Until: h.Clock.Now().Truncate(time.Second)}).Usage.Rows
		newest = *rows[len(rows)-1].Quotas[0].Percent
	}))
	w.SetUsage(good(77))
	h.Advance(10 * time.Minute)
	if newest != 77 {
		t.Fatalf("the newest in the report is %g %%", newest)
	}
}
