package goback

import (
	"fmt"

	"nestbox/internal/releases"
)

// Newer is a database that a later version wrote, as a program finds it that does not read
// it.
type Newer struct {
	By       string // the version that wrote it, as the database has it
	Running  string // the version of the program
	Database string // its file; "" where it does not help to move that away
	Kept     bool   // a saved copy of the data from before is there that the program reads
	Newest   bool   // an update to the newest release may be a way
	Platform bool   // a platform brings nestbox's versions to this host, and no install does
}

// WaysOut says what can be done. Nestbox takes none of these ways by itself. A build
// without the number of a release can neither be fetched nor gone back to.
func (n Newer) WaysOut() string {
	by, says := releases.ValidVersion(n.By), "Install a newer nestbox"
	switch {
	case n.Platform && by:
		says = fmt.Sprintf("Update the app to nestbox %s, which wrote it, or later", n.By)
	case n.Platform:
		says = "Update the app to a newer nestbox"
	case by && n.Newest:
		says = fmt.Sprintf("Run 'nestbox update' to bring the newest nestbox, or 'nestbox install --version %s' to bring the version that wrote it", n.By)
	case by:
		says = fmt.Sprintf("Run 'nestbox install --version %s' to bring the version that wrote it", n.By)
	case n.Newest:
		says = "Run 'nestbox update' to bring the newest nestbox"
	}
	if n.Kept && by && !n.Platform && releases.ValidVersion(n.Running) {
		says += fmt.Sprintf("; 'nestbox install --version %s' after that goes back to this one, with the data as it was saved before the update", n.Running)
	}
	if n.Database == "" {
		return says + "."
	}
	return says + fmt.Sprintf(". Or move %s away: nestbox then goes on with its newest copy of the database that it can read, or with an empty one.", n.Database)
}
