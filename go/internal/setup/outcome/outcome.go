// Package outcome holds how an install ended and the words that say so.
package outcome

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/switchlog"
)

// How an install ended, as its JSON answer says it.
const (
	Installed         = "installed"
	AlreadyInstalled  = "already_installed"
	Failed            = "failed"
	NeedsLogin        = "needs_login"
	NeedsConfirmation = "needs_confirmation"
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
	CopyAt     time.Time // of the saved copy that the data goes back to; zero for none
	Entry      string    // the state of the host's entry, where it was read
	Exit       int       // the command's exit code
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
	// Onwards: a saved copy took the data's place at least in part, so the switch goes on
	// to the version: by the keeper where that runs, else by the next install.
	Onwards bool
	Log     string // "" for a refusal, of which the log says no more
	Err     error
}

// Own is an install that goes on by the install of another program, which takes the
// place of this process.
type Own struct {
	Exe   string
	After *After // the switch that this process saw to; nil for none
}

// After is what an install is told that goes on once another program has switched the
// host to its version: the switch, and the folders whose service was online before it.
type After struct {
	Switch string   `json:"switch"`
	Online []string `json:"online"`
}

func (e *Own) Error() string { return "the install goes on with " + e.Exe }

// Unconfirmed is an install that goes back to an earlier version, which nobody was there
// to say yes to.
type Unconfirmed struct {
	From, To string
	Says     string // what the user would have been asked about
}

func (e *Unconfirmed) Error() string {
	return fmt.Sprintf("going back from nestbox %s to %s needs your yes: run this in a terminal. nestbox %s stays in place", e.From, e.To, e.From)
}

// Stop is an install that ends before it writes anything, since this host is not one
// it can install on as it stands.
type Stop struct {
	Code, Text string
	Detail     string // the reason alone
}

func (e *Stop) Error() string { return e.Text }

// NoLogin is a first install that ended without a login: nothing of nestbox runs
// before there is one.
type NoLogin struct {
	Why      string
	Terminal bool // the install ran at a terminal, where a person can log in
}

func (e *NoLogin) Error() string {
	where := ""
	if !e.Terminal {
		where = " in a terminal"
	}
	return fmt.Sprintf("nestbox does not run yet, since it has no login to Claude (%s). Run 'nestbox install' again%s to log in; "+
		"the steps already done are kept", e.Why, where)
}

// Unwrap gives the cause.
func (e *SwitchError) Unwrap() error { return e.Err }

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
	case e.Onwards:
		if e.Stage == switchlog.StageConvert {
			what = "putting the saved copy of the data back"
		}
		s := fmt.Sprintf("nestbox %s is not in place yet: %s failed (%s): %s. The data goes back to the copy already, so nestbox %s does not run any more; ",
			e.To, what, e.Stage, reason, e.From)
		if e.Runs {
			return s + "nestbox tries again by itself, and 'nestbox version' shows the result"
		}
		return s + "run nestbox install again once the cause is gone"
	case e.Code == switchlog.CodeCancelled && e.Reason == "":
		return fmt.Sprintf("nestbox %s is not installed: it was cancelled before anything had changed. %s", e.To, e.before())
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

// LogTail is how many lines of the log a failed install shows.
//
//nestbox:fixed install_log_tail
const LogTail = 20

// tailBytes is how much of the log's end is read for them.
const tailBytes = 64 << 10

// LastLines are the last n lines of the log at path, fewer where it is shorter
// or its end is long.
func LastLines(path string, n int) []string {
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

// StageBegins is the line that says a stage begins; a stage without one is
// followed at once by the result.
var StageBegins = map[string]string{
	switchlog.StageFetch:    "Placing nestbox %s...",
	switchlog.StageCheck:    "Checking this host for nestbox %s...",
	switchlog.StageWarden:   "Starting the warden of nestbox %s...",
	switchlog.StageServices: "Restarting the services on nestbox %s...",
	switchlog.StageBackup:   "Copying the stored data before nestbox %s converts it...",
	switchlog.StageConvert:  "Converting the stored data for nestbox %s...",
	switchlog.StageKeeper:   "Changing to nestbox %s; all services restart...",
	switchlog.StageStart:    "Starting nestbox %s...",
}

// RestoreBegins are the lines that differ where a saved copy of the stored data is put
// back.
var RestoreBegins = map[string]string{switchlog.StageConvert: "Putting the saved copy of the data back for nestbox %s..."}

// WaitWords is the line that says what a switch waits for, "" for nothing.
func WaitWords(j *switchlog.Journal) string {
	w := j.WaitingFor
	if w == nil || j.Result != nil {
		return ""
	}
	switch w.What {
	case switchlog.WaitIdle:
		return "Waiting for idle folders: " + strings.Join(w.Folders, ", ") + "."
	}
	return "Waiting for " + api.JobEnd(w.What) + "."
}

// Folders names the folders of left.
func Folders(left []NotOnline) string {
	out := make([]string, len(left))
	for i, n := range left {
		out[i] = n.Folder
	}
	return strings.Join(out, ", ")
}

// NotOnlineLine says which services are not online after a switch.
func NotOnlineLine(left []NotOnline) string {
	who := make([]string, len(left))
	for i, n := range left {
		name, why := n.Folder, n.Reason
		if name == "entry" {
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
