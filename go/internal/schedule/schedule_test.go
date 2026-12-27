package schedule_test

import (
	"testing"
	"time"

	"nestbox/internal/schedule"
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	z, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

// when reads "2026-03-08 01:45" in the zone, with seconds or an offset where one
// is given; "" is no time.
func when(t *testing.T, z *time.Location, s string) time.Time {
	t.Helper()
	if s == "" {
		return time.Time{}
	}
	for _, form := range []string{"2006-01-02 15:04", "2006-01-02 15:04:05", "2006-01-02 15:04-07:00"} {
		if at, err := time.ParseInLocation(form, s, z); err == nil {
			return at
		}
	}
	t.Fatalf("no time %q", s)
	return time.Time{}
}

func at(minutes ...int) schedule.Schedule { return schedule.Schedule{At: minutes, CatchUp: true} }

func every(d time.Duration) schedule.Schedule { return schedule.Schedule{Every: d, CatchUp: true} }

func after(d time.Duration) schedule.Schedule { return schedule.Schedule{After: &d, CatchUp: true} }

type asked struct {
	name                         string
	s                            schedule.Schedule
	since, done, now, due, after string
}

func check(t *testing.T, z *time.Location, cases []asked) {
	t.Helper()
	for _, c := range cases {
		due, next := c.s.Due(when(t, z, c.since), when(t, z, c.done), when(t, z, c.now), z)
		if !due.Equal(when(t, z, c.due)) || !next.Equal(when(t, z, c.after)) {
			t.Errorf("%s: due %v and next %v, want %q and %q", c.name, due, next, c.due, c.after)
		}
	}
}

func TestATimeOfDayIsDueOnceFromItsMinuteOnAndMissedOnesAreOne(t *testing.T) {
	half, twice := at(3*60+30), at(9*60, 18*60)
	check(t, zone(t, "Asia/Tokyo"), []asked{
		{"before it", half, "", "2026-12-01 03:30", "2026-12-02 03:29", "", "2026-12-02 03:30"},
		{"at it", half, "", "2026-12-01 03:30", "2026-12-02 03:30", "2026-12-02 03:30", "2026-12-03 03:30"},
		{"done late", half, "", "2026-12-02 03:31", "2026-12-02 04:00", "", "2026-12-03 03:30"},
		{"five days asleep", half, "", "2026-12-02 03:30", "2026-12-07 12:00", "2026-12-07 03:30", "2026-12-08 03:30"},
		{"never done, set long ago", half, "", "", "2026-12-02 03:00", "2026-12-01 03:30", "2026-12-02 03:30"},
		{"set since the last one", half, "2026-12-02 03:31", "", "2026-12-02 12:00", "", "2026-12-03 03:30"},
		{"set exactly at one: the next", half, "2026-12-02 03:30", "", "2026-12-02 12:00", "", "2026-12-03 03:30"},
		{"set just before one", half, "2026-12-02 03:29:59", "", "2026-12-02 12:00", "2026-12-02 03:30", "2026-12-03 03:30"},
		{"several times: between them", twice, "", "2026-12-02 09:00", "2026-12-02 12:00", "", "2026-12-02 18:00"},
		{"several times: after the last", twice, "", "2026-12-02 09:00", "2026-12-02 23:00", "2026-12-02 18:00", "2026-12-03 09:00"},
		{"several times, a day asleep", twice, "", "2026-12-02 09:00", "2026-12-03 10:00", "2026-12-03 09:00", "2026-12-03 18:00"},
		{"midnight", at(0), "", "2026-12-02 00:00", "2026-12-03 00:00", "2026-12-03 00:00", "2026-12-04 00:00"},
		{"over the end of a February with 29 days", half, "", "2028-02-28 03:30", "2028-02-28 12:00", "", "2028-02-29 03:30"},
		{"on the 29th", half, "", "2028-02-28 03:30", "2028-02-29 12:00", "2028-02-29 03:30", "2028-03-01 03:30"},
		{"over one with 28", half, "", "2026-02-28 03:30", "2026-02-28 12:00", "", "2026-03-01 03:30"},
	})
}

func TestDaysNarrowTheTimesOfDay(t *testing.T) {
	// 2026-12-04 is a Friday.
	s := at(9 * 60)
	s.Days = []time.Weekday{time.Monday, time.Friday}
	one := at(9 * 60)
	one.Days = []time.Weekday{time.Sunday}
	check(t, zone(t, "Asia/Tokyo"), []asked{
		{"on the day before", s, "", "2026-11-30 09:00", "2026-12-03 12:00", "", "2026-12-04 09:00"},
		{"on the day", s, "", "2026-11-30 09:00", "2026-12-04 09:00", "2026-12-04 09:00", "2026-12-07 09:00"},
		{"three weeks off", s, "", "2026-11-13 09:00", "2026-12-06 12:00", "2026-12-04 09:00", "2026-12-07 09:00"},
		{"one day a week", one, "", "2026-11-29 09:00", "2026-12-06 08:59", "", "2026-12-06 09:00"},
		{"one day a week, just done", one, "", "2026-12-06 09:00", "2026-12-06 09:01", "", "2026-12-13 09:00"},
	})
	// The zone left out the whole of 2011-12-30, a Friday.
	s.Days = []time.Weekday{time.Friday}
	check(t, zone(t, "Pacific/Apia"), []asked{
		{"on a day that there was not", s, "", "2011-12-23 09:00", "2011-12-29 12:00", "", "2011-12-31 09:00"},
		{"before it has come: the one eight days ago", s, "", "2011-12-16 09:00", "2011-12-31 08:00", "2011-12-23 09:00", "2011-12-31 09:00"},
		{"the week after", s, "", "2011-12-31 09:00", "2011-12-31 12:00", "", "2012-01-06 09:00"},
	})
}

func TestAnIntervalThatDividesADayComesAtItsMultiplesFromMidnight(t *testing.T) {
	half, six := every(30*time.Minute), every(6*time.Hour)
	check(t, zone(t, "Asia/Tokyo"), []asked{
		{"an update over one", half, "", "2026-12-02 14:00", "2026-12-02 14:31", "2026-12-02 14:30", "2026-12-02 15:00"},
		{"done after an update", half, "", "2026-12-02 14:31", "2026-12-02 14:32", "", "2026-12-02 15:00"},
		{"a sleep over four", half, "", "2026-12-02 15:00", "2026-12-02 17:05", "2026-12-02 17:00", "2026-12-02 17:30"},
		{"set exactly at one: that one", half, "2026-12-02 14:30", "", "2026-12-02 14:30", "2026-12-02 14:30", "2026-12-02 15:00"},
		{"set just after one", half, "2026-12-02 14:30:01", "", "2026-12-02 14:40", "", "2026-12-02 15:00"},
		{"over midnight", six, "", "2026-12-02 18:00", "2026-12-02 23:59", "", "2026-12-03 00:00"},
		{"a whole day", every(24 * time.Hour), "", "2026-12-02 00:00", "2026-12-03 07:00", "2026-12-03 00:00", "2026-12-04 00:00"},
	})
}

func TestAnIntervalThatDoesNotDivideADayIsCountedFromTheLastOneDone(t *testing.T) {
	s := every(7 * time.Hour)
	check(t, zone(t, "America/New_York"), []asked{
		{"not yet", s, "", "2026-12-02 20:10", "2026-12-03 03:09", "", "2026-12-03 03:10"},
		{"at it", s, "", "2026-12-02 20:10", "2026-12-03 03:10", "2026-12-03 03:10", "2026-12-03 10:10"},
		{"three missed", s, "", "2026-12-02 20:10", "2026-12-03 18:00", "2026-12-03 17:10", "2026-12-04 00:10"},
		{"nothing done yet: from when it was set", s, "2026-12-02 20:10", "", "2026-12-02 21:00", "", "2026-12-03 03:10"},
		{"changed since: from the change", s, "2026-12-02 22:00", "2026-12-02 20:10", "2026-12-03 04:00", "", "2026-12-03 05:00"},
		{"neither known: now", s, "", "", "2026-12-02 20:10", "2026-12-02 20:10", "2026-12-03 03:10"},
		{"over a change of the clock", s, "", "2026-03-07 23:00", "2026-03-08 04:00", "", "2026-03-08 07:00"},
		{"longer than a day", every(36 * time.Hour), "", "2026-12-02 08:00", "2026-12-03 19:00", "", "2026-12-03 20:00"},
	})
}

func TestATimeAfterTheWaitBeganComesOnce(t *testing.T) {
	check(t, zone(t, "Asia/Tokyo"), []asked{
		{"not yet", after(time.Hour), "2026-12-02 08:00", "", "2026-12-02 08:59", "", "2026-12-02 09:00"},
		{"at it", after(time.Hour), "2026-12-02 08:00", "", "2026-12-02 09:00", "2026-12-02 09:00", ""},
		{"slept over", after(time.Hour), "2026-12-02 08:00", "", "2026-12-04 09:00", "2026-12-02 09:00", ""},
		{"done", after(time.Hour), "2026-12-02 08:00", "2026-12-02 09:00", "2026-12-02 09:30", "", ""},
		{"done before its time, after a clock set back", after(time.Hour), "2026-12-02 08:00", "2026-12-02 07:00", "2026-12-02 09:30", "", ""},
		{"at once", after(0), "2026-12-02 08:00", "", "2026-12-02 08:00", "2026-12-02 08:00", ""},
	})
}

func TestATimeThatTheClockSkipsComesAsMuchLaterAndOneGivenTwiceOnce(t *testing.T) {
	half, one := at(2*60+30), at(1*60+30)
	check(t, zone(t, "America/New_York"), []asked{
		{"skipped", half, "", "2026-03-07 02:30", "2026-03-08 03:29", "", "2026-03-08 03:30"},
		{"skipped, come", half, "", "2026-03-07 02:30", "2026-03-08 03:30", "2026-03-08 03:30", "2026-03-09 02:30"},
		{"one after a skipped one comes first", at(2*60+30, 3*60), "", "2026-03-07 03:00", "2026-03-08 01:45", "", "2026-03-08 03:00"},
		{"both have come", at(2*60+30, 3*60), "", "2026-03-07 03:00", "2026-03-08 12:00", "2026-03-08 03:30", "2026-03-09 02:30"},
		{"given twice, before", one, "", "2026-10-31 01:30", "2026-11-01 01:29-04:00", "", "2026-11-01 01:30-04:00"},
		{"given twice, the second time", one, "", "2026-11-01 01:30-04:00", "2026-11-01 01:30-05:00", "", "2026-11-02 01:30"},
	})
	check(t, zone(t, "America/Santiago"), []asked{
		{"a midnight skipped", at(0), "", "2026-09-05 00:00", "2026-09-05 23:59", "", "2026-09-06 01:00"},
		{"a midnight skipped, come", at(0), "", "2026-09-05 00:00", "2026-09-06 01:00", "2026-09-06 01:00", "2026-09-07 00:00"},
	})
	check(t, zone(t, "Australia/Lord_Howe"), []asked{
		{"skipped by half an hour", at(2*60 + 15), "", "2026-10-03 02:15", "2026-10-04 03:00", "2026-10-04 02:45", "2026-10-05 02:15"},
	})
}

// A change of the clock near midnight takes a time into the day after its own, or
// comes back to a day once the next has begun.
func TestAChangeOfTheClockNearMidnight(t *testing.T) {
	// The clock went from 23:00 on the 28th to 00:00 on the 29th.
	both := at(10, 23*60+30)
	check(t, zone(t, "America/Scoresbysund"), []asked{
		{"one of the next day comes first", both, "", "2026-03-28 00:10", "2026-03-28 22:00", "", "2026-03-29 00:10"},
		{"then the one of the day before", both, "", "2026-03-29 00:10", "2026-03-29 00:20", "", "2026-03-29 00:30"},
		{"which is the last", both, "", "2026-03-29 00:10", "2026-03-29 00:40", "2026-03-29 00:30", "2026-03-29 23:30"},
	})
	// The clock went back from 00:01 on the 2nd to 23:01 on the 1st.
	check(t, zone(t, "America/St_Johns"), []asked{
		{"midnight has come, on the day before again", at(0), "", "2008-11-01 00:00", "2008-11-01 23:30-03:30", "2008-11-02 00:00-02:30", "2008-11-03 00:00"},
		{"an interval goes on", every(time.Hour), "", "2008-11-01 23:00-02:30", "2008-11-01 23:30-03:30", "2008-11-02 00:00-02:30", "2008-11-02 00:00-03:30"},
	})
}

func TestAnIntervalThatDividesADayBeginsAnewAtEachMidnight(t *testing.T) {
	six, hour := every(6*time.Hour), every(time.Hour)
	check(t, zone(t, "America/New_York"), []asked{
		{"a day of 23 hours", six, "", "2026-03-08 00:00", "2026-03-08 06:59", "", "2026-03-08 07:00"},
		{"its last one", six, "", "2026-03-08 13:00", "2026-03-08 20:00", "2026-03-08 19:00", "2026-03-09 00:00"},
		{"a day of 25 hours", six, "", "2026-11-01 17:00", "2026-11-01 23:30", "2026-11-01 23:00", "2026-11-02 00:00"},
	})
	check(t, zone(t, "Australia/Lord_Howe"), []asked{
		{"a day of 23 and a half", hour, "", "2026-10-04 22:30", "2026-10-04 23:30", "2026-10-04 23:30", "2026-10-05 00:00"},
		{"a day of 24 and a half", hour, "", "2026-04-05 22:30", "2026-04-05 23:45", "2026-04-05 23:30", "2026-04-06 00:00"},
		{"the day after", hour, "", "2026-04-06 00:00", "2026-04-06 01:10", "2026-04-06 01:00", "2026-04-06 02:00"},
	})
	check(t, zone(t, "America/Santiago"), []asked{
		{"a day without its midnight", hour, "", "2026-09-05 23:00", "2026-09-06 01:30", "2026-09-06 01:00", "2026-09-06 02:00"},
	})
	// The clock went back from 01:00 to 00:00 on 2021-10-29.
	check(t, zone(t, "Asia/Amman"), []asked{
		{"a midnight given twice", six, "", "2021-10-28 18:00", "2021-10-29 00:30+02:00", "2021-10-29 00:00+02:00", "2021-10-29 06:00"},
	})
}

func TestAClockSetForwardMakesUpForOne(t *testing.T) {
	check(t, zone(t, "Asia/Tokyo"), []asked{
		{"a time of day", at(3*60 + 30), "", "2026-12-02 03:30", "2027-06-01 12:00", "2027-06-01 03:30", "2027-06-02 03:30"},
		{"an interval", every(30 * time.Minute), "", "2026-12-02 03:30", "2027-06-01 12:10", "2027-06-01 12:00", "2027-06-01 12:30"},
	})
}

func TestWhatIsAheadOfAClockSetBackCountsAsNow(t *testing.T) {
	half := at(3*60 + 30)
	check(t, zone(t, "Asia/Tokyo"), []asked{
		{"corrected by seconds, the time done", half, "", "2026-12-02 03:30:01", "2026-12-02 03:29:57", "", "2026-12-03 03:30"},
		{"done seconds before its time", half, "", "2026-12-02 03:30", "2026-12-02 03:29:57", "", "2026-12-03 03:30"},
		{"done by hand before the next", half, "", "2026-12-02 03:29:58", "2026-12-02 03:29:10", "", "2026-12-02 03:30"},
		{"by an hour", half, "", "2026-12-02 03:31", "2026-12-02 03:00", "", "2026-12-02 03:30"},
		{"by an hour, done by hand between two", half, "", "2026-12-02 20:00", "2026-12-02 19:05", "", "2026-12-03 03:30"},
		{"by two days", half, "", "2026-12-04 03:30", "2026-12-02 03:31", "", "2026-12-03 03:30"},
		{"by ten days", half, "", "2026-12-12 03:30", "2026-12-02 12:00", "", "2026-12-03 03:30"},
		{"set at the later time", half, "2026-12-12 03:00", "", "2026-12-02 04:00", "", "2026-12-03 03:30"},
		{"set at the later time, done since", half, "2026-12-12 03:00", "2026-12-02 03:30", "2026-12-02 04:00", "", "2026-12-03 03:30"},
		{"an interval, by eight hours", every(30 * time.Minute), "", "2026-12-02 12:00", "2026-12-02 04:10", "", "2026-12-02 04:30"},
		{"a counted one, by less than it", every(7 * time.Hour), "", "2026-12-02 12:00", "2026-12-02 11:00", "", "2026-12-02 19:00"},
		{"a counted one, by eight hours", every(7 * time.Hour), "", "2026-12-02 12:00", "2026-12-02 04:00", "", "2026-12-02 11:00"},
		{"a wait", after(time.Hour), "2026-12-02 12:00", "", "2026-12-02 04:00", "", "2026-12-02 05:00"},
		{"a wait that is over", after(time.Hour), "2026-12-02 12:00", "2026-12-02 13:00", "2026-12-02 04:00", "", ""},
	})
}

func TestWithoutCatchUpAMissedOneIsLeftOut(t *testing.T) {
	half, hour, wait := at(3*60+30), every(time.Hour), after(time.Hour)
	half.CatchUp, hour.CatchUp, wait.CatchUp = false, false, false
	check(t, zone(t, "Asia/Tokyo"), []asked{
		{"in time", half, "", "2026-12-01 03:30", "2026-12-02 03:31", "2026-12-02 03:30", "2026-12-03 03:30"},
		{"missed", half, "", "2026-12-01 03:30", "2026-12-02 07:00", "", "2026-12-03 03:30"},
		{"an interval missed", hour, "", "2026-12-01 03:00", "2026-12-02 07:10", "", "2026-12-02 08:00"},
		{"a wait missed", wait, "2026-12-02 03:00", "", "2026-12-02 07:00", "", ""},
	})
}

func TestTheFirstOccurrenceForWhatBeginsToWait(t *testing.T) {
	z := zone(t, "Asia/Tokyo")
	for _, c := range []struct {
		name       string
		s          schedule.Schedule
		from, want string
	}{
		{"exactly at a time of day: the next", at(9 * 60), "2026-12-01 09:00", "2026-12-02 09:00"},
		{"before it", at(9 * 60), "2026-12-01 08:59:59", "2026-12-01 09:00"},
		{"exactly at a multiple: that one", every(30 * time.Minute), "2026-12-01 14:30", "2026-12-01 14:30"},
		{"after it", every(30 * time.Minute), "2026-12-01 14:30:01", "2026-12-01 15:00"},
		{"a counted interval", every(7 * time.Hour), "2026-12-01 14:30", "2026-12-01 21:30"},
		{"at once", after(0), "2026-12-01 14:30", "2026-12-01 14:30"},
		{"no schedule", schedule.Schedule{}, "2026-12-01 14:30", ""},
	} {
		if got := c.s.First(when(t, z, c.from), z); !got.Equal(when(t, z, c.want)) {
			t.Errorf("%s: %v, want %q", c.name, got, c.want)
		}
	}
}

// The moments are told in the zone asked for and by the calendar, whatever zone
// and clock they are asked with.
func TestTheMomentsAreOfTheZoneAskedFor(t *testing.T) {
	z := zone(t, "America/New_York")
	now := when(t, z, "2026-12-02 12:00").UTC()
	for _, s := range []schedule.Schedule{at(3*60 + 30), every(time.Hour), every(7 * time.Hour)} {
		due, next := s.Due(time.Time{}, now.AddDate(0, 0, -2), now, z)
		if due.Location() != z || next.Location() != z {
			t.Errorf("%+v: %v and %v", s, due, next)
		}
	}
}
