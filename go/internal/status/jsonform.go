package status

import (
	"encoding/json"
	"maps"
	"time"

	"nestbox/internal/api"
)

// jsonForm is the documented form of nestbox status --json: the host's own fields, and an
// object for each module that gives some. A field that a module gives and that is not
// here comes with --verbose alone; tests compare what is given with this form and with the
// places in the short text (placements).
type jsonForm struct {
	ObservedAt time.Time            `json:"observed_at" doc:"when this was read"`
	Zone       string               `json:"zone" doc:"the host's offset from UTC, as +08:00"`
	Summary    string               `json:"summary" doc:"the host's own state: online when nestbox runs and the entry is online, else the entry's state" unsure:"unknown"`
	Nestbox    *api.NestboxVersions `json:"nestbox" doc:"the nestbox that runs, as in nestbox version"`
	ClaudeCode *api.ClaudeVersions  `json:"claude_code" doc:"the Claude Code in use, as in nestbox version"`
	Keeper     keeperForm           `json:"keeper" doc:"the process that keeps the services running"`
	Logins     []loginForm          `json:"logins" doc:"the logins in use"`
	Inbox      inboxForm            `json:"inbox" doc:"the messages that wait in the inbox"`
	Extensions extensionsForm       `json:"extensions" doc:"the installed extensions"`
	Changes    changesForm          `json:"changes" doc:"the changes made through nestbox"`
	Folders    []folderForm         `json:"folders" doc:"the entry first, then each listed folder"`
	Events     *[]statusEvent       `json:"events" doc:"the open events; null when they could not be read"`
	NotRead    []string             `json:"not_read" doc:"the names of the fields of this object that could not be read"`
	Usage      usageForm            `json:"usage" doc:"the readings of the usage"`
	Backup     backupForm           `json:"backup" doc:"the backups"`
	Install    installForm          `json:"install" doc:"how nestbox is installed on this host"`
	Resources  resourcesForm        `json:"resources" doc:"what is measured of this host"`
	Limits     []limit              `json:"limits" doc:"the marked limits that hold on this host"`
	Sources    map[string]Source    `json:"sources" doc:"where each value was read from (source) and when (read_at), by its path: summary, inbox, folders.<name>.state for a folder's, or extensions.services.<name>.state for a service's; a member of an object that was read apart from the rest has its own, as inbox.blocked"`
}

type keeperForm struct {
	State string     `json:"state" doc:"running when it answers" unsure:"unknown"`
	Since *time.Time `json:"since" doc:"since when; null until it has answered"`
}

type loginForm struct {
	State   string `json:"state" doc:"valid, invalid or unknown" unsure:"unknown"`
	Expires struct {
		Earlier string `json:"earlier" doc:"the earliest time" is:"time or empty" unread:"unknown"`
		Later   string `json:"later" doc:"the latest time" is:"time or empty" unread:"unknown"`
	} `json:"expires" doc:"the span in which it ends"`
	Login          string  `json:"login" doc:"its name: default for the one that all services share"`
	Account        *string `json:"account" doc:"the id of its account, as in nestbox login; null when logged out or not read yet"`
	AccountChanged bool    `json:"account_changed" doc:"whether the account is another one than before"`
}

type inboxForm struct {
	Unclaimed  *int           `json:"unclaimed" doc:"how many messages nobody has, as nestbox inbox --unclaimed lists them"`
	Failed     *int           `json:"failed" doc:"how many could not be delivered"`
	Unread     *int           `json:"unread" doc:"how many are unread, the unclaimed ones included"`
	ByReason   map[string]int `json:"unclaimed_by_reason" is:"object of number or null" doc:"how many are unclaimed for each reason, as in nestbox inbox"`
	PerTarget  map[string]int `json:"unread_per_target" is:"object of number or null" doc:"how many of the unread are for each address"`
	NoSession  *int           `json:"items_without_session" doc:"how many items of the delivery lists name a session that is archived or gone, and bring nothing in until they name another"`
	New        *newForm       `json:"new_sessions" doc:"the sessions opened for messages"`
	SenderOnly *bool          `json:"entry_sender_only" doc:"whether the entry is given only the number of messages and their senders"`
	Blocked    *blockedForm   `json:"blocked" doc:"the kept content of refused messages, as nestbox blocked lists it"`
	NotRead    []string       `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

type newForm struct {
	Working int `json:"working" doc:"how many are in the turn of their messages"`
	Waiting int `json:"waiting" doc:"how many messages wait until one is opened for them"`
}

type blockedForm struct {
	Count    int        `json:"count" doc:"how many are kept"`
	Bytes    int        `json:"bytes" doc:"their size"`
	OldestAt *time.Time `json:"oldest_at" doc:"when the oldest was refused"`
	Caps     struct {
		EntryKB   any `json:"max_entry_kb" doc:"blocked.max_entry_kb, or off" is:"number or text"`
		TotalMB   any `json:"total_mb" doc:"blocked.total_mb, or off" is:"number or text"`
		Retention any `json:"retention" doc:"blocked.retention, or off" is:"text"`
	} `json:"caps" doc:"the limits in force"`
}

type changesForm struct {
	Pending *int     `json:"pending" doc:"how many wait for your answer"`
	NotRead []string `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

type usageForm struct {
	Recording struct {
		On           bool       `json:"on" doc:"whether the usage is read by itself, for its history"`
		Interval     string     `json:"interval" doc:"how often"`
		LastRecordAt *time.Time `json:"last_record_at" doc:"when it was last read so; null before the first time"`
		NotRead      []string   `json:"not_read" doc:"the names of the fields of this object that could not be read"`
	} `json:"recording" doc:"the usage history"`
	NotRead []string `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

type backupForm struct {
	Destination string   `json:"destination" doc:"the folder that backups go to; null when they are off" is:"text or null"`
	NotRead     []string `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

type installForm struct {
	Link struct {
		Path  string `json:"path" doc:"where the link of the nestbox command stands; null where there is to be none" is:"text or null"`
		State string `json:"state" doc:"ours (it leads to this nestbox), missing, taken (something else stands there), or none where there is to be none"`
	} `json:"link" doc:"the link by which a terminal finds the nestbox command"`
	StartAtBoot struct {
		State     string     `json:"state" doc:"what the last check of the files for the start with the host found: not_checked, ok, put_back, left or needs_install"`
		CheckedAt *time.Time `json:"checked_at" doc:"when that was; null before the first time"`
		When      *string    `json:"when" doc:"boot when nestbox starts with the host, none when nothing starts it; null when that is not known"`
		Todo      string     `json:"todo" doc:"the command that has it start with the host; null when there is nothing to do" is:"text or null"`
		By        string     `json:"by" doc:"who starts nestbox with the host, where that is not its own system service; null when it is" is:"text or null"`
	} `json:"start_at_boot" doc:"whether nestbox starts with the host"`
	SystemService *struct {
		Name       string `json:"name" doc:"its name"`
		Definition string `json:"definition" doc:"the file that defines it"`
	} `json:"system_service" doc:"the system service that runs nestbox; null where another starts it"`
	NotRead []string `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

type resourcesForm struct {
	// Outside has beside these the size from which the full text shows it.
	Outside *struct {
		Bytes int64  `json:"bytes" doc:"their size"`
		Path  string `json:"path" doc:"the folder they are in"`
	} `json:"claude_logs_outside" doc:"Claude Code's own files outside nestbox's data location; null before they were measured"`
	NotRead []string `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

type folderForm struct {
	Folder             string        `json:"folder" doc:"the folder's short name"`
	State              string        `json:"state" doc:"online, starting, down, disabled, missing, needs_action or unknown" unsure:"unknown"`
	Reason             *string       `json:"reason" doc:"why, as a code such as unreachable or login_invalid, or as exit 1"`
	Limited            *bool         `json:"limited" doc:"whether it was judged online by its process and a probe alone, nothing else being readable"`
	ClaudeVersion      *string       `json:"claude_version" doc:"the Claude Code version its service runs; null for a folder without a service"`
	PendingVersion     *string       `json:"pending_version" doc:"the version it goes to once it is idle"`
	OtherNestbox       string        `json:"other_nestbox_version" doc:"another nestbox version its service still runs; null when it runs this one" is:"text or null"`
	NeedsRestart       bool          `json:"needs_restart" doc:"whether a change waits for its restart"`
	OtherAccount       bool          `json:"other_account" doc:"whether its service was started under another account than the one in use, which it takes with a restart"`
	PendingAction      *waitForm     `json:"pending_action" doc:"what waits until the folder is idle"`
	SettingsRolledBack *bool         `json:"settings_rolled_back" doc:"whether its service went back to the start options before, the new ones having failed"`
	ServedElsewhere    *serverForm   `json:"served_elsewhere" doc:"a Remote Control server that nestbox did not start and that runs in the folder too"`
	LastRestart        *restartForm  `json:"last_restart" doc:"its last restart"`
	Expires            *expiryForm   `json:"expires" doc:"its expiry"`
	MemoryMB           *int          `json:"memory_mb" doc:"the memory its processes use"`
	LogsMB             *int          `json:"logs_mb" doc:"the size of its logs"`
	Sessions           []statusEntry `json:"sessions" doc:"its active sessions, but those of another account than the one in use"`
	Sandbox            *sandboxForm  `json:"sandbox" doc:"the sandbox of its sessions"`
	CanBypass          *bool         `json:"can_bypass_confirmation" doc:"whether commands in its sessions could change nestbox's files without your answer, since no sandbox keeps them from it"`
	ExpiryBlocked      *string       `json:"expiry_blocked" doc:"why what its expiry does could not be prepared; null when it could"`
	HookBroken         *bool         `json:"hook_broken" doc:"whether nestbox's hook program does not run in its sessions"`
	Adding             *addingForm   `json:"adding" doc:"how far its adding is; null once it was added"`
	NewComputer        *bool         `json:"new_computer" doc:"whether Claude Code registered it as another computer than before"`
	NotRead            []string      `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

type sandboxForm struct {
	InEffect bool   `json:"in_effect" doc:"whether one is in effect"`
	Source   string `json:"source" doc:"the settings file that says so; null when none does" is:"text or null"`
}

type addingForm struct {
	Step  string    `json:"step" doc:"what is being done"`
	Since time.Time `json:"since" doc:"since when"`
}

type waitForm struct {
	Action     string    `json:"action" doc:"restart, apply (a change of its start options) or another"`
	Reason     string    `json:"reason" doc:"why, as a code" is:"text or null"`
	WaitingFor string    `json:"waiting_for" doc:"idle, hold while something keeps the service stopped, or other_account_session while a session that is not listed, since it is of another account than the one in use, keeps the folder busy"`
	Since      time.Time `json:"since" doc:"since when it waits"`
}

type serverForm struct {
	By    string    `json:"by" doc:"who runs it: claude_service (Claude Code's own service) or hand"`
	PID   int       `json:"pid" doc:"its process"`
	Since time.Time `json:"since" doc:"since when it runs"`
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
	Activity     string     `json:"activity" doc:"as in nestbox sessions" unsure:"unknown"`
	LastSignalAt *time.Time `json:"last_signal_at" doc:"when it last told of itself"`
}

// verboseFields are the fields that come only with --verbose.
var verboseFields = []string{
	"nestbox.outcome", "nestbox.reason", "nestbox.detail", "nestbox.available", "nestbox.mode", "nestbox.last_check_at", "nestbox.check_failed_since", "nestbox.last_try",
	"nestbox.last_switch", "nestbox.updated_by", "nestbox.folders_on_other_version",
	"claude_code.outcome", "claude_code.reason", "claude_code.detail", "claude_code.available", "claude_code.mode", "claude_code.last_check_at",
	"claude_code.check_failed_since", "claude_code.last_try", "claude_code.last_switch", "claude_code.channel", "claude_code.missing",
	"keeper.since", "logins.login", "logins.account", "logins.account_changed",
	"inbox.unread", "inbox.unclaimed_by_reason", "inbox.unread_per_target", "inbox.items_without_session", "inbox.new_sessions", "inbox.entry_sender_only", "inbox.blocked",
	"extensions.services", "folders.sessions.id", "folders.sessions.title",
	"folders.sandbox", "folders.can_bypass_confirmation", "folders.expiry_blocked", "folders.hook_broken", "folders.adding", "folders.new_computer",
	"events.updated_at", "usage", "backup", "install", "resources", "limits", "sources"}

// looseObjects are the objects to which a module can give a member that the form does not
// have; --verbose shows it as it is.
var looseObjects = []string{"", "folders", "nestbox", "claude_code", "keeper", "logins", "inbox", "extensions", "changes", "usage", "backup", "install", "resources"}

// answer makes of the status document the value the form describes: the host's values
// beside the folders and the events, and where all were read.
func answer(reply json.RawMessage, _ bool) (any, error) {
	var r StatusReply
	if err := json.Unmarshal(reply, &r); err != nil {
		return nil, err
	}
	out := map[string]any{}
	maps.Copy(out, r.Host)
	out["folders"], out["sources"] = r.Folders, r.Sources
	if r.EventsUnread {
		out["events"], out["not_read"] = nil, append(notRead(r.Host), "events")
		return out, nil
	}
	forAnswer(r.Events)
	open := make([]statusEvent, len(r.Events))
	for i, e := range r.Events {
		open[i] = statusEvent{e.ID, e.Code, e.Folder, e.Brief, e.What, e.ToDo, e.Started, e.Updated}
	}
	out["events"] = open
	return out, nil
}
