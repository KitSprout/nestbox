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
	if lay.Data == "" { // no data location is known
		return ""
	}
	j, err := switching.Read(lay.SwitchJournal())
	if err != nil || !j.Under() {
		return ""
	}
	return fmt.Sprintf("nestbox is updating to %s (%s)", j.To, j.Stage)
}
