package events_test

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"nestbox/internal/events"
)

// earlierHeld and earlierMoment are the subscriptions' own arithmetic from
// before they took their times from a schedule. They stay here to show that
// nothing else has changed than what a change of the clock had wrong.
func earlierHeld(at []int, t time.Time, zone *time.Location) time.Time {
	local := t.In(zone)
	for day := 0; ; day++ {
		for _, m := range at {
			c := time.Date(local.Year(), local.Month(), local.Day()+day, m/60, m%60, 0, 0, zone)
			// A time that the change to summer time skips may come out before
			// the change: as much later is after it.
			if early := (m - c.Hour()*60 - c.Minute() + 24*60) % (24 * 60); early < 12*60 {
				c = c.Add(time.Duration(early) * time.Minute)
			}
			if c.After(t) {
				return c
			}
		}
	}
}

func earlierMoment(every time.Duration, arrival time.Time, zone *time.Location) time.Time {
	local := arrival.In(zone)
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone)
	for t := midnight; ; t = t.Add(every) {
		if !t.Before(arrival) {
			return t
		}
	}
}

// arrivals calls f with moments of the year 2026 in the zone and with one a second
// after each: every fifth minute of the days on which the clock changes and of
// those beside them, since all times here are at one, and every 407th minute of
// the year.
func arrivals(zone *time.Location, f func(time.Time)) {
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

func TestSubscriptionsKeepTheirTimesButWhereTheClockChanges(t *testing.T) {
	const form = "2006-01-02 15:04 -0700"
	type changed map[string][]string // by the item, what came and what comes, each different pair once
	for name, want := range map[string]changed{
		"Asia/Tokyo": {}, // the clock does not change
		"America/New_York": {
			"at [150 180]": {"2026-03-08 03:30 -0400: 2026-03-08 03:00 -0400"}, // 02:30 is skipped; 03:00 comes before it
		},
		"Europe/Berlin": {
			"at [150 180]": {"2026-03-29 03:30 +0200: 2026-03-29 03:00 +0200"},
		},
		"America/Santiago": { // the midnight is skipped
			"at [30 60]": {"2026-09-06 01:30 -0300: 2026-09-06 01:00 -0300"},
		},
		"Australia/Lord_Howe": { // a day of 24 hours and a half, and one of 23 and a half
			"every 1h0m0s": {"2026-04-06 00:30 +1030: 2026-04-06 00:00 +1030", "2026-10-05 00:30 +1100: 2026-10-05 00:00 +1100"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			zone, err := time.LoadLocation(name)
			if err != nil {
				t.Fatal(err)
			}
			got := changed{}
			compare := func(item string, earlier, now time.Time) {
				if earlier.Equal(now) && earlier.Location() == now.Location() {
					return
				}
				if pair := earlier.Format(form) + ": " + now.Format(form); !slices.Contains(got[item], pair) {
					got[item] = append(got[item], pair)
				}
			}
			all := func(events.Subscription) bool { return true }
			for _, at := range [][]int{{0}, {90}, {135}, {150, 180}, {30, 60}, {540, 1080}} {
				subs, item := []events.Subscription{{At: at}}, fmt.Sprintf("at %v", at)
				arrivals(zone, func(a time.Time) { compare(item, earlierHeld(at, a, zone), events.HeldUntil(subs, all, a, zone)) })
			}
			for _, every := range []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour} {
				s, item := events.Subscription{Every: every}, fmt.Sprintf("every %v", every)
				arrivals(zone, func(a time.Time) { compare(item, earlierMoment(every, a, zone), s.Moment(a, zone)) })
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("differences %q, want %q", got, want)
			}
		})
	}
}
