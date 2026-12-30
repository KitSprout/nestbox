package cli

import (
	"errors"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/switchlog"
	"nestbox/internal/switchlog/stages"
)

// Between the wardens of two versions none answers. nestbox update typed there waits for the
// next one and asks it, as a moment before or after.

// inTheGap is the answer to the request for an update, resp and err, or where a switch that a
// process drives is the cause that no warden gave one, that of the warden that comes. ended says
// that the switch under way was an update and has ended first, which the journal tells.
func (f *updateFollower) inTheGap(op string, args any, resp api.Response, err error) (_ api.Response, _ error, ended bool) {
	j := f.journal()
	if !noWarden(err) || !j.UnderWay() || !j.Stands() || j.ToSettle() != "" {
		return resp, err, false
	}
	var stage stages.Clock
	clk, id := f.r.Env.Clock, j.ID
	since, driven := clk.Now(), clk.Now()
	ours := func(j *switchlog.Journal) bool {
		return j != nil && j.ID == id && (j.Caller == switchlog.CallerUpdate || j.Caller == switchlog.CallerAutomatic)
	}
	for noWarden(err) {
		now := clk.Now()
		if j.UnderWay() && j.ToSettle() == "" {
			if _, over := stage.Over(j, now); over {
				return resp, err, false
			}
			driven = now
		}
		if now.Sub(driven) >= f.scaled(followAway) {
			return resp, err, false
		}
		if ours(j) {
			f.stages(j)
		}
		f.waits(since)
		<-clk.NewTimer(f.scaled(followAgain)).C()
		if j = f.journal(); ours(j) && j.Result != nil { // the next warden would take the request for another update
			f.p.Switch = id
			return resp, err, true
		}
		resp, err = f.call(op, args)
	}
	f.p = updateProgress{} // the warden says what is under way
	f.was, _ = f.versions()
	return resp, err, false
}

// noWarden says whether err is that no warden answered.
func noWarden(err error) bool {
	var e *api.Error
	return errors.As(err, &e) && e.Code == console.CodeWardenDown
}
