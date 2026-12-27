package setup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/setup/outcome"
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
	if errors.Is(err, errNoLogin) {
		r.Outcome = outcome.NeedsLogin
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

// onlineWait is how long install waits after a switch for the services that
// were online when it began.
const onlineWait = 3 * time.Minute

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
// folders is online, at most onlineWait. It returns those that are not, each
// with its reason, and the error of a warden that does not answer.
func (st *state) waitOnline(ctx context.Context, folders []string) ([]outcome.NotOnline, error) {
	if st.cfg.Warden == nil {
		return nil, nil
	}
	wctx, cancel := clock.WithTimeout(ctx, st.cfg.Clock, onlineWait)
	defer cancel()
	var left []outcome.NotOnline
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
			if !told {
				fmt.Fprintf(st.warn, "Waiting for the services to come online: %s.\n", strings.Join(folderNames(left), ", "))
				told = true
			}
		}
		if serr := clock.Sleep(wctx, st.cfg.Clock, entryPollInterval); serr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return left, last
		}
	}
}

func folderNames(left []outcome.NotOnline) []string {
	out := make([]string, len(left))
	for i, n := range left {
		out[i] = n.Folder
	}
	return out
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
		reason, _ := f["reason"].(string)
		if reason = reasonWords(reason); reason == "" {
			reason, _ = f["state"].(string)
		}
		out = append(out, outcome.NotOnline{Folder: name, Reason: reason})
	}
	return out
}

// notOnlineLine says which services are not online after a switch.
func notOnlineLine(left []outcome.NotOnline) string {
	who := make([]string, len(left))
	for i, n := range left {
		name, why := n.Folder, n.Reason
		if name == entryShort {
			name = "the entry"
		}
		// By itself "exit 1" reads as the end of this command.
		if code, ok := strings.CutPrefix(why, "exit "); ok {
			why = "its service ended with exit code " + code
		} else if sig, ok := strings.CutPrefix(why, "signal "); ok {
			why = "its service was ended by the signal " + sig
		}
		who[i] = name + " (" + why + ")"
	}
	return "nestbox is installed. Not online: " + strings.Join(who, ", ") + "."
}

// entryShort is the short name of the host's entry in the status.
const entryShort = "entry"
