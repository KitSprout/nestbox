package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/switchlog"
)

// How an install ended, as its JSON answer says it.
const (
	OutcomeInstalled        = "installed"
	OutcomeAlreadyInstalled = "already_installed"
	OutcomeFailed           = "failed"
	OutcomeNeedsLogin       = "needs_login"
)

// Report is what an install did. Texts are empty where there is nothing to
// say.
type Report struct {
	Outcome string
	Message string // the result line, or why it failed
	Version string // the version of the program that was installed
	From    string // the version before, where the host changed its version
	// Stage is the stage of the switch that failed, or the one with which it
	// was handed on.
	Stage, Code, Detail string
	Log                 string // the log of whoever drove the switch, where it failed
	// Extensions are the installed ones that do not run on the version.
	Extensions []switchlog.Extension
	NotOnline  []NotOnline
	Entry      string // the state of the host's entry, where it was read
	Exit       int    // the command's exit code
}

// NotOnline is a folder whose service was online when the switch began and
// did not come online on the new version.
type NotOnline struct{ Folder, Reason string }

// SwitchError is a switch of versions that did not end well.
type SwitchError struct {
	From, To            string
	Stage, Code, Reason string
	// InPlace: the new version stays in place; else the version before does,
	// and Runs says whether it runs.
	InPlace, Runs bool
	// Half: the stored data could not be put back whole.
	Half bool
	Log  string // "" for a refusal, of which the log says no more
	err  error
}

func (e *SwitchError) Unwrap() error { return e.err }

// stageDoes says what a stage does, for a sentence that says it failed.
var stageDoes = map[string]string{
	switchlog.StageFetch:    "placing its program",
	switchlog.StageCheck:    "the check of this host",
	switchlog.StageWarden:   "starting its warden",
	switchlog.StageServices: "restarting the services",
	switchlog.StageBackup:   "copying the stored data",
	switchlog.StageConvert:  "converting the stored data",
	switchlog.StageKeeper:   "changing to it",
	switchlog.StageStart:    "starting it",
	switchlog.StageDone:     "ending the switch",
}

func (e *SwitchError) Error() string {
	what := stageDoes[e.Stage]
	if what == "" {
		what = "a step"
	}
	reason := strings.TrimRight(e.Reason, ". \n")
	switch {
	case e.InPlace:
		s := fmt.Sprintf("nestbox %s is in place but does not run: %s failed (%s): %s.", e.To, what, e.Stage, reason)
		if e.From != "" && e.From != e.To {
			s += fmt.Sprintf(" To go back, run 'nestbox install --version %s'", e.From)
		}
		return s
	case e.Half:
		return fmt.Sprintf("nestbox %s is not installed: %s failed (%s): %s. The stored data is put back in part only, so nothing of "+
			"nestbox may run on it: run nestbox install again once the cause is gone", e.To, what, e.Stage, reason)
	}
	return fmt.Sprintf("nestbox %s is not installed: %s failed (%s): %s. %s", e.To, what, e.Stage, reason, e.before())
}

// before says how the version before stands.
func (e *SwitchError) before() string {
	who := "nestbox " + e.From
	switch e.From {
	case "":
		return "The stored data is as it was"
	case e.To:
		who = "The nestbox before"
	}
	if e.Runs {
		return who + " runs on"
	}
	return who + " stays in place and does not run; 'nestbox install' starts it"
}

// logTail is how many lines of the log a failed install shows.
const logTail = 20

// tailBytes is how much of the log's end is read for them.
const tailBytes = 64 << 10

// showLog prints the last lines of the log at path.
func (st *state) showLog(path string) {
	lines := lastLines(path, logTail)
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(st.warn, "The last lines of %s:\n", st.tilde(path))
	for _, l := range lines {
		fmt.Fprintf(st.warn, "  %s\n", l)
	}
}

func lastLines(path string, n int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	cut := false
	if fi, err := f.Stat(); err == nil && fi.Size() > tailBytes {
		_, err = f.Seek(-tailBytes, io.SeekEnd)
		cut = err == nil
	}
	b, err := io.ReadAll(f)
	if err != nil || len(b) == 0 {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if cut {
		lines = lines[1:] // the first is not whole
	}
	return lines[max(0, len(lines)-n):]
}

// failed fills the report of an install that ended with err.
func (r *Report) failed(err error) {
	r.Outcome, r.Message, r.Exit = OutcomeFailed, err.Error(), api.ExitError
	if errors.Is(err, errNoLogin) {
		r.Outcome = OutcomeNeedsLogin
	}
	var s *SwitchError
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
func (st *state) waitOnline(ctx context.Context, folders []string) ([]NotOnline, error) {
	if st.cfg.Warden == nil {
		return nil, nil
	}
	wctx, cancel := clock.WithTimeout(ctx, st.cfg.Clock, onlineWait)
	defer cancel()
	var left []NotOnline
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

func folderNames(left []NotOnline) []string {
	out := make([]string, len(left))
	for i, n := range left {
		out[i] = n.Folder
	}
	return out
}

// notOnline are those of folders that the status lists and whose service is
// not online.
func notOnline(v statusView, folders []string) []NotOnline {
	rows := map[string]map[string]any{}
	for _, f := range v.Folders {
		if short, _ := f["short"].(string); short != "" {
			rows[short] = f
		}
	}
	var out []NotOnline
	for _, name := range folders {
		f, listed := rows[name]
		if !listed || f["state"] == stateOnline {
			continue
		}
		reason, _ := f["reason"].(string)
		if reason = reasonWords(reason); reason == "" {
			reason, _ = f["state"].(string)
		}
		out = append(out, NotOnline{Folder: name, Reason: reason})
	}
	return out
}

// notOnlineLine says which services are not online after a switch.
func notOnlineLine(left []NotOnline) string {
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
