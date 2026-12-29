package status

// Placement is where a status field shows in the default text.
type Placement string

// The places a field can have in the default text; everything else is the
// full status only.
const (
	PlaceHostLine   Placement = "host line"
	PlaceFolderLine Placement = "folder line"
	PlaceMark       Placement = "mark"
	PlaceHostMark   Placement = "host line mark"
	PlaceEventLine  Placement = "event line"
	PlaceFullOnly   Placement = "full status only"
)

// placements gives every field of the document its place in the default
// text, by the field names of each section. A field with no entry here has no
// rule; a test fails on one a module writes.
var placements = map[string]map[string]Placement{
	"host": {
		"name": PlaceHostLine, "summary": PlaceHostLine, "nestbox_version": PlaceHostLine,
		"claude_code": PlaceHostLine, "claude_update": PlaceHostLine, "claude_missing": PlaceFullOnly, "logins": PlaceHostLine,
		"keeper":          PlaceHostLine,
		"unread_messages": PlaceHostMark, "long_claimed_messages": PlaceHostMark, "late_reports": PlaceHostMark,
		"schema": PlaceFullOnly, "observed_at": PlaceFullOnly, "entry_sender_only": PlaceFullOnly,
		"nestbox_update": PlaceFullOnly, "backup": PlaceFullOnly, "blocked": PlaceFullOnly,
		"usage_recording": PlaceFullOnly, "link": PlaceFullOnly, "start_at_boot": PlaceFullOnly,
		"system_service": PlaceFullOnly,
		"limits":         PlaceFullOnly, "claude_logs_outside": PlaceFullOnly,
		"extensions": PlaceFullOnly,
	},
	"folder": {
		"short": PlaceFolderLine, "state": PlaceFolderLine, "reason": PlaceFolderLine, "sessions": PlaceFolderLine,
		"version": PlaceMark, "limited": PlaceMark, "needs_restart": PlaceMark, "other_account": PlaceMark, "other_nestbox_version": PlaceMark, "pending_action": PlaceMark,
		"settings_rolled_back": PlaceMark, "served_elsewhere": PlaceMark,
		"expiry_blocked": PlaceEventLine, "hook_broken": PlaceEventLine, "new_computer": PlaceEventLine,
		"pending_version": PlaceFullOnly, "last_restart": PlaceFullOnly, "memory_mb": PlaceFullOnly,
		"logs_mb": PlaceFullOnly, "sandbox": PlaceFullOnly, "can_bypass_confirmation": PlaceFullOnly,
		"expires": PlaceFullOnly, "adding": PlaceFullOnly, "observed_at": PlaceFullOnly,
	},
}

// PlacementOf is the place of a field of the "host" or "folder" section,
// and whether it has a rule.
func PlacementOf(section, field string) (Placement, bool) {
	p, ok := placements[section][field]
	return p, ok
}
