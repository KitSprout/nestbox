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
func Converting(lay layout.Layout) string {
	if j := underWay(lay); j != nil && j.Stage != switching.StageFetch && j.Stage != switching.StageCheck {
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
