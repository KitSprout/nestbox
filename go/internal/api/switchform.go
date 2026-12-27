package api

// SwitchForm is how an answer names nestbox's own switch to another version;
// nestbox version and nestbox update both hold it.
type SwitchForm struct {
	SwitchingTo     string `json:"switching_to" doc:"the version a switch under way goes to; empty when there is none"`
	SwitchingDoneAt string `json:"switching_done_at" doc:"when that switch should end; empty when that is not known, as while it waits for idle folders" is:"time or empty"`
}
