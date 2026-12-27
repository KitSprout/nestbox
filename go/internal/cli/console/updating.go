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
func Updating(lay layout.Layout) string {
	if j := underWay(lay); j != nil {
		return updatingText(j)
	}
	return ""
}

// UpdatingOrStuck is what Updating says, and what to do where the switch may
// have changed the stored data and nothing drives it.
func UpdatingOrStuck(lay layout.Layout, procs proc.Proc) string {
	j := underWay(lay)
	switch {
	case j == nil:
		return ""
	case j.PastCheck() && !switching.DriverOf(procs, j.Driver).Runs():
		return updatingText(j) + ", and nothing drives it: run 'nestbox install' to settle it"
	}
	return updatingText(j)
}

// Converting is what UpdatingOrStuck says, for a command that writes stored
// data without the warden: from the copy made of the data on, until the switch
// has a result, what it writes would be lost when the data goes back. ""
// before that and when there is no switch.
func Converting(env Env) string {
	if underWay(env.Layout).PastCheck() {
		return UpdatingOrStuck(env.Layout, env.Proc)
	}
	return ""
}

// Driven is what Converting says, but only while the process that drives the
// switch still runs. install and uninstall go by it: where nothing drives the
// switch any more they have it settled first. uninstall --purge goes by nothing:
// it is the way out where a switch never ends.
func Driven(env Env) string {
	if j := underWay(env.Layout); j.PastCheck() && switching.DriverOf(env.Proc, j.Driver).Runs() {
		return updatingText(j)
	}
	return ""
}

func updatingText(j *switching.Journal) string {
	return fmt.Sprintf("nestbox is updating to %s (%s)", j.To, j.Stage)
}

// underWay is the journal of the switch that is under way; nil when none is.
func underWay(lay layout.Layout) *switching.Journal {
	if lay.Data == "" { // no data location is known
		return nil
	}
	j, err := switching.Read(lay.SwitchJournal())
	if err != nil || !j.Under() {
		return nil
	}
	return j
}
