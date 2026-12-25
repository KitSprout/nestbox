package status

import "time"

// jsonForm is the documented form of nestbox status --json: the fields other
// programs may rely on. The document is made from what each module writes
// and holds more; a test compares it with this form.
type jsonForm struct {
	Host    hostForm     `json:"host" doc:"the host"`
	Folders []folderForm `json:"folders" doc:"the entry first, then each listed folder"`
	Events  []EventItem  `json:"events" doc:"the open events, as in nestbox events"`
}

type hostForm struct {
	Name       string      `json:"name" doc:"this host's name"`
	Summary    string      `json:"summary" doc:"the host's own state: online when nestbox runs and the entry is online, else the entry's state"`
	Version    string      `json:"nestbox_version" doc:"the nestbox version that runs"`
	ObservedAt time.Time   `json:"observed_at" doc:"when this was read"`
	ClaudeCode claudeForm  `json:"claude_code" doc:"the Claude Code in use"`
	Keeper     keeperForm  `json:"keeper" doc:"the process that keeps the services running"`
	Logins     []loginForm `json:"logins" doc:"the logins in use, as in nestbox login"`
	Unread     unreadForm  `json:"unread_messages" doc:"messages left lying in the inbox"`
}

type claudeForm struct {
	State   string `json:"state" doc:"ok when it can be used"`
	Reason  string `json:"reason" doc:"why it cannot; empty when it can"`
	Version string `json:"version" doc:"its version"`
}

type keeperForm struct {
	State string     `json:"state" doc:"running when it answers"`
	Since *time.Time `json:"since" doc:"since when; null until it has answered"`
}

type loginForm struct {
	State string `json:"state" doc:"valid, invalid or unknown"`
}

type unreadForm struct {
	Count int `json:"count" doc:"how many messages have been unread for longer than inbox.unread_warn_after"`
}

type folderForm struct {
	Short          string        `json:"short" doc:"the folder's short name"`
	State          string        `json:"state" doc:"online, starting, down, disabled, missing, needs_action or unknown"`
	Reason         *string       `json:"reason" doc:"why, as a code such as unreachable or login_invalid, or as exit 1"`
	Version        *string       `json:"version" doc:"the Claude Code version its service runs"`
	PendingVersion *string       `json:"pending_version" doc:"the version it goes to once it is idle"`
	NeedsRestart   bool          `json:"needs_restart" doc:"whether a change waits for its restart"`
	OtherNestbox   string        `json:"other_nestbox_version" doc:"another nestbox version its service still runs; empty when it runs this one"`
	LastRestart    *restartForm  `json:"last_restart" doc:"its last restart"`
	Expires        *expiryForm   `json:"expires" doc:"its expiry"`
	MemoryMB       *int          `json:"memory_mb" doc:"the memory its processes use"`
	LogsMB         *int          `json:"logs_mb" doc:"the size of its logs"`
	Sessions       []statusEntry `json:"sessions" doc:"its active sessions"`
	ObservedAt     time.Time     `json:"observed_at" doc:"when this was read"`
}

type restartForm struct {
	At     time.Time `json:"at" doc:"when"`
	Reason string    `json:"reason" doc:"why, as a code such as requested or exited"`
}

type expiryForm struct {
	At     time.Time `json:"at" doc:"when"`
	Action string    `json:"action" doc:"what happens then: disable or remove"`
}

type statusEntry struct {
	ID           string     `json:"id" doc:"the session's id"`
	Address      string     `json:"address" doc:"its address"`
	Title        *string    `json:"title" doc:"its title"`
	Activity     string     `json:"activity" doc:"as in nestbox sessions"`
	LastSignalAt *time.Time `json:"last_signal_at" doc:"when it last told of itself"`
}
