// Package reach asks the running warden how nestbox stands: which version it is of and
// which services are online, once or until they are.
package reach

import (
	"context"
	"encoding/json"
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

// PollInterval is the time between two looks at the status.
const PollInterval = 2 * time.Second

// View is what install reads of the status: the version of the running
// warden and how the entry and the folders stand.
type View struct {
	Version string
	Folders []map[string]any
}

// UnmarshalJSON reads the status of this version, and that of one up to 0.4, which has
// other names for the version and for a folder.
func (v *View) UnmarshalJSON(b []byte) error {
	var a struct {
		Host struct {
			Nestbox struct {
				Version string `json:"version"`
			} `json:"nestbox"`
			Former string `json:"nestbox_version"`
		} `json:"host"`
		Folders []map[string]any `json:"folders"`
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	*v = View{a.Host.Nestbox.Version, a.Folders}
	if a.Host.Former != "" {
		v.Version = a.Host.Former
	}
	for _, f := range v.Folders {
		if name, former := f["short"]; former {
			f["folder"] = name
		}
	}
	return nil
}

// The operation that answers the status, and its name up to 0.4: the warden
// that install asks can be the one of the version before.
const (
	OpStatus       = "status_show"
	OpStatusFormer = "status"
)

// Status asks the warden for the status.
func Status(ctx context.Context, w Warden) (v View, err error) {
	for _, op := range []string{OpStatus, OpStatusFormer} {
		req, err := api.NewRequest(op, "install", nil)
		if err != nil {
			return v, err
		}
		req.TTY = true
		resp, err := w.Call(ctx, req)
		if err != nil {
			return v, err
		}
		if resp.Error == nil || resp.Error.Code != api.CodeUnknownOp || op == OpStatusFormer {
			err = resp.DecodeData(&v)
			return v, err
		}
	}
	return v, nil
}

// EntryState asks the warden for the status and returns the host entry's
// state and reason. A warden that cannot be reached is the state "no warden".
func EntryState(ctx context.Context, w Warden) (state, reason string, err error) {
	v, err := Status(ctx, w)
	if errors.Is(err, api.ErrNoWarden) {
		return "no warden", NotYet, nil
	}
	if err != nil {
		return "", "", err
	}
	for _, f := range v.Folders {
		if f["folder"] == "entry" {
			state, _ = f["state"].(string)
			reason, _ = f["reason"].(string)
			return state, reason, nil
		}
	}
	return "unknown", "the entry is not in the status", nil
}

// NotYet is why nothing is known of a service while the warden starts.
const NotYet = "nestbox's background process is not answering yet"

// NotOnlineWhy says why a service in state is not online: the reason in the
// words of the status, else the state.
func NotOnlineWhy(state, reason string) string {
	if w := ReasonWords(reason); w != "" {
		return w
	}
	return state
}

// ReasonWords is a state's reason as the status says it to a person.
func ReasonWords(reason string) string {
	if w, ok := textfmt.StateReasons[reason]; ok {
		return w
	}
	return reason
}

// StateOnline is the status' word for a service that is online.
const StateOnline = "online"

// EntryShort is the short name of the host's entry in the status.
const EntryShort = "entry"

// OnlineIn are the folders of a status whose service is online.
func OnlineIn(v View) []string {
	var out []string
	for _, f := range v.Folders {
		if short, _ := f["folder"].(string); short != "" && f["state"] == StateOnline {
			out = append(out, short)
		}
	}
	return out
}

// Wait is a wait for services to come online.
type Wait struct {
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
func (w Wait) For(ctx context.Context, folders []string) ([]outcome.NotOnline, error) {
	kctx, key := w.Keys.Context(ctx)
	defer key.End()
	wctx, cancel := clock.WithTimeout(kctx, w.Clock, api.OnlineWait)
	defer cancel()
	var left []outcome.NotOnline
	for _, f := range folders { // until the warden says more
		left = append(left, outcome.NotOnline{Folder: f, Reason: NotYet})
	}
	var last error
	told := false
	for {
		v, err := Status(wctx, w.Warden)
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
		if serr := clock.Sleep(wctx, w.Clock, PollInterval); serr != nil {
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
func notOnline(v View, folders []string) []outcome.NotOnline {
	rows := map[string]map[string]any{}
	for _, f := range v.Folders {
		if short, _ := f["folder"].(string); short != "" {
			rows[short] = f
		}
	}
	var out []outcome.NotOnline
	for _, name := range folders {
		f, listed := rows[name]
		if !listed || f["state"] == StateOnline {
			continue
		}
		state, _ := f["state"].(string)
		reason, _ := f["reason"].(string)
		out = append(out, outcome.NotOnline{Folder: name, Reason: NotOnlineWhy(state, reason)})
	}
	return out
}
