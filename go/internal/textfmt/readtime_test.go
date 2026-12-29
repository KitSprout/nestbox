package textfmt

import (
	"testing"
	"time"
	_ "time/tzdata"
)

func TestReadTimeTakesEveryFormOfATime(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 31, 18, 0, 0, 0, berlin)
	at := func(m time.Month, d, h, min, s int) time.Time { return time.Date(2026, m, d, h, min, s, 0, berlin) }
	for text, want := range map[string]time.Time{
		"90m": at(12, 31, 16, 30, 0), "3h": at(12, 31, 15, 0, 0), "1h30m": at(12, 31, 16, 30, 0), "0s": now, "0d": now,
		"7d": at(12, 24, 18, 0, 0), "1w": at(12, 24, 18, 0, 0), "2w": at(12, 17, 18, 0, 0), "1d12h": at(12, 30, 6, 0, 0),
		" 3h ": at(12, 31, 15, 0, 0), "+7d": at(12, 24, 18, 0, 0),
		"2026-12-31 08:15":          at(12, 31, 8, 15, 0),
		"2026-12-31T08:15":          at(12, 31, 8, 15, 0),
		"2026-12-31 08:15:30":       at(12, 31, 8, 15, 30),
		"2026-12-31T08:15:30":       at(12, 31, 8, 15, 30),
		"2026-12-01":                at(12, 1, 0, 0, 0),
		"2026-12-31T08:15:30.5Z":    time.Date(2026, 12, 31, 8, 15, 30, 5e8, time.UTC),
		"2026-12-31T08:15:30+08:00": time.Date(2026, 12, 31, 0, 15, 30, 0, time.UTC),
		"2027-01-31 18:00":          time.Date(2027, 1, 31, 18, 0, 0, 0, berlin), // what a time to come means is the caller's
		// The hour that comes twice in the autumn is the second of the two; the one
		// that is skipped in the spring lies an hour on.
		"2026-10-25 02:30": time.Date(2026, 10, 25, 1, 30, 0, 0, time.UTC),
		"2026-03-29 02:30": time.Date(2026, 3, 29, 1, 30, 0, 0, time.UTC),
	} {
		if got, err := ReadTime(text, now, berlin); err != nil || !got.Equal(want) {
			t.Errorf("%q: %v (%v), want %v", text, got, err, want)
		}
	}
	// Days are the calendar's: the same time of day before the clock changed.
	after := time.Date(2026, 10, 27, 9, 0, 0, 0, berlin)
	if got, err := ReadTime("7d", after.UTC(), berlin); err != nil || !got.Equal(time.Date(2026, 10, 20, 9, 0, 0, 0, berlin)) {
		t.Errorf("7d over the change of the clock: %v (%v)", got, err)
	}
	for _, text := range []string{"", "d", "7", "-3h", "-7d", "1d-2h", "7x", "yesterday", "18:00", "2026-13-01", "2026-12-31 25:00", "2026-12", "999999999999d", "99999999999999999999d", "1d1d1d1d1x"} {
		if got, err := ReadTime(text, now, berlin); err == nil {
			t.Errorf("%q was read as %v", text, got)
		}
	}
}

func TestReadTimeAheadCountsADurationFromNowOn(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for text, want := range map[string]time.Time{
		"3h": now.Add(3 * time.Hour), "2d": now.AddDate(0, 0, 2), "1w": now.AddDate(0, 0, 7), "1d12h": now.Add(36 * time.Hour),
		"2026-12-31 18:00": time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC), "2026-12-31": time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
	} {
		if got, err := ReadTimeAhead(text, now, time.UTC); err != nil || !got.Equal(want) {
			t.Errorf("%q: %v (%v), want %v", text, got, err, want)
		}
	}
	if got, err := ReadTimeAhead("-3h", now, time.UTC); err == nil {
		t.Errorf("a duration back was read as %v", got)
	}
}
