package ccsettings

import "encoding/json"

// inboundKey is Claude Code's setting of what a session does with a message
// another session sends into it.
const inboundKey = "crossSessionInbound"

// inboundRank orders the values of crossSessionInbound by strictness; one
// Claude Code does not know holds every message.
func inboundRank(v json.RawMessage) int {
	var s string
	_ = json.Unmarshal(v, &s)
	switch s {
	case "accept":
		return 1
	case "refuse":
		return 3
	}
	return 2
}

// inboundOf is the crossSessionInbound in effect among the values the levels
// set, highest level first: the first of managed, the service file and the
// user settings, unless a file of the folder is stricter. A folder's value
// that is not stricter has no effect and is given as ignored.
func inboundOf(set []Setting) (s Setting, ignored *IgnoredMode, ok bool) {
	rank := 1 // without a value nothing is stricter than accept
	for _, c := range set {
		if c.File.Scope != Local && c.File.Scope != Shared {
			s, ok, rank = c, true, inboundRank(c.Value)
			break
		}
	}
	for _, c := range set {
		if c.File.Scope != Local && c.File.Scope != Shared {
			continue
		}
		if inboundRank(c.Value) > rank {
			s, ok, rank = c, true, inboundRank(c.Value)
		} else if ignored == nil {
			var v string
			_ = json.Unmarshal(c.Value, &v)
			ignored = &IgnoredMode{Value: v, File: c.File}
		}
	}
	return s, ignored, ok
}
