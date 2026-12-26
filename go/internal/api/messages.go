package api

import (
	"fmt"
	"strings"
	"time"
)

// NoFolder is the refusal text for a folder name that is not on the list,
// the same in every command.
func NoFolder(name string) string {
	return fmt.Sprintf("No folder named %q; run 'nestbox status' to list folders.", name)
}

// Updating is what a command says that finds no warden while the host goes to
// another version of nestbox: the version, and the stage of the switch.
func Updating(to, stage string) string {
	return fmt.Sprintf("nestbox is updating to %s (%s)", to, stage)
}

// AskAgain is how long who was answered with a job to wait for (WaitingFor)
// leaves until the request is sent again.
const AskAgain = 2 * time.Second

// JobEnd names the end of a job that a request waits for, as in "Waiting for
// the backup to end."; job is the name of an answer's waiting_for.
func JobEnd(job string) string {
	switch job {
	case "login_renewal":
		return "the login renewal to end"
	case "usage_read":
		return "the usage reading to end"
	case "switch":
		return "the update on trial to end"
	}
	return "the " + strings.ReplaceAll(job, "_", " ") + " to end"
}

// NoChange is the refusal text for a change id that is not recorded.
func NoChange(id string) string {
	return fmt.Sprintf("No change %s; run 'nestbox changes --all' to list changes.", id)
}
