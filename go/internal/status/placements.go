package status

import "strings"

// Placement is where a status field shows in the default text.
type Placement string

// The places a field can have in the default text; everything else is the
// full status only, or the JSON alone.
const (
	PlaceHostLine    Placement = "host line"
	PlaceHostMark    Placement = "host line mark"
	PlaceFolderLine  Placement = "folder line"
	PlaceMark        Placement = "mark"
	PlaceChangesLine Placement = "changes line"
	PlaceEventLine   Placement = "event line"
	PlaceFullOnly    Placement = "full status only"
	PlaceJSONOnly    Placement = "JSON only"
)

// placements gives every field of the document its place in the default text: the host's
// by their names, a member of an object of one module by its path, and a folder's. A field
// with no entry here has no rule; a test fails on one a module writes, and on an entry
// that the form of the answer does not have.
var placements = map[string]map[string]Placement{
	"host": {
		"host": PlaceHostLine, "summary": PlaceHostLine, "zone": PlaceHostLine, "logins": PlaceHostLine,
		"nestbox.version": PlaceHostLine, "claude_code.version": PlaceHostLine, "claude_code.state": PlaceHostLine, "claude_code.switch": PlaceHostLine,
		"keeper.state":    PlaceHostLine,
		"inbox.unclaimed": PlaceHostMark, "inbox.failed": PlaceHostMark, "extensions.late_reports": PlaceHostMark, "extensions.problem": PlaceHostMark,
		"folders": PlaceFolderLine, "changes.pending": PlaceChangesLine, "events": PlaceEventLine,

		"observed_at": PlaceFullOnly, "not_read": PlaceFullOnly, "limits": PlaceFullOnly, "keeper.since": PlaceFullOnly,
		"nestbox.switch": PlaceFullOnly, "nestbox.outcome": PlaceFullOnly, "nestbox.reason": PlaceFullOnly, "nestbox.detail": PlaceFullOnly,
		"nestbox.available": PlaceFullOnly, "nestbox.mode": PlaceFullOnly, "nestbox.last_check_at": PlaceFullOnly, "nestbox.last_try": PlaceFullOnly, "nestbox.check_failed_since": PlaceFullOnly,
		"nestbox.last_switch": PlaceFullOnly, "nestbox.updated_by": PlaceFullOnly, "nestbox.folders_on_other_version": PlaceFullOnly,
		"claude_code.outcome": PlaceFullOnly, "claude_code.reason": PlaceFullOnly, "claude_code.detail": PlaceFullOnly, "claude_code.available": PlaceFullOnly,
		"claude_code.mode": PlaceFullOnly, "claude_code.last_check_at": PlaceFullOnly, "claude_code.last_try": PlaceFullOnly, "claude_code.check_failed_since": PlaceFullOnly,
		"claude_code.last_switch": PlaceFullOnly, "claude_code.channel": PlaceFullOnly, "claude_code.missing": PlaceFullOnly,
		"inbox.unread": PlaceFullOnly, "inbox.unclaimed_by_reason": PlaceFullOnly, "inbox.unread_per_target": PlaceFullOnly, "inbox.items_without_session": PlaceFullOnly,
		"inbox.new_sessions": PlaceFullOnly, "inbox.entry_sender_only": PlaceFullOnly, "inbox.blocked": PlaceFullOnly,
		"extensions.services": PlaceFullOnly, "usage.recording": PlaceFullOnly, "backup.destination": PlaceFullOnly,
		"install.link": PlaceFullOnly, "install.start_at_boot": PlaceFullOnly, "install.system_service": PlaceFullOnly,
		"resources.claude_logs_outside": PlaceFullOnly,

		"schema": PlaceJSONOnly, "sources": PlaceJSONOnly,
	},
	"folder": {
		"folder": PlaceFolderLine, "state": PlaceFolderLine, "reason": PlaceFolderLine, "sessions": PlaceFolderLine,
		"claude_version": PlaceMark, "limited": PlaceMark, "needs_restart": PlaceMark, "other_account": PlaceMark, "other_nestbox_version": PlaceMark, "pending_action": PlaceMark,
		"settings_rolled_back": PlaceMark, "served_elsewhere": PlaceMark,
		"expiry_blocked": PlaceEventLine, "hook_broken": PlaceEventLine, "new_computer": PlaceEventLine,
		"pending_version": PlaceFullOnly, "last_restart": PlaceFullOnly, "memory_mb": PlaceFullOnly,
		"logs_mb": PlaceFullOnly, "sandbox": PlaceFullOnly, "can_bypass_confirmation": PlaceFullOnly,
		"expires": PlaceFullOnly, "adding": PlaceFullOnly, "not_read": PlaceFullOnly,
	},
}

// PlacementOf is the place of a field of the "host" or "folder" section, a member of an
// object by its path, and whether it has a rule.
func PlacementOf(section, field string) (Placement, bool) {
	p, ok := placements[section][field]
	return p, ok
}

// isObject says whether the field of the host is an object of which the members have the
// places.
func isObject(field string) bool {
	for path := range placements["host"] {
		if strings.HasPrefix(path, field+".") {
			return true
		}
	}
	return false
}

// Unplaced are the fields of a whole answer, read from its JSON, that have no place: a
// member of an object by its path, one of a folder behind "folders.".
func Unplaced(answer map[string]any) (out []string) {
	look := func(section, before, field string) {
		if _, ok := PlacementOf(section, field); !ok {
			out = append(out, before+field)
		}
	}
	for _, field := range orderedKeys(answer, nil) {
		m := obj(answer[field])
		if m == nil || field == "sources" {
			look("host", "", field)
			continue
		}
		for _, member := range orderedKeys(m, nil) {
			if member != "not_read" {
				look("host", "", field+"."+member)
			}
		}
	}
	for _, f := range list(answer["folders"]) {
		for _, field := range orderedKeys(obj(f), nil) {
			look("folder", "folders.", field)
		}
	}
	return out
}
