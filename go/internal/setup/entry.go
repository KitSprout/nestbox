package setup

import (
	"context"
	"errors"
	"fmt"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/setup/reach"
	"nestbox/internal/sysservice"
)

// Fixed values of the wait for the entry.
const (
	// rowSetupComplete is the row that records the entry came online.
	rowSetupComplete = sysservice.SetupCompleteRow
	// reasonAlreadyServed is the status' reason of an entry Claude Code
	// refuses for some minutes, after its way of starting changed.
	reasonAlreadyServed = "already_served"
)

// entryUnchanged skips the entry step done earlier unless this run
// restarted the system service: then the new warden and the entry are waited for
// again, so install says the entry is online only when it is.
func entryUnchanged(_ context.Context, st *state) (bool, error) { return !st.restarted, nil }

// runEntry brings the host entry online: its working folder and its trust
// are in place, so the warden's own work starts its service; install looks at
// the status until the entry is online, up to the wait for a new folder, and
// then records that setup is complete. While Claude Code refuses the entry for
// now, it waits on.
func runEntry(ctx context.Context, st *state) error {
	if st.PlatformStarts {
		return errNotDone
	}
	st.firstEntry = st.fresh
	if st.Cfg.Warden == nil {
		return errors.New("install has no connection to nestbox's background process")
	}
	if st.noLogin != "" {
		return errNotDone // it does not come online without a login
	}
	// Ctrl+C ends the wait alone.
	kctx, key := st.Keys.Context(ctx)
	defer key.End()
	wait := max(st.Cfg.AddWait, reach.PollInterval) // the caller gives the setting's value
	wctx, cancel := clock.WithTimeout(kctx, st.Cfg.Clock, wait)
	defer func() { cancel() }()
	last := ""
	is, why := "", reach.NotYet // the entry's state as the warden said it last
	silent := api.ErrNoWarden   // why it does not say it
	var refused time.Time       // when Claude Code was first seen to refuse the entry
	for {
		state, reason, err := reach.EntryState(wctx, st.Cfg.Warden)
		if err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && state == reach.StateOnline {
			return st.rec.Put(ctx, rowSetupComplete, st.Cfg.Clock.Now().UTC().Format(time.RFC3339))
		}
		switch {
		case err == nil && state != "no warden":
			is, why, silent = state, reach.NotOnlineWhy(state, reason), nil
		case wctx.Err() == nil: // else the wait ended in the middle of the question
			if silent = err; err == nil {
				silent = api.ErrNoWarden
			}
		}
		seen := state
		if err != nil {
			seen = "error: " + err.Error()
		} else if reason != "" {
			seen += " (" + reach.ReasonWords(reason) + ")"
		}
		if err == nil && reason == reasonAlreadyServed {
			if refused.IsZero() {
				refused = st.Cfg.Clock.Now()
				fmt.Fprintf(st.Warn, "The entry is %s; this takes about five minutes, once.\n", seen)
			}
			if st.Cfg.Clock.Now().Sub(refused) < api.ServedMax {
				// It comes back by itself: the wait begins when this ends.
				last = seen
				if clock.Sleep(kctx, st.Cfg.Clock, reach.PollInterval) == nil {
					cancel()
					wctx, cancel = clock.WithTimeout(kctx, st.Cfg.Clock, wait)
					continue
				}
			}
		} else if seen != last && err == nil && reason != "" && state != "no warden" {
			// Only a state with a cause is said: where it is stuck and why.
			fmt.Fprintf(st.Warn, "The entry is %s.\n", seen)
		}
		last = seen
		if err := clock.Sleep(wctx, st.Cfg.Clock, reach.PollInterval); err == nil {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// It comes online by itself once what holds it is gone; only a warden that
		// does not answer in all this time is a failure.
		if st.waitEnded = key.Pressed(); silent != nil && !st.waitEnded {
			st.late = st.silent(silent)
			return errNotDone
		}
		st.entryIs, st.Report.Entry, st.entryAgain = why, is, st.fresh
		return errNotDone
	}
}
