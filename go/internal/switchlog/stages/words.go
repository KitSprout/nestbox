// Package stages says where a switch of versions stands to who waits for it: the line
// with which a stage begins, what is waited for, and when one takes longer than it may.
package stages

import (
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/switchlog"
)

// Begins is the line that says a stage begins; a stage without one is
// followed at once by the result.
var Begins = map[string]string{
	switchlog.StageFetch:    "Placing nestbox %s...",
	switchlog.StageCheck:    "Checking this host for nestbox %s...",
	switchlog.StageWarden:   "Starting the background process of nestbox %s...",
	switchlog.StageServices: "Restarting the services on nestbox %s...",
	switchlog.StageBackup:   "Copying the stored data before nestbox %s converts it...",
	switchlog.StageConvert:  "Converting the stored data for nestbox %s...",
	switchlog.StageKeeper:   "Changing to nestbox %s; all services restart...",
	switchlog.StageStart:    "Starting nestbox %s...",
}

// RestoreBegins are the lines that differ where a saved copy of the stored data is put
// back.
var RestoreBegins = map[string]string{switchlog.StageConvert: "Putting the saved copy of the data back for nestbox %s..."}

// Waits is the line that says what a switch waits for, "" for nothing.
func Waits(j *switchlog.Journal) string {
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

// UpdateBegins are the lines that differ where nestbox update follows an update: it
// downloads the version, and one that keeps the services running tries it in one folder.
var UpdateBegins = map[string]string{
	switchlog.StageFetch:    "Downloading nestbox %s...",
	switchlog.StageServices: "Trying nestbox %s in one folder first...",
}

// InOrder are the stages in the order in which a switch goes through them, of which each
// kind has some.
var InOrder = []string{switchlog.StageFetch, switchlog.StageCheck, switchlog.StageWarden, switchlog.StageServices, switchlog.StageBackup,
	switchlog.StageConvert, switchlog.StageKeeper, switchlog.StageStart}

var does = map[string]string{
	switchlog.StageFetch:    "placing its program",
	switchlog.StageCheck:    "the check of this host",
	switchlog.StageWarden:   "starting its background process",
	switchlog.StageServices: "restarting the services",
	switchlog.StageBackup:   "copying the stored data",
	switchlog.StageConvert:  "converting the stored data",
	switchlog.StageKeeper:   "changing to it",
	switchlog.StageStart:    "starting it",
	switchlog.StageDone:     "ending the switch",
}

// Does says what a stage does, for a sentence that says it failed.
func Does(stage string) string {
	if what := does[stage]; what != "" {
		return what
	}
	return "a step"
}
