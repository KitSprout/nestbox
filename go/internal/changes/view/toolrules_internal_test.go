package view

import "testing"

func TestARuleNamesAToolByItsNameOrByAPattern(t *testing.T) {
	tools := []string{"inbox_send", "inbox_reply", "events_ack", "status_show"}
	for name, want := range map[string]bool{
		"inbox_send": true, "*": true, "inbox_*": true, "*_ack": true, "e*": true, "st*show": true,
		"ext_notes_add": true, "ext_*": true, "ex*": true, // an extension's
		"send": false, "inbox": false, "inbox_sen": false, "send*": false, "inbox.send": false, "": false,
	} {
		if got := namesATool(name, tools); got != want {
			t.Errorf("%q: %v", name, got)
		}
	}
}
