package api

import "strings"

// SwitchForm is how an answer names nestbox's own switch to another version;
// nestbox version and nestbox update both hold it.
type SwitchForm struct {
	SwitchingTo     string `json:"switching_to" doc:"the version a switch under way goes to, if there is one" is:"text or empty"`
	SwitchingDoneAt string `json:"switching_done_at" doc:"when that switch should end, where that is known: not while it waits for idle folders or while the stored data is converted" is:"time or empty"`
	// OtherVersionIn is never nil in an answer of the warden's.
	OtherVersionIn []string `json:"other_version_in" doc:"the folders whose service still runs another nestbox version than the one running; empty when none does"`
}

// OtherVersionWords say in which folders another nestbox version still runs.
func OtherVersionWords(folders []string) string {
	return "another version still runs in " + strings.Join(folders, ", ")
}
