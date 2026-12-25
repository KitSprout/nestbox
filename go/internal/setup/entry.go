package setup

import (
	"context"
	"errors"
	"fmt"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/layout"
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
	// callTimeout bounds one request to the warden.
	callTimeout = 30 * time.Second
	// rowSetupComplete is the row that records the entry came online.
	rowSetupComplete = sysservice.SetupCompleteRow
	// reasonAlreadyServed is the status' reason of an entry Claude Code
	// refuses for some minutes, after its way of starting changed.
	reasonAlreadyServed = "already_served"
	// refusedWait is how long install waits for that to end.
	refusedWait = 15 * time.Minute
)

// SocketWarden is the warden at the data location's socket. A warden that is
// not running, or has not opened its socket yet, answers with an error that
// wraps api.ErrNoWarden.
func SocketWarden(lay layout.Layout, clk clock.Clock) Warden { return socketWarden{lay, clk} }

type socketWarden struct {
	lay layout.Layout
	clk clock.Clock
}

func (w socketWarden) Call(ctx context.Context, req api.Request) (api.Response, error) {
	actx, cancel := clock.WithTimeout(ctx, w.clk, callTimeout)
	defer cancel()
	conn, err := api.Dial(actx, w.lay.Socket())
	if err != nil {
		return api.Response{}, err
	}
	defer conn.Close()
	// closing the connection ends the read of an answer that does not come
	stop := context.AfterFunc(actx, func() { conn.Close() })
	defer stop()
	resp, err := api.Call(conn, req)
	if err != nil && actx.Err() != nil {
		return api.Response{}, fmt.Errorf("the warden did not answer within %s: %w", callTimeout, actx.Err())
	}
	return resp, err
}

// statusView is what install reads of the status: the version of the running
// warden and the entry's state.
type statusView struct {
	Host struct {
		Version string `json:"nestbox_version"`
	} `json:"host"`
	Folders []map[string]any `json:"folders"`
}

// status asks the warden for the status.
func (st *state) status(ctx context.Context) (v statusView, err error) {
	req, err := api.NewRequest("status", "install", nil)
	if err != nil {
		return v, err
	}
	req.TTY = true
	resp, err := st.cfg.Warden.Call(ctx, req)
	if err != nil {
		return v, err
	}
	err = resp.DecodeData(&v)
	return v, err
}

// entryState asks the warden for the status and returns the host entry's
// state and reason. A warden that cannot be reached is the state "no warden".
func (st *state) entryState(ctx context.Context) (state, reason string, err error) {
	v, err := st.status(ctx)
	if errors.Is(err, api.ErrNoWarden) {
		return "no warden", "the warden is not answering yet", nil
	}
	if err != nil {
		return "", "", err
	}
	for _, f := range v.Folders {
		if f["short"] == "entry" {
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
	wait := max(st.cfg.AddWait, entryPollInterval) // the caller gives the setting's value
	wctx, cancel := clock.WithTimeout(ctx, st.cfg.Clock, wait)
	defer func() { cancel() }()
	began, last := st.cfg.Clock.Now(), ""
	var refused time.Time // when Claude Code was first seen to refuse the entry
	for {
		state, reason, err := st.entryState(wctx)
		if err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && state == "online" {
			return st.rec.put(ctx, rowSetupComplete, st.cfg.Clock.Now().UTC().Format(time.RFC3339))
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
			if st.cfg.Clock.Now().Sub(refused) < refusedWait {
				// It comes back by itself: the wait begins when this ends.
				last = seen
				if err := clock.Sleep(ctx, st.cfg.Clock, entryPollInterval); err != nil {
					return err
				}
				cancel()
				wctx, cancel = clock.WithTimeout(ctx, st.cfg.Clock, wait)
				continue
			}
		} else if seen != last && err == nil && reason != "" && state != "no warden" {
			// Only a state with a cause is said: where it is stuck and why.
			fmt.Fprintf(st.warn, "The entry is %s.\n", seen)
		}
		last = seen
		if err := clock.Sleep(wctx, st.cfg.Clock, entryPollInterval); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			after := "within " + wait.String()
			if !refused.IsZero() {
				after = "after " + st.cfg.Clock.Now().Sub(began).Truncate(time.Second).String()
			}
			return fmt.Errorf("the host entry was not online %s (it was %s); see nestbox status and the logs, then run nestbox install again", after, last)
		}
	}
}

// reasonWords is a state's reason as the status says it to a person.
func reasonWords(reason string) string {
	if w, ok := textfmt.StateReasons[reason]; ok {
		return w
	}
	return reason
}
