package status

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// jsonForm is the documented form of nestbox status --json. The document is
// made from what each module writes and holds more, which --verbose adds; a
// test compares it with this form.
type jsonForm struct {
	ObservedAt     time.Time       `json:"observed_at" doc:"when this was read"`
	Zone           string          `json:"zone" doc:"the host's offset from UTC, as +08:00; null when the nestbox that runs does not give it" is:"text or null"`
	Summary        string          `json:"summary" doc:"the host's own state: online when nestbox runs and the entry is online, else the entry's state" unsure:"unknown"`
	Version        string          `json:"nestbox_version" doc:"the nestbox version that runs"`
	ClaudeCode     claudeForm      `json:"claude_code" doc:"the Claude Code in use"`
	Keeper         keeperForm      `json:"keeper" doc:"the process that keeps the services running"`
	Logins         []loginForm     `json:"logins" doc:"the logins in use, as in nestbox login"`
	Inbox          inboxForm       `json:"inbox" doc:"the messages that wait in the inbox"`
	LateReports    *int            `json:"late_reports" doc:"how many extensions did not get their report in time"`
	LateExtensions []string        `json:"late_report_extensions" doc:"their names"`
	Extensions     *extensionsForm `json:"extensions" doc:"the installed extensions; null when the nestbox that runs does not give it"`
	PendingChanges *int            `json:"pending_changes" doc:"how many changes wait for your answer"`
	NotRead        []string        `json:"not_read" doc:"the names of the fields of this object that could not be read"`
	Folders        []folderForm    `json:"folders" doc:"the entry first, then each listed folder"`
	Events         *[]statusEvent  `json:"events" doc:"the open events; null when they could not be read"`
	Limits         []limit         `json:"limits" doc:"the marked limits that hold on this host"`
	// Sources has a key for each value, by the names of this form.
	Sources map[string]Source `json:"sources" doc:"where each value was read from (source) and when (read_at), by its name: summary, or folders.<name>.state for a folder's"`
}

type claudeForm struct {
	State   string `json:"state" doc:"ok when it can be used, unavailable or repairing"`
	Reason  string `json:"reason" doc:"why it cannot; null when it can" is:"text or null"`
	Version string `json:"version" doc:"its version; null when there is none" is:"text or null"`
	Pending string `json:"pending_version" doc:"the version being brought in; null when there is none" is:"text or null"`
	Rollout string `json:"rollout" doc:"how far that is: canary (one folder first), rollout (every folder) or rollback; null when there is none" is:"text or null"`
	// Missing is null from a warden that does not give it.
	Missing []missingForm `json:"missing" doc:"what this version lacks of the things that nestbox uses; null when the nestbox that runs does not give it" is:"list or null"`
}

type missingForm struct {
	Capability string `json:"capability" doc:"its name, such as login_end"`
	What       string `json:"what" doc:"what is missed, in words"`
	Instead    string `json:"instead" doc:"what holds without it"`
}

type keeperForm struct {
	State string     `json:"state" doc:"running when it answers" unsure:"unknown"`
	Since *time.Time `json:"since" doc:"since when; null until it has answered"`
}

type loginForm struct {
	State   string `json:"state" doc:"valid, invalid or unknown" unsure:"unknown"`
	Expires struct {
		Earlier string `json:"earlier" doc:"the earliest time" is:"time" unread:"unknown"`
		Later   string `json:"later" doc:"the latest time" is:"time" unread:"unknown"`
	} `json:"expires" doc:"the span in which it ends"`
	AccountChanged bool       `json:"account_changed" doc:"whether the account is another one than before"`
	Source         string     `json:"source" doc:"what told it"`
	ReadAt         *time.Time `json:"observed_at" as:"read_at" doc:"when it was read"`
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

type folderForm struct {
	Short              string        `json:"short" as:"folder" doc:"the folder's short name"`
	State              string        `json:"state" doc:"online, starting, down, disabled, missing, needs_action or unknown" unsure:"unknown"`
	Reason             *string       `json:"reason" doc:"why, as a code such as unreachable or login_invalid, or as exit 1"`
	Limited            bool          `json:"limited" doc:"whether it was judged online by its process and a probe alone, nothing else being readable"`
	Version            *string       `json:"version" as:"claude_version" doc:"the Claude Code version its service runs"`
	PendingVersion     *string       `json:"pending_version" doc:"the version it goes to once it is idle"`
	OtherNestbox       string        `json:"other_nestbox_version" doc:"another nestbox version its service still runs; null when it runs this one" is:"text or null"`
	NeedsRestart       bool          `json:"needs_restart" doc:"whether a change waits for its restart"`
	OtherAccount       bool          `json:"other_account" doc:"whether its service was started under another account than the one in use, which it takes with a restart"`
	PendingAction      *waitForm     `json:"pending_action" doc:"what waits until the folder is idle"`
	SettingsRolledBack bool          `json:"settings_rolled_back" doc:"whether its service went back to the start options before, the new ones having failed"`
	ServedElsewhere    *serverForm   `json:"served_elsewhere" doc:"a Remote Control server that nestbox did not start and that runs in the folder too"`
	LastRestart        *restartForm  `json:"last_restart" doc:"its last restart"`
	Expires            *expiryForm   `json:"expires" doc:"its expiry"`
	MemoryMB           *int          `json:"memory_mb" doc:"the memory its processes use"`
	LogsMB             *int          `json:"logs_mb" doc:"the size of its logs"`
	Sessions           []statusEntry `json:"sessions" doc:"its active sessions, but those of another account than the one in use"`
	NotRead            []string      `json:"not_read" doc:"the names of the fields of this object that could not be read"`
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

// verboseFields are the documented fields that come only with --verbose.
var verboseFields = []string{"claude_code.missing", "logins.source", "logins.read_at", "inbox.unread", "inbox.unclaimed_by_reason", "inbox.unread_per_target", "inbox.items_without_session",
	"inbox.new_sessions", "inbox.entry_sender_only", "inbox.blocked", "late_report_extensions", "extensions",
	"events.updated_at", "limits", "sources"}

// words are the fields of the host and of a folder that are a name or a state,
// for which unknown is a word like another; anywhere else in the document it
// says that a value could not be read.
var words = map[string]bool{"name": true, "short": true, "summary": true, "state": true, "reason": true}

// answer makes of the status document the value the form describes: the
// host's values beside the folders and the events, what could not be read
// null and named, and the values' sources under the names of the form.
func answer(reply json.RawMessage, _ bool) (any, error) {
	var r StatusReply
	if err := json.Unmarshal(reply, &r); err != nil {
		return nil, err
	}
	out, notRead := known(r.Host)
	out["host"] = out["name"]
	delete(out, "name")
	delete(out, "schema")
	out["zone"] = r.Zone
	if cc, up := obj(out["claude_code"]), obj(out["claude_update"]); cc != nil && up != nil {
		cc["pending_version"], cc["rollout"] = up["waiting"], up["rollout"]
	}
	if cc := obj(out["claude_code"]); cc != nil {
		cc["missing"] = nil
		if l, ok := out["claude_missing"].([]any); ok {
			rows := make([]any, len(l))
			for i, x := range l {
				rows[i] = map[string]any{"capability": obj(x)["capability"], "what": obj(x)["what"], "instead": obj(x)["instead"]}
			}
			cc["missing"] = rows
		}
		delete(out, "claude_missing")
	}
	notRead = inInbox(out, notRead)
	if late := obj(out["late_reports"]); late != nil {
		out["late_reports"], out["late_report_extensions"] = late["count"], late["extensions"]
	}
	for _, field := range serviceFields(out) {
		rows := rowsOf(out[field])
		for i, x := range rows {
			row, unread := known(obj(x))
			if row["state"] == Unknown {
				unread = append(unread, "state")
			}
			row["not_read"] = unread
			rows[i] = row
		}
		out[field] = map[string]any{rowsField: rows}
	}
	if out["pending_changes"] = r.Changes; r.Changes == nil {
		notRead = append(notRead, "pending_changes")
	}
	folders := make([]map[string]any, len(r.Folders))
	for i, f := range r.Folders {
		m, unread := known(f)
		delete(m, "observed_at") // the host's
		for j, name := range unread {
			if name == "version" {
				unread[j] = "claude_version"
			}
		}
		m["not_read"] = unread
		folders[i] = m
	}
	out["folders"] = folders
	if r.EventsUnread {
		out["events"] = nil
		notRead = append(notRead, "events")
	} else {
		forAnswer(r.Events)
		open := make([]statusEvent, len(r.Events))
		for i, e := range r.Events {
			open[i] = statusEvent{e.ID, e.Code, e.Folder, e.Brief, e.What, e.ToDo, e.Started, e.Updated}
		}
		out["events"] = open
	}
	out["not_read"] = notRead
	sources := make(map[string]Source, len(r.Sources))
	for k, v := range r.Sources {
		sources[sourceName(k)] = v
	}
	out["sources"] = sources
	return out, nil
}

// inboxFields are what the inbox gives, ofInbox the fields of the document that the form
// has beside those.
var inboxFields = []string{"unclaimed", "failed", "unread", "unclaimed_by_reason", "unread_per_target", "items_without_session", "new_sessions"}

var ofInbox = []string{"entry_sender_only", "blocked"}

// inInbox puts them there, and names in it what could not be read, all of its own
// where the inbox could not be read or the nestbox that runs does not give it.
func inInbox(out map[string]any, notRead []string) []string {
	inbox, unread := obj(out["inbox"]), []string{}
	if inbox == nil {
		inbox = map[string]any{}
		for _, name := range inboxFields {
			inbox[name] = nil
			unread = append(unread, name)
		}
	}
	for _, name := range ofInbox {
		inbox[name] = out[name]
		if _, given := out[name]; !given || slices.Contains(notRead, name) {
			unread = append(unread, name)
		}
	}
	inbox["not_read"], out["inbox"] = unread, inbox
	return slices.DeleteFunc(notRead, func(name string) bool { return name == "inbox" || slices.Contains(ofInbox, name) })
}

// known is a section of the document with null for each value that could not
// be read, and the names of those. An empty text is null too.
func known(section map[string]any) (map[string]any, []string) {
	out, unread := map[string]any{}, []string{}
	for _, k := range orderedKeys(section, nil) {
		v := section[k]
		if v == Unknown && !words[k] {
			v = nil
			unread = append(unread, k)
		}
		out[k] = noEmpty(v)
	}
	return out, unread
}

// noEmpty is a value with null for each empty text in it.
func noEmpty(v any) any {
	switch x := v.(type) {
	case string:
		if x == "" {
			return nil
		}
	case map[string]any:
		for k, e := range x {
			x[k] = noEmpty(e)
		}
	case []any:
		for i, e := range x {
			x[i] = noEmpty(e)
		}
	}
	return v
}

// sourceName is the key of a value's source by the names of the form.
func sourceName(key string) string {
	if field, ok := strings.CutPrefix(key, "host."); ok {
		switch field {
		case "name":
			return "host"
		case "claude_missing":
			return "claude_code.missing"
		}
		if slices.Contains(ofInbox, field) {
			return "inbox." + field
		}
		return field
	}
	if folder, ok := strings.CutSuffix(key, ".short"); ok {
		return folder + ".folder"
	}
	if folder, ok := strings.CutSuffix(key, ".version"); ok {
		return folder + ".claude_version"
	}
	return key
}
