package console

import (
	"context"
	"errors"

	"nestbox/internal/api"
	"nestbox/internal/clock"
)

// Call sends one operation. A request that was surely not sent is sent once
// more on a new connection. Where no warden answers during a switch of versions,
// the error says so. An answer that names a job to wait for is said once, and the
// request sent again until the job has ended, through the end of the warden that
// a switch of versions brings.
func (r *Run) Call(op string, args any) (api.Response, error) {
	req, err := api.NewRequest(op, r.cid, args)
	if err != nil {
		return api.Response{}, err
	}
	req.TTY = r.Env.Terminal
	req.Want = r.want(op)
	for waits := false; ; {
		resp, err := r.Env.Client.Call(req)
		if errors.Is(err, api.ErrNotSent) {
			resp, err = r.Env.Client.Call(req)
		}
		r.host, r.made = resp.Host, resp.Public
		if resp.Host != "" {
			r.Out.OfHost(append([]string{resp.Host}, resp.HostWas...)...)
		}
		updating := false
		if err != nil {
			err, updating = r.away(err)
		}
		switch {
		case err == nil && resp.WaitingFor != "":
			if !waits {
				r.Note("Waiting for %s.", api.JobEnd(resp.WaitingFor))
			}
			waits = true
		case !waits || !updating:
			return resp, err
		}
		if err := clock.Sleep(context.Background(), r.Env.Clock, api.AskAgain); err != nil {
			return resp, err
		}
	}
}

// CallFailed ends a command whose request got no answer.
func (r *Run) CallFailed(err error) int {
	var e *api.Error
	if errors.As(err, &e) {
		return r.PrintError(e)
	}
	return r.PrintError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError,
		Message: "The warden did not answer: " + err.Error() + "."})
}

// Notices prints the conditions the user must know now, one line each,
// before anything else of the command.
func (r *Run) Notices(resp api.Response) {
	for _, n := range resp.Notices {
		r.ErrOut.Diagnostic("warning", n)
	}
}

// Refused ends a command the warden answered with an error.
func (r *Run) Refused(resp api.Response) int {
	if resp.Error == nil {
		return r.PrintError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError,
			Message: "The warden answered with an error and gave no reason."})
	}
	return r.PrintError(resp.Error)
}
