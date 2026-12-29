package setup

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/switchlog"
)

// showLog prints the last lines of the log at path.
func (st *state) showLog(path string) {
	lines := outcome.LastLines(path, outcome.LogTail)
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(st.warn, "The last lines of %s:\n", st.tilde(path))
	for _, l := range lines {
		fmt.Fprintf(st.warn, "  %s\n", l)
	}
}

// failed fills the report of an install that ended with err.
func (st *state) failed(err error) {
	r := &st.report
	r.Outcome, r.Message, r.Exit = outcome.Failed, err.Error(), api.ExitError
	if n := (*outcome.NoLogin)(nil); errors.As(err, &n) {
		if r.Outcome = outcome.NeedsLogin; !n.Terminal {
			r.Exit = api.ExitNotAllowed
		}
	}
	if stop := (*outcome.Stop)(nil); errors.As(err, &stop) {
		r.Stage, r.Code, r.Detail = switchlog.StageCheck, stop.Code, stop.Detail
	}
	var s *outcome.SwitchError
	if !errors.As(err, &s) {
		return
	}
	r.From, r.Stage, r.Code, r.Detail, r.Log = s.From, s.Stage, s.Code, s.Reason, s.Log
	if s.InPlace {
		r.Exit = api.ExitWardenDown
	}
}

// stateOnline is the status' word for a service that is online.
const stateOnline = "online"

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

// waitOnline waits until the warden answers and the service of each of
// folders is online, at most api.OnlineWait. It returns those that are not, each
// with its reason, and the error of a warden that does not answer.
func (st *state) waitOnline(ctx context.Context, folders []string) ([]outcome.NotOnline, error) {
	if st.cfg.Warden == nil {
		return nil, nil
	}
	kctx, key := st.keys.Context(ctx)
	defer key.End()
	wctx, cancel := clock.WithTimeout(kctx, st.cfg.Clock, api.OnlineWait)
	defer cancel()
	var left []outcome.NotOnline
	for _, f := range folders { // until the warden says more
		left = append(left, outcome.NotOnline{Folder: f, Reason: wardenNotYet})
	}
	var last error
	told := false
	for {
		v, err := st.status(wctx)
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
			if st.noLogin != "" && !slices.ContainsFunc(v.Folders, func(f map[string]any) bool { return f["state"] == "starting" }) {
				return left, nil // they are held until there is one
			}
			if !told {
				fmt.Fprintf(st.warn, "Waiting for the services to come online: %s.\n", outcome.Folders(left))
				told = true
			}
		}
		if serr := clock.Sleep(wctx, st.cfg.Clock, entryPollInterval); serr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if st.waitEnded = key.Pressed(); st.waitEnded {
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

// entryShort is the short name of the host's entry in the status.
const entryShort = "entry"
