// Package schedule holds the one value that says when something happens at
// times the user sets, and computes its occurrences. It reads no clock and arms
// no timer: whoever uses it says what time it is, keeps the last occurrence done
// and has its own timer.
package schedule

import (
	"iter"
	"slices"
	"time"
)

// Schedule says when something happens, by exactly one of At, Every and After.
type Schedule struct {
	// At are times of day in minutes after midnight, in the host's local time;
	// Days narrows them to those days of the week, and none is every day.
	At   []int
	Days []time.Weekday
	// Every is an interval. One that divides a day comes at its multiples from
	// each local midnight, another is counted from the last occurrence done.
	Every time.Duration
	// After is how long after the thing in question began to wait; 0 is at once,
	// nil is not set.
	After *time.Duration
	// CatchUp says whether an occurrence missed while the host was off or asleep
	// is done once afterwards. Read makes it true where it is not written; a
	// Schedule made in the program sets it itself.
	CatchUp bool
}

const (
	day = 24 * time.Hour
	// OnTime is how late an occurrence still counts as on time where missed ones
	// are not caught up.
	//
	//nestbox:fixed schedule_on_time
	OnTime = 2 * time.Minute
	// corrected is how far ahead of now an occurrence done may lie and still be
	// taken as done: a clock is corrected by so little without a day being done
	// anew.
	corrected = time.Minute
)

// Due says which occurrence is to be done now, zero for none, and which is the
// next after it. since is when the schedule was set or the thing in question
// began to wait, zero where that is so long ago that it does not matter; done is
// the last occurrence done, or when it was done, zero for none.
//
// Several occurrences missed are one, the latest. What begins to wait exactly at
// an occurrence belongs to it with Every and to the next with At. With After,
// done belongs to this one wait: any means that it is over.
//
// A since or a done after now is from before the clock was set back. It counts
// as now, so nothing is done again and next is the first after now. As long as it
// lies ahead, Due cannot tell that the time of next has come: whoever has a timer
// for it does it then.
func (s Schedule) Due(since, done, now time.Time, zone *time.Location) (due, next time.Time) {
	// The calendar decides, not the time the program has been running.
	since, done, now = since.Round(0).In(zone), done.Round(0).In(zone), now.Round(0).In(zone)
	if since.After(now) {
		since = now
	}
	switch {
	case s.After != nil:
		due, next = after(*s.After, since, done, now)
	case len(s.At) > 0:
		due, next = onCalendar(timesOfDay{s.At, s.Days, zone}, since, done, now)
	case s.Every > 0 && day%s.Every == 0:
		if !since.IsZero() {
			since = since.Add(-1) // an occurrence at since itself counts
		}
		due, next = onCalendar(multiples{s.Every, zone}, since, done, now)
	case s.Every > 0:
		due, next = every(s.Every, since, done, now)
	}
	if !s.CatchUp && now.Sub(due) > OnTime {
		due = time.Time{}
	}
	return due, next
}

// First is the first occurrence for what begins to wait at from.
func (s Schedule) First(from time.Time, zone *time.Location) time.Time {
	due, next := s.Due(from, time.Time{}, from, zone)
	if !due.IsZero() {
		return due
	}
	return next
}

// after answers for a time after since.
func after(d time.Duration, since, done, now time.Time) (due, next time.Time) {
	at := since.Add(d)
	switch {
	case !done.IsZero():
		return time.Time{}, time.Time{}
	case since.IsZero():
		return now, time.Time{}
	case at.After(now):
		return time.Time{}, at
	}
	return at, time.Time{}
}

// every answers for an interval counted from the last occurrence done, or from
// since where that is later: a schedule that was changed counts from the change.
func every(d time.Duration, since, done, now time.Time) (due, next time.Time) {
	if done.Sub(now) > d {
		done = now
	}
	from := later(since, done)
	if from.IsZero() {
		return now, now.Add(d)
	}
	n := max(now.Sub(from)/d, 0)
	if n > 0 {
		due = from.Add(n * d)
	}
	return due, from.Add((n + 1) * d)
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// calendar are occurrences at fixed places of the local calendar.
type calendar interface {
	last(now time.Time) time.Time // the latest at or before now
	next(t time.Time) time.Time   // the first after t
}

// onCalendar answers for occurrences of the calendar: the latest one by now that
// is after both since and done.
func onCalendar(c calendar, since, done, now time.Time) (due, next time.Time) {
	switch ahead := done.Sub(now); {
	case ahead > corrected:
		done = now
	case ahead > 0:
		return time.Time{}, c.next(done)
	}
	if last := c.last(now); last.After(later(since, done)) {
		due = last
	}
	return due, c.next(now)
}

// timesOfDay is the calendar of At and Days.
type timesOfDay struct {
	at   []int
	days []time.Weekday
	zone *time.Location
}

// reach is how many days from a date a time of day can be: a week, and the day
// by which one is late whose own day a change of the zone leaves out.
const reach = 8

// last looks from the day after now's, which has begun already when the clock
// was put back over a midnight. A skipped time may come later than one of the
// next day, so the day before the one found counts too; next does the same.
func (c timesOfDay) last(now time.Time) time.Time {
	var found time.Time
	y, m, date := now.In(c.zone).Date()
	for d, end := 1, -reach; d >= end; d-- {
		for t := range c.on(y, m, date+d) {
			if !t.After(now) && t.After(found) {
				found, end = t, max(end, d-1)
			}
		}
	}
	return found
}

func (c timesOfDay) next(t time.Time) time.Time {
	var found time.Time
	y, m, date := t.In(c.zone).Date()
	for d, end := -1, reach; d <= end; d++ {
		for o := range c.on(y, m, date+d) {
			if o.After(t) && (found.IsZero() || o.Before(found)) {
				found, end = o, min(end, d+1)
			}
		}
	}
	return found
}

// on gives the times of the date; none where its day of the week is not wanted.
func (c timesOfDay) on(y int, m time.Month, date int) iter.Seq[time.Time] {
	return func(yield func(time.Time) bool) {
		if len(c.days) > 0 && !slices.Contains(c.days, time.Date(y, m, date, 0, 0, 0, 0, time.UTC).Weekday()) {
			return
		}
		for _, minute := range c.at {
			if !yield(clockTime(y, m, date, minute, c.zone)) {
				return
			}
		}
	}
}

// multiples is the calendar of an Every that divides a day.
type multiples struct {
	every time.Duration
	zone  *time.Location
}

func (c multiples) last(now time.Time) time.Time {
	for d := 0; ; d-- {
		if midnight := c.midnight(now, d); !midnight.After(now) {
			return midnight.Add(now.Sub(midnight) / c.every * c.every)
		}
	}
}

// next is the next multiple, or the midnight where that comes first: a day on
// which the clock changes may end within an interval.
func (c multiples) next(t time.Time) time.Time {
	o := c.last(t).Add(c.every)
	for d := 0; ; d++ {
		if midnight := c.midnight(t, d); midnight.After(t) {
			if midnight.Before(o) {
				return midnight
			}
			return o
		}
	}
}

func (c multiples) midnight(t time.Time, d int) time.Time {
	y, m, date := t.In(c.zone).Date()
	return clockTime(y, m, date+d, 0, c.zone)
}

// clockTime is when the clock of the zone shows the minute of the date. A time
// that a change of the clock skips comes as much later as the clock was set
// forward; of one that it gives twice, one is taken.
func clockTime(y int, m time.Month, date, minute int, zone *time.Location) time.Time {
	t := time.Date(y, m, date, 0, minute, 0, 0, zone)
	// For a skipped time, Date answers by the offset before the change or by the
	// one after it, and by the latter t lies before the change.
	_, offset := t.Zone()
	if early := time.Date(y, m, date, 0, minute, 0, 0, time.UTC).Unix() - t.Unix() - int64(offset); early > 0 {
		t = t.Add(time.Duration(early) * time.Second)
	}
	return t
}
