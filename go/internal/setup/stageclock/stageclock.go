// Package stageclock says when a switch of versions has worked at one stage for
// longer than it may, for the commands that wait for it.
package stageclock

import (
	"fmt"
	"time"

	"nestbox/internal/switchlog"
)

// Limit is how long a switch may work at one stage: longer than the limit of a
// stage's own work.
//
//nestbox:fixed switch_stage_wait
const Limit = 20 * time.Minute

// Clock measures how long a switch has worked at one stage, each attempt at it
// by itself. What it waits for is not counted.
type Clock struct {
	at    string
	since time.Time
}

// Over says whether the switch, which stands as j now, has worked at its stage
// for as long as it may: Limit, in a conversion the limit of each release on the
// way besides, and on trial, of the warden or in an automatic update of the keeper too,
// the time of that.
func (c *Clock) Over(j *switchlog.Journal, now time.Time) (limit time.Duration, over bool) {
	at := j.ID + " " + j.Stage
	limit = Limit
	if t := j.Trial; t != nil {
		at += fmt.Sprint(" ", t.Attempts)
		if j.Stage == switchlog.StageWarden || j.Stage == switchlog.StageStart && j.Caller == switchlog.CallerAutomatic {
			limit += time.Duration(t.Seconds) * time.Second
		}
	}
	if j.Stage == switchlog.StageConvert {
		limit += time.Duration(len(j.ByWay)) * switchlog.ConvertLimit
	}
	if at != c.at || j.WaitingFor != nil {
		c.at, c.since = at, now
	}
	return limit, now.Sub(c.since) >= limit
}
