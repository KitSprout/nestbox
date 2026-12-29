package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/setup/ctrlc"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/textfmt"
)

// Warden is the running warden as install talks to it: one request, one
// response, as the command line does over the local socket.
type Warden interface {
	Call(ctx context.Context, req api.Request) (api.Response, error)
}

// entryPollInterval is the time between two looks at the status.
const entryPollInterval = 2 * time.Second

// statusView is what install reads of the status: the version of the running
// warden and the entry's state.
type statusView struct {
	Host struct {
		Version string `json:"nestbox_version"`
	} `json:"host"`
	Folders []map[string]any `json:"folders"`
}

// The operation that answers the status, and its name up to 0.4: the warden
// that install asks can be the one of the version before.
const (
	opStatus       = "status_show"
	opStatusFormer = "status"
)

// statusOf asks the warden for the status.
func statusOf(ctx context.Context, w Warden) (v statusView, err error) {
	for _, op := range []string{opStatus, opStatusFormer} {
		req, err := api.NewRequest(op, "install", nil)
		if err != nil {
			return v, err
		}
		req.TTY = true
		resp, err := w.Call(ctx, req)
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

// entryStateOf asks the warden for the status and returns the host entry's
// state and reason. A warden that cannot be reached is the state "no warden".
func entryStateOf(ctx context.Context, w Warden) (state, reason string, err error) {
	v, err := statusOf(ctx, w)
	if errors.Is(err, api.ErrNoWarden) {
		return "no warden", wardenNotYet, nil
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

// stateOnline is the status' word for a service that is online.
const stateOnline = "online"

// entryShort is the short name of the host's entry in the status.
const entryShort = "entry"

// onlineIn are the folders of a status whose service is online.
func onlineIn(v statusView) []string {
	var out []string
	for _, f := range v.Folders {
		if short, _ := f["short"].(string); short != "" && f["state"] == stateOnline {
			out = append(out, short)
		}
	}
	return out
}

// onlineWait is a wait for services to come online.
type onlineWait struct {
	Warden Warden
	Clock  clock.Clock
	Keys   *ctrlc.Keys // Ctrl+C ends the wait alone
	Warn   io.Writer
	Held   bool  // no login: services that are not starting are held until there is one
	Ended  *bool // set where the wait ran out or was ended: whether by the user
}

// For waits until the warden answers and the service of each of
// folders is online, at most api.OnlineWait. It returns those that are not, each
// with its reason, and the error of a warden that does not answer.
func (w onlineWait) For(ctx context.Context, folders []string) ([]outcome.NotOnline, error) {
	kctx, key := w.Keys.Context(ctx)
	defer key.End()
	wctx, cancel := clock.WithTimeout(kctx, w.Clock, api.OnlineWait)
	defer cancel()
	var left []outcome.NotOnline
	for _, f := range folders { // until the warden says more
		left = append(left, outcome.NotOnline{Folder: f, Reason: wardenNotYet})
	}
	var last error
	told := false
	for {
		v, err := statusOf(wctx, w.Warden)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if wctx.Err() == nil { // else the wait ended in the middle of the question
			last = err
		}
		if err == nil {
			if left = notOnline(v, folders); len(left) == 0 {
				return nil, nil
			}
			if w.Held && !slices.ContainsFunc(v.Folders, func(f map[string]any) bool { return f["state"] == "starting" }) {
				return left, nil // they are held until there is one
			}
			if !told {
				fmt.Fprintf(w.Warn, "Waiting for the services to come online: %s.\n", outcome.Folders(left))
				told = true
			}
		}
		if serr := clock.Sleep(wctx, w.Clock, entryPollInterval); serr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if *w.Ended = key.Pressed(); *w.Ended {
				return left, nil
			}
			return left, last
		}
	}
}

// notOnline are those of folders that the status lists and whose service is
// not online.
func notOnline(v statusView, folders []string) []outcome.NotOnline {
	rows := map[string]map[string]any{}
	for _, f := range v.Folders {
		if short, _ := f["short"].(string); short != "" {
			rows[short] = f
		}
	}
	var out []outcome.NotOnline
	for _, name := range folders {
		f, listed := rows[name]
		if !listed || f["state"] == stateOnline {
			continue
		}
		state, _ := f["state"].(string)
		reason, _ := f["reason"].(string)
		out = append(out, outcome.NotOnline{Folder: name, Reason: notOnlineWhy(state, reason)})
	}
	return out
}
