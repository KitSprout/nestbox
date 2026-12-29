package setup

import (
	"context"
	"errors"
	"fmt"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/sysservice"
	"nestbox/internal/textfmt"
)

// Warden is the running warden as install talks to it: one request, one
// response, as the command line does over the local socket.
type Warden interface {
	Call(ctx context.Context, req api.Request) (api.Response, error)
}

// Fixed values of the wait for the entry.
const (
	// entryPollInterval is the time between two looks at the status.
	entryPollInterval = 2 * time.Second
	// rowSetupComplete is the row that records the entry came online.
	rowSetupComplete = sysservice.SetupCompleteRow
	// reasonAlreadyServed is the status' reason of an entry Claude Code
	// refuses for some minutes, after its way of starting changed.
	reasonAlreadyServed = "already_served"
)

// statusView is what install reads of the status: the version of the running
// warden and the entry's state. Up to 0.4 both had other names.
type statusView struct {
	Host struct {
		Nestbox struct {
			Version string `json:"version"`
		} `json:"nestbox"`
		Former string `json:"nestbox_version"`
	} `json:"host"`
	Folders []map[string]any `json:"folders"`
}

// version is that of the running warden.
func (v statusView) version() string {
	if v.Host.Former != "" {
		return v.Host.Former
	}
	return v.Host.Nestbox.Version
}

// nameOf is the short name of a folder of the status.
func nameOf(f map[string]any) string {
	name, ok := f["folder"].(string)
	if !ok {
		name, _ = f["short"].(string)
	}
	return name
}

// The operation that answers the status, and its name up to 0.4: the warden
// that install asks can be the one of the version before.
const (
	opStatus       = "status_show"
	opStatusFormer = "status"
)

// status asks the warden for the status.
func (st *state) status(ctx context.Context) (v statusView, err error) {
	for _, op := range []string{opStatus, opStatusFormer} {
		req, err := api.NewRequest(op, "install", nil)
		if err != nil {
			return v, err
		}
		req.TTY = true
		resp, err := st.cfg.Warden.Call(ctx, req)
		if err != nil {
			return v, err
		}
		if resp.Error == nil || resp.Error.Code != api.CodeUnknownOp || op == opStatusFormer {
			err = resp.DecodeData(&v)
			return v, err
		}
	}
	return v, nil
}

// entryState asks the warden for the status and returns the host entry's
// state and reason. A warden that cannot be reached is the state "no warden".
func (st *state) entryState(ctx context.Context) (state, reason string, err error) {
	v, err := st.status(ctx)
	if errors.Is(err, api.ErrNoWarden) {
		return "no warden", wardenNotYet, nil
	}
	if err != nil {
		return "", "", err
	}
	for _, f := range v.Folders {
		if nameOf(f) == "entry" {
			state, _ = f["state"].(string)
			reason, _ = f["reason"].(string)
			return state, reason, nil
		}
	}
	return "unknown", "the entry is not in the status", nil
}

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
	st.firstEntry = st.fresh
	if st.cfg.Warden == nil {
		return errors.New("install has no connection to the warden")
	}
	if st.noLogin != "" {
		return errNotDone // it does not come online without a login
	}
	// Ctrl+C ends the wait alone.
	kctx, key := st.keys.Context(ctx)
	defer key.End()
	wait := max(st.cfg.AddWait, entryPollInterval) // the caller gives the setting's value
	wctx, cancel := clock.WithTimeout(kctx, st.cfg.Clock, wait)
	defer func() { cancel() }()
	last := ""
	is, why := "", wardenNotYet // the entry's state as the warden said it last
	silent := api.ErrNoWarden   // why it does not say it
	var refused time.Time       // when Claude Code was first seen to refuse the entry
	for {
		state, reason, err := st.entryState(wctx)
		if err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && state == stateOnline {
			return st.rec.Put(ctx, rowSetupComplete, st.cfg.Clock.Now().UTC().Format(time.RFC3339))
		}
		switch {
		case err == nil && state != "no warden":
			is, why, silent = state, notOnlineWhy(state, reason), nil
		case wctx.Err() == nil: // else the wait ended in the middle of the question
			if silent = err; err == nil {
				silent = api.ErrNoWarden
			}
		}
		seen := state
		if err != nil {
			seen = "error: " + err.Error()
		} else if reason != "" {
			seen += " (" + reasonWords(reason) + ")"
		}
		if err == nil && reason == reasonAlreadyServed {
			if refused.IsZero() {
				refused = st.cfg.Clock.Now()
				fmt.Fprintf(st.warn, "The entry is %s; this takes about five minutes, once.\n", seen)
			}
			if st.cfg.Clock.Now().Sub(refused) < api.ServedMax {
				// It comes back by itself: the wait begins when this ends.
				last = seen
				if clock.Sleep(kctx, st.cfg.Clock, entryPollInterval) == nil {
					cancel()
					wctx, cancel = clock.WithTimeout(kctx, st.cfg.Clock, wait)
					continue
				}
			}
		} else if seen != last && err == nil && reason != "" && state != "no warden" {
			// Only a state with a cause is said: where it is stuck and why.
			fmt.Fprintf(st.warn, "The entry is %s.\n", seen)
		}
		last = seen
		if err := clock.Sleep(wctx, st.cfg.Clock, entryPollInterval); err == nil {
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
		st.entryIs, st.report.Entry, st.entryAgain = why, is, st.fresh
		return errNotDone
	}
}

// wardenNotYet is why nothing is known of a service while the warden starts.
const wardenNotYet = "the warden is not answering yet"

// notOnlineWhy says why a service in state is not online: the reason in the
// words of the status, else the state.
func notOnlineWhy(state, reason string) string {
	if w := reasonWords(reason); w != "" {
		return w
	}
	return state
}

// reasonWords is a state's reason as the status says it to a person.
func reasonWords(reason string) string {
	if w, ok := textfmt.StateReasons[reason]; ok {
		return w
	}
	return reason
}
