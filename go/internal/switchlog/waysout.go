package switchlog

import "fmt"

// WaysOut says what can be done where a program of the version running meets a database
// that the later version by wrote, "" where that is not known by a release's number, or
// the build of somebody's own. kept: a saved copy of the data from before is there, which
// running reads. database is "" where it does not help to move that away. Nestbox takes none of these ways by itself.
func WaysOut(by, running, database string, kept bool) string {
	says := "Install a newer nestbox"
	if by != "" {
		says = fmt.Sprintf("Run 'nestbox install --version %s' to bring the version that wrote it", by)
	}
	if kept && by != "" {
		says += fmt.Sprintf("; 'nestbox install --version %s' after that goes back to this one, with the data as it was saved before the update", running)
	}
	if database == "" {
		return says + "."
	}
	return says + fmt.Sprintf(". Or move %s away: nestbox then goes on with its newest copy of the database that it can read, or with an empty one.", database)
}
