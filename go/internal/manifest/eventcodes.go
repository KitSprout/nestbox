package manifest

import (
	"slices"
	"strings"
)

// eventCode is what the contract says of one of nestbox's event codes.
type eventCode struct {
	// records says that it only records what happened: it never opens, so
	// there is nothing to subscribe to. end is the code whose end says the
	// same, "" where none does.
	records bool
	end     string
	// gone says that nestbox no longer raises it. It is still taken.
	gone bool
}

// eventCodes are the codes an extension can name since interface 2. They are
// part of the contract: a code is only added here, and one that nestbox stops
// raising stays, marked as gone. A test holds them against the codes that the
// program declares.
var eventCodes = map[string]eventCode{
	"account_changed":             {},
	"backup_destination_unusable": {},
	"backup_retention_failed":     {},
	"blocked_access_refused":      {records: true},
	"blocked_cap_reached":         {records: true},
	"boot_file_changed":           {},
	"change_apply_stalled":        {},
	"change_refused":              {records: true},
	"claude_capability_lost":      {records: true},
	"claude_check_failed":         {},
	"claude_repaired":             {records: true},
	"claude_unavailable":          {},
	"config_invalid":              {},
	"disk_low":                    {},
	"extension_name_clash":        {},
	"first_enable_done":           {records: true},
	"folder_down":                 {},
	"folder_expired":              {records: true},
	"folder_missing":              {},
	"folder_needs_action":         {},
	"folder_new_computer":         {},
	"folder_recovered":            {records: true, end: "folder_down"},
	"hook_broken":                 {},
	"hook_recovered":              {records: true, end: "hook_broken"},
	"inbox_full":                  {},
	"keeper_unresponsive":         {},
	"keeper_update_delayed":       {},
	"log_cap_reached":             {records: true},
	"login_expiring":              {},
	"login_invalid":               {},
	"memory_low":                  {},
	"message_rejected":            {records: true},
	"nestbox_check_failed":        {},
	"nestbox_damaged":             {},
	"nestbox_rolled_back":         {records: true},
	"nestbox_update_refused":      {records: true},
	"nestbox_update_waiting":      {},
	"rules_disabled":              {},
	"service_settings_restored":   {records: true},
	"session_open_failed":         {},
	"settings_rolled_back":        {records: true},
	"state_restored":              {},
	"trust_revoke_failed":         {},
	"unconfirmed_change_detected": {},
	"usage_read_spent":            {},
	"version_rolled_back":         {records: true},
	"version_switch_delayed":      {},
	"warden_file_refused":         {},
}

// EventCodes are the codes an extension can subscribe to, in order.
func EventCodes() []string {
	var out []string
	for name, c := range eventCodes {
		if !c.records {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// EventCode says what the contract has of a code: whether it only records
// what happened, and whether nestbox no longer raises it; known is false for
// one that is not part of it.
func EventCode(name string) (records, gone, known bool) {
	c, known := eventCodes[name]
	return c.records, c.gone, known
}

// codes reads the codes of an entry of messages.subscribe that takes events.
func (p *parser) codes(names []string, at string, m *Manifest) {
	for _, name := range names {
		c, known := eventCodes[name]
		switch {
		case !known:
			p.unknown("the event code %q of %s", name, at)
		case c.records && c.end != "":
			p.bad("%s: %s only records what happened and is not taken; the end of %s says the same: code %s with state %s",
				at, name, c.end, c.end, StateClosed)
		case c.records:
			p.bad("%s: %s only records what happened and is not taken; the codes that are: %s", at, name, strings.Join(EventCodes(), ", "))
		case c.gone:
			m.Notes = append(m.Notes, at+": "+name+" no longer comes; nestbox does not raise it any more")
		}
	}
}
