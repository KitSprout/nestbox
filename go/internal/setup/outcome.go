package setup

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/reach"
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
	if u := (*outcome.Unconfirmed)(nil); errors.As(err, &u) {
		r.Outcome, r.Exit, r.Detail = outcome.NeedsConfirmation, api.ExitNotAllowed, strings.TrimSpace(u.Says)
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

// waitOnline waits for the services of folders to come online.
func (st *state) waitOnline(ctx context.Context, folders []string) ([]outcome.NotOnline, error) {
	if st.cfg.Warden == nil {
		return nil, nil
	}
	return reach.Wait{Warden: st.cfg.Warden, Clock: st.cfg.Clock, Keys: st.keys, Warn: st.warn, Held: st.noLogin != "", Ended: &st.waitEnded}.For(ctx, folders)
}
