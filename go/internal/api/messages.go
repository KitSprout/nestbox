package api

import "fmt"

// NoFolder is the refusal text for a folder name that is not on the list,
// the same in every command.
func NoFolder(name string) string {
	return fmt.Sprintf("No folder named %q; run 'nestbox status' to list folders.", name)
}

// NoChange is the refusal text for a change id that is not recorded.
func NoChange(id string) string {
	return fmt.Sprintf("No change %s; run 'nestbox changes --all' to list changes.", id)
}
