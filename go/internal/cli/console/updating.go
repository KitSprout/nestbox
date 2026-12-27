package console

import (
	"fmt"

	"nestbox/internal/layout"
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

// Converting is what Updating says, for a command that writes stored data
// without the warden: from the copy made of the data on, until the switch has
// a result, what it writes would be lost when the data goes back. "" before
// that and when there is no switch.
func Converting(env Env) string {
	if j := converted(env.Layout); j != nil {
		return updatingText(j)
	}
	return ""
}

// Driven is what Converting says, but only while the process that drives the
// switch still runs. install goes by it: where nothing drives the switch any
// more it repairs the host, and the keeper that starts settles the journal.
func Driven(env Env) string {
	if j := converted(env.Layout); j != nil && switching.DriverOf(env.Proc, j.Driver) == switching.DriverRuns {
		return updatingText(j)
	}
	return ""
}

// converted is the journal of a switch at its copy of the data or later that
// has no result; nil when there is none.
func converted(lay layout.Layout) *switching.Journal {
	j := underWay(lay)
	if j == nil || j.Stage == switching.StageFetch || j.Stage == switching.StageCheck {
		return nil
	}
	return j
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
