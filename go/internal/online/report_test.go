package online

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/reportdoc"
)

func TestTheReportHasEachFoldersDaysThePeriodTouches(t *testing.T) {
	f := newDay(t, plus14) // 23:00 on 1 December
	begin := f.h.Clock.Now()
	f.h.Advance(26 * time.Hour) // 01:00 on 3 December
	days := func(since, until time.Duration) (out []string) {
		p := core.ReportParts(f.w.c, reportdoc.Period{Since: begin.Add(since), Until: begin.Add(until)}).FolderDays
		if p.State != reportdoc.OK || p.Rows == nil {
			t.Fatalf("%+v", p)
		}
		for _, r := range p.Rows {
			if r.Folder == "a" {
				out = append(out, r.Day)
			}
		}
		return out
	}
	for _, c := range []struct {
		since, until time.Duration
		want         []string
	}{
		{0, 26 * time.Hour, []string{"2026-12-01", "2026-12-02", "2026-12-03"}},
		{time.Hour, 24 * time.Hour, []string{"2026-12-02"}}, // from midnight to the next: neither day beside it
		{2 * time.Hour, 26 * time.Hour, []string{"2026-12-02", "2026-12-03"}},
	} {
		if got := days(c.since, c.until); !slices.Equal(got, c.want) {
			t.Errorf("%s to %s: %v, want %v", c.since, c.until, got, c.want)
		}
	}
}

func TestTodayInTheReportIsUpToDateAndSaysWhatTheFoldersHistorySays(t *testing.T) {
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(minutes(5))
	f.h.Keeper.Exit("a", 1)
	f.net.down = true
	f.h.Settle()
	f.h.Advance(minutes(2) + 30*time.Second) // between two of the times the record is written at
	now := f.h.Clock.Now()
	p := core.ReportParts(f.w.c, reportdoc.Period{Since: now.Add(-time.Hour), Until: now}).FolderDays
	i := slices.IndexFunc(p.Rows, func(r reportdoc.FolderDay) bool { return r.Folder == "a" })
	if i < 0 || p.Rows[i].OfflineSeconds < 150 {
		t.Fatalf("today: %+v", p.Rows)
	}
	if day := reportdoc.FolderDay(f.mustRow("a", "2026-12-01")); !reflect.DeepEqual(p.Rows[i], day) {
		t.Fatalf("in the report %+v, in the history %+v", p.Rows[i], day)
	}
}

// The report's rows are the history's, member by member.
func TestAFoldersDayInTheReportIsTheHistorysRow(t *testing.T) {
	a, b := reflect.TypeFor[DayRow](), reflect.TypeFor[reportdoc.FolderDay]()
	if a.NumField() != b.NumField() {
		t.Fatalf("%d members, %d in the report", a.NumField(), b.NumField())
	}
	for i := range a.NumField() {
		if x, y := a.Field(i), b.Field(i); x.Name != y.Name || x.Type != y.Type || x.Tag != y.Tag {
			t.Errorf("%s %s %s, in the report %s %s %s", x.Name, x.Type, x.Tag, y.Name, y.Type, y.Tag)
		}
	}
}

func TestWithTheRecordOffTheReportSaysSo(t *testing.T) {
	f := newDay(t, time.UTC)
	f.writeSettings("[folders]\nhistory = false\n")
	p := core.ReportParts(f.w.c, reportdoc.Period{Since: f.h.Clock.Now().Add(-time.Hour), Until: f.h.Clock.Now()}).FolderDays
	if p.State != reportdoc.Off || p.Rows == nil || len(p.Rows) != 0 {
		t.Fatalf("%+v", p)
	}
}
