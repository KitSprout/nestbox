package login

import (
	"slices"
	"time"
)

const day = 24 * time.Hour

// reminder judges the login's one reminder at now: stage is the number of
// days of the reminder in force (the smallest of days whose moment before
// the earlier end has passed), or -1 when none is due; next is the moment of
// the next stage, zero when none follows. An unknown earlier end gives no
// reminder.
func reminder(earlier *time.Time, now time.Time, days []int) (stage int, next time.Time) {
	stage = -1
	if earlier == nil || len(days) == 0 {
		return stage, time.Time{}
	}
	ds := slices.Clone(days)
	slices.Sort(ds)
	ds = slices.Compact(ds)
	// From the most days to the fewest: the last one passed is in force,
	// the first one not yet passed is next.
	for i := len(ds) - 1; i >= 0; i-- {
		at := earlier.Add(-time.Duration(ds[i]) * day)
		if now.Before(at) {
			return stage, at
		}
		stage = ds[i]
	}
	return stage, time.Time{}
}
