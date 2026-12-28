package backup

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"nestbox/internal/schedule"
)

// earlierLast, earlierNext and earlierDue are the backup's own arithmetic from
// before it took its times from a schedule. They stay here to show that nothing
// else has changed than what a change of the clock had wrong.
func earlierLast(now time.Time, hour, minute int) time.Time {
	slot := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if now.Before(slot) {
		slot = time.Date(now.Year(), now.Month(), now.Day()-1, hour, minute, 0, 0, now.Location())
	}
	return slot
}

func earlierNext(now time.Time, hour, minute int) time.Time {
	s := earlierLast(now, hour, minute)
	return time.Date(s.Year(), s.Month(), s.Day()+1, hour, minute, 0, 0, s.Location())
}

func earlierDue(now, last time.Time, hour, minute int) bool {
	return last.Before(earlierLast(now, hour, minute))
}

// moments calls f with moments of the year 2026 in the zone and with one a second
// after each: every fifth minute of the days on which the clock changes and of
// those beside them, since all times here are at one, and every 407th minute of
// the year.
func moments(zone *time.Location, f func(time.Time)) {
	offset := func(t time.Time) int { _, o := t.In(zone).Zone(); return o }
	begin, end := time.Date(2026, 1, 1, 0, 0, 0, 0, zone), time.Date(2027, 1, 1, 0, 0, 0, 0, zone)
	for day := begin.UTC().Truncate(24 * time.Hour); day.Before(end); day = day.AddDate(0, 0, 1) {
		if offset(day.AddDate(0, 0, -1)) == offset(day.AddDate(0, 0, 2)) {
			continue
		}
		for m := 0; m < 24*60; m += 5 {
			f(day.Add(time.Duration(m) * time.Minute).In(zone))
			f(day.Add(time.Duration(m)*time.Minute + time.Second).In(zone))
		}
	}
	for t := begin; t.Before(end); t = t.Add(407 * time.Minute) {
		f(t)
		f(t.Add(time.Second))
	}
}

// The answers differ only where the clock skips the time, and only in the zones
// in which it came out before the change.
func TestTheDailyTimeIsAsItWasButWhereTheClockSkipsIt(t *testing.T) {
	const form = "2006-01-02 15:04 -0700"
	for name, want := range map[string]map[string][]string{ // by the daily time, the last one and the next, as they were and are, each pair once
		"Asia/Tokyo": {}, // the clock does not change
		"America/New_York": {
			"02:15 last": {"2026-03-08 01:15 -0500: 2026-03-07 02:15 -0500", "2026-03-08 01:15 -0500: 2026-03-08 03:15 -0400"},
			"02:15 next": {"2026-03-08 01:15 -0500: 2026-03-08 03:15 -0400", "2026-03-09 02:15 -0400: 2026-03-08 03:15 -0400"},
			"02:30 last": {"2026-03-08 01:30 -0500: 2026-03-07 02:30 -0500", "2026-03-08 01:30 -0500: 2026-03-08 03:30 -0400"},
			"02:30 next": {"2026-03-08 01:30 -0500: 2026-03-08 03:30 -0400", "2026-03-09 02:30 -0400: 2026-03-08 03:30 -0400"},
		},
		"Europe/Berlin": {},
		"America/Santiago": { // on the 6th the next one lay in the past
			"00:30 last": {"2026-09-05 23:30 -0400: 2026-09-05 00:30 -0400", "2026-09-05 23:30 -0400: 2026-09-06 01:30 -0300"},
			"00:30 next": {"2026-09-05 23:30 -0400: 2026-09-06 01:30 -0300", "2026-09-05 23:30 -0400: 2026-09-07 00:30 -0300"},
		},
		"Australia/Lord_Howe": {}, // by half an hour
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			zone, err := time.LoadLocation(name)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string][]string{}
			compare := func(item string, earlier, now time.Time) {
				if earlier.Equal(now) {
					return
				}
				if pair := earlier.Format(form) + ": " + now.Format(form); !slices.Contains(got[item], pair) {
					got[item] = append(got[item], pair)
				}
			}
			for _, at := range [][2]int{{0, 30}, {1, 30}, {2, 15}, {2, 30}, {3, 30}} {
				item, s := fmt.Sprintf("%02d:%02d", at[0], at[1]), daily(at[0]*60+at[1])
				moments(zone, func(now time.Time) {
					last, next := s.Due(time.Time{}, time.Time{}, now, zone)
					compare(item+" last", earlierLast(now, at[0], at[1]), last)
					compare(item+" next", earlierNext(now, at[0], at[1]), next)
					// Whether the last one is due, by when it was set and by the run before.
					for _, c := range []struct{ since, last time.Time }{{last: last.Add(-time.Second)}, {last: last}, {since: last.Add(time.Second)}} {
						if c.since.After(now) {
							continue // set at a time to come
						}
						due, _ := s.Due(c.since, c.last, now, zone)
						if want := c.last.Before(last) && !last.Before(c.since); due.IsZero() == want {
							t.Errorf("%s at %v, set %v, last run %v: due %v", item, now, c.since, c.last, due)
						}
					}
				})
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("differences %q, want %q", got, want)
			}
		})
	}
}

// A host that is always on makes one backup a day over the days of a change, the
// skipped one as much later as the clock was set forward.
func TestABackupWhoseTimeIsSkippedRunsAsMuchLater(t *testing.T) {
	for _, c := range []struct {
		zone, day, at string
		earlier, now  string // when that day's backup ran, and runs
	}{
		{"America/New_York", "2026-03-08", "02:30", "01:30", "03:30"},
		{"America/Santiago", "2026-09-06", "00:30", "01:00", "01:30"},
		{"Europe/Berlin", "2026-03-29", "02:30", "03:30", "03:30"},
		{"America/New_York", "2026-11-01", "01:30", "01:30", "01:30"}, // given twice
	} {
		zone, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		noon, err := time.ParseInLocation("2006-01-02 15:04", c.day+" 12:00", zone)
		if err != nil {
			t.Fatal(err)
		}
		runs := func(due func(now, last time.Time) bool) (out []string) {
			last := noon.AddDate(0, 0, -1).Add(-12 * time.Hour)
			for now := last; now.Before(noon.AddDate(0, 0, 1)); now = now.Add(time.Minute) {
				if due(now, last) {
					last = now
					out = append(out, now.Format("2006-01-02 15:04"))
				}
			}
			return out
		}
		want := func(at string) []string {
			return []string{noon.AddDate(0, 0, -1).Format("2006-01-02 ") + c.at, c.day + " " + at, noon.AddDate(0, 0, 1).Format("2006-01-02 ") + c.at}
		}
		minute, _ := schedule.ReadTime(c.at)
		if got := runs(func(now, last time.Time) bool { return earlierDue(now, last, minute/60, minute%60) }); !slices.Equal(got, want(c.earlier)) {
			t.Errorf("%s earlier: %q, want %q", c.zone, got, want(c.earlier))
		}
		if got := runs(func(now, last time.Time) bool {
			due, _ := daily(minute).Due(time.Time{}, last, now, zone)
			return !due.IsZero()
		}); !slices.Equal(got, want(c.now)) {
			t.Errorf("%s: %q, want %q", c.zone, got, want(c.now))
		}
	}
}
