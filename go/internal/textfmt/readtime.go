package textfmt

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// ReadTime reads a time as every command and tool of nestbox takes it: a
// duration back from now (3h, 7d, 2w, 1d12h), a date or a time in zone, nil being
// the host's, or RFC 3339. Whether a time to come makes sense is the caller's.
func ReadTime(text string, now time.Time, zone *time.Location) (time.Time, error) {
	return readTime(text, now, zone, -1)
}

// ReadTimeAhead is ReadTime for what is still to come, such as the end of
// something: a duration counts from now on.
func ReadTimeAhead(text string, now time.Time, zone *time.Location) (time.Time, error) {
	return readTime(text, now, zone, 1)
}

func readTime(text string, now time.Time, zone *time.Location, sign int) (time.Time, error) {
	text = strings.TrimSpace(text)
	if zone == nil {
		zone = time.Local
	}
	if days, rest, ok := readSpan(text); ok {
		// By the calendar, so that a day is a day where the clock changes, and
		// without the monotonic reading, which stands still while the host sleeps.
		return now.Round(0).In(zone).AddDate(0, 0, sign*days).Add(time.Duration(sign) * rest), nil
	}
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return t, nil
	}
	for _, form := range []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(form, text, zone); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a time (2026-12-31 18:00) or a duration (3h, 7d, 1w)", text)
}

// readSpan reads a duration as Go writes one, weeks and days before it accepted
// as well; one below zero, or longer than Go's can be, is none.
func readSpan(s string) (days int, rest time.Duration, ok bool) {
	const mostDays = int(math.MaxInt64 / (24 * time.Hour))
	for _, unit := range []struct {
		name string
		days int
	}{{"w", 7}, {"d", 1}} {
		head, tail, found := strings.Cut(s, unit.name)
		if !found {
			continue
		}
		n, err := strconv.Atoi(head)
		if err != nil || n < 0 || n > mostDays/unit.days {
			return 0, 0, false
		}
		days += n * unit.days
		if s = tail; s == "" {
			return days, 0, true
		}
	}
	rest, err := time.ParseDuration(s)
	return days, rest, err == nil && rest >= 0
}
