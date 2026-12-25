package status

import (
	"encoding/json"
	"reflect"
	"strings"
	"time"
)

// jsonForm is the documented form of nestbox status --json. The document is
// made from what each module writes and holds more, which --verbose adds; a
// test compares it with this form.
type jsonForm struct {
	ObservedAt     time.Time    `json:"observed_at" doc:"when this was read"`
	Zone           string       `json:"zone" doc:"the host's offset from UTC, as +08:00"`
	Summary        string       `json:"summary" doc:"the host's own state: online when nestbox runs and the entry is online, else the entry's state"`
	Version        string       `json:"nestbox_version" doc:"the nestbox version that runs"`
	ClaudeCode     claudeForm   `json:"claude_code" doc:"the Claude Code in use"`
	Keeper         keeperForm   `json:"keeper" doc:"the process that keeps the services running"`
	Logins         []loginForm  `json:"logins" doc:"the logins in use, as in nestbox login"`
	Unread         *unreadForm  `json:"unread_messages" doc:"messages left lying in the inbox"`
	LongClaimed    *int         `json:"long_claimed_messages" doc:"how many messages have been claimed for longer than inbox.claim_warn_after"`
	LateReports    *int         `json:"late_reports" doc:"how many extensions did not get their report in time"`
	LateExtensions []string     `json:"late_report_extensions" doc:"their names"`
	PendingChanges *int         `json:"pending_changes" doc:"how many changes wait for your answer"`
	NotRead        []string     `json:"not_read" doc:"the names of the fields of this object that could not be read"`
	Folders        []folderForm `json:"folders" doc:"the entry first, then each listed folder"`
	Events         *[]EventItem `json:"events" doc:"the open events, as in nestbox events; null when they could not be read"`
	Limits         []limit      `json:"limits" doc:"the marked limits that hold on this host"`
	// Sources has a key for each value, by the names of this form.
	Sources map[string]Source `json:"sources" doc:"where each value was read from (source) and when (read_at), by its name: summary, or folders.<name>.state for a folder's"`
}

type claudeForm struct {
	State   string `json:"state" doc:"ok when it can be used, unavailable or repairing"`
	Reason  string `json:"reason" doc:"why it cannot; null when it can" is:"text or null"`
	Version string `json:"version" doc:"its version; null when there is none" is:"text or null"`
	Pending string `json:"pending_version" doc:"the version being brought in; null when there is none" is:"text or null"`
	Rollout string `json:"rollout" doc:"how far that is: canary (one folder first), rollout (every folder) or rollback; null when there is none" is:"text or null"`
}

type keeperForm struct {
	State string     `json:"state" doc:"running when it answers"`
	Since *time.Time `json:"since" doc:"since when; null until it has answered"`
}

type loginForm struct {
	State   string `json:"state" doc:"valid, invalid or unknown"`
	Expires struct {
		Earlier string `json:"earlier" doc:"the earliest time" is:"time" unread:"unknown"`
		Later   string `json:"later" doc:"the latest time" is:"time" unread:"unknown"`
	} `json:"expires" doc:"the span in which it ends"`
	AccountChanged bool       `json:"account_changed" doc:"whether the account is another one than before"`
	Source         string     `json:"source" doc:"what told it"`
	ReadAt         *time.Time `json:"observed_at" as:"read_at" doc:"when it was read"`
}

type unreadForm struct {
	Count     int            `json:"count" doc:"how many messages have been unread for longer than inbox.unread_warn_after"`
	PerTarget map[string]int `json:"per_target" doc:"how many of them are for each address"`
}

type folderForm struct {
	Short              string        `json:"short" as:"folder" doc:"the folder's short name"`
	State              string        `json:"state" doc:"online, starting, down, disabled, missing, needs_action or unknown"`
	Reason             *string       `json:"reason" doc:"why, as a code such as unreachable or login_invalid, or as exit 1"`
	Limited            bool          `json:"limited" doc:"whether it was judged online by its process and a probe alone, nothing else being readable"`
	Version            *string       `json:"version" as:"claude_version" doc:"the Claude Code version its service runs"`
	PendingVersion     *string       `json:"pending_version" doc:"the version it goes to once it is idle"`
	OtherNestbox       string        `json:"other_nestbox_version" doc:"another nestbox version its service still runs; null when it runs this one" is:"text or null"`
	NeedsRestart       bool          `json:"needs_restart" doc:"whether a change waits for its restart"`
	PendingAction      *waitForm     `json:"pending_action" doc:"what waits until the folder is idle"`
	SettingsRolledBack bool          `json:"settings_rolled_back" doc:"whether its service went back to the start options before, the new ones having failed"`
	LastRestart        *restartForm  `json:"last_restart" doc:"its last restart"`
	Expires            *expiryForm   `json:"expires" doc:"its expiry"`
	MemoryMB           *int          `json:"memory_mb" doc:"the memory its processes use"`
	LogsMB             *int          `json:"logs_mb" doc:"the size of its logs"`
	Sessions           []statusEntry `json:"sessions" doc:"its active sessions"`
	NotRead            []string      `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

type waitForm struct {
	Action     string    `json:"action" doc:"restart, apply (a change of its start options) or another"`
	Reason     string    `json:"reason" doc:"why, as a code" is:"text or null"`
	WaitingFor string    `json:"waiting_for" doc:"idle, or hold while something keeps the service stopped"`
	Since      time.Time `json:"since" doc:"since when it waits"`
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
	Activity     string     `json:"activity" doc:"as in nestbox sessions" words:"turn=working"`
	LastSignalAt *time.Time `json:"last_signal_at" doc:"when it last told of itself"`
}

// verboseFields are the documented fields that come only with --verbose.
var verboseFields = []string{"logins.source", "logins.read_at", "unread_messages.per_target", "late_report_extensions",
	"events.brief", "limits", "sources"}

// words are the fields of the host and of a folder that are a name or a state,
// for which unknown is a word like another; anywhere else in the document it
// says that a value could not be read.
var words = map[string]bool{"name": true, "short": true, "summary": true, "state": true, "reason": true}

// answer makes of the status document the value the form describes: the
// host's values beside the folders and the events, what could not be read
// null and named, and the values' sources under the names of the form.
func answer(reply json.RawMessage, verbose bool) (any, error) {
	var r StatusReply
	if err := json.Unmarshal(reply, &r); err != nil {
		return nil, err
	}
	host, folder := map[string]bool(nil), map[string]bool(nil)
	if !verbose { // what the form does not have is not there to name
		host, folder = membersOf(jsonForm{}), membersOf(folderForm{})
	}
	out, notRead := known(r.Host, host)
	out["host"] = out["name"]
	delete(out, "name")
	delete(out, "schema")
	out["zone"] = r.Zone
	if cc, up := obj(out["claude_code"]), obj(out["claude_update"]); cc != nil && up != nil {
		cc["pending_version"], cc["rollout"] = up["waiting"], up["rollout"]
	}
	if late := obj(out["late_reports"]); late != nil {
		out["late_reports"], out["late_report_extensions"] = late["count"], late["extensions"]
	}
	if out["pending_changes"] = r.Changes; r.Changes == nil {
		notRead = append(notRead, "pending_changes")
	}
	folders := make([]map[string]any, len(r.Folders))
	for i, f := range r.Folders {
		m, unread := known(f, folder)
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
		out["events"] = r.Events
	}
	out["not_read"] = notRead
	sources := make(map[string]Source, len(r.Sources))
	for k, v := range r.Sources {
		sources[sourceName(k)] = v
	}
	out["sources"] = sources
	return out, nil
}

// membersOf are the members of a struct type's JSON.
func membersOf(form any) map[string]bool {
	out := map[string]bool{}
	for i, t := 0, reflect.TypeOf(form); i < t.NumField(); i++ {
		out[t.Field(i).Tag.Get("json")] = true
	}
	return out
}

// known is a section of the document with null for each value that could not
// be read, and the names of those: of the ones in only, or of all when it is
// nil. An empty text is null too.
func known(section map[string]any, only map[string]bool) (map[string]any, []string) {
	out, unread := map[string]any{}, []string{}
	for _, k := range orderedKeys(section, nil) {
		v := section[k]
		if v == Unknown && !words[k] {
			v = nil
			if only == nil || only[k] {
				unread = append(unread, k)
			}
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
		if field == "name" {
			return "host"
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
