package console

import (
	"fmt"

	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/switching"
)

// Updating says that nestbox is switching to another version, and how far it
// is, for a command that finds no warden; "" when it is not, or when the
// switch's journal cannot be read.
func Updating(lay layout.Layout, procs proc.Proc) string {
	if j := underWay(lay, procs); j != nil {
		return updatingText(j)
	}
	return ""
}

// UpdatingOrStuck is what Updating says, and what to do where the switch may
// have changed the stored data and nothing drives it.
func UpdatingOrStuck(lay layout.Layout, procs proc.Proc) string {
	j := underWay(lay, procs)
	switch {
	case j == nil:
		return ""
	case j.Undriven(procs):
		return updatingText(j) + ", and " + switching.UndrivenWords
	}
	return updatingText(j)
}

// SwitchOf is what nestbox version says of the journal: a switch to the version
// to that has come further than its check, or that the last one, from this
// version, returned or failed; to is "" then. Both are "" where it says
// neither, and where it cannot be read.
func SwitchOf(env Env) (to, words string) {
	j := journal(env.Layout)
	switch {
	case j.PastCheck():
		words = fmt.Sprintf("switching to %s: %s", j.To, j.Stage)
		if j.Undriven(env.Proc) {
			words += ", and " + switching.UndrivenWords
		}
		return j.To, words
	case j == nil || j.Kind == switching.KindClaude || !j.Ended() || j.From != env.Version ||
		j.Result.Outcome == switching.OutcomeDone || j.Result.Code == switching.CodeCancelled:
		return "", ""
	}
	words = fmt.Sprintf("the switch to %s failed: %s", j.To, j.Result.Stage)
	if j.Result.Code != "" {
		words += ", " + j.Result.Code
	}
	return "", words
}

// Converting is what UpdatingOrStuck says, for a command that writes stored
// data without the warden: from the copy made of the data on, until the switch
// has a result, what it writes would be lost when the data goes back. ""
// before that and when there is no switch.
func Converting(env Env) string {
	if underWay(env.Layout, env.Proc).PastCheck() {
		return UpdatingOrStuck(env.Layout, env.Proc)
	}
	return ""
}

// Driven is what Converting says, but only while the process that drives the
// switch still runs. install and uninstall go by it: where nothing drives the
// switch any more they have it settled first. uninstall --purge goes by nothing:
// it is the way out where a switch never ends.
func Driven(env Env) string {
	if j := underWay(env.Layout, env.Proc); j.PastCheck() && switching.DriverOf(env.Proc, j.Driver).Runs() {
		return updatingText(j)
	}
	return ""
}

func updatingText(j *switching.Journal) string {
	return fmt.Sprintf("nestbox is updating to %s (%s)", j.To, j.Stage)
}

// underWay is the journal of the switch that stands in the way; nil when none
// does.
func underWay(lay layout.Layout, procs proc.Proc) *switching.Journal {
	if j := journal(lay); j.Stands(procs) {
		return j
	}
	return nil
}

// journal is the journal of the last switch; nil when there is none or it
// cannot be read.
func journal(lay layout.Layout) *switching.Journal {
	if lay.Data == "" { // no data location is known
		return nil
	}
	j, err := switching.Read(lay.SwitchJournal())
	if err != nil {
		return nil
	}
	return j
}
