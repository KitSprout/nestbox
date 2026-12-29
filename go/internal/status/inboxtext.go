package status

import (
	"fmt"
	"strings"
)

// inboxWords is the inbox in the full text: "3 unread (git 3), 2 unclaimed (needs
// session 1, put off 1); 1 failed".
func inboxWords(m map[string]any, address func(string) string) string {
	each := func(name string, word func(string) string) string {
		var out []string
		of := obj(m[name])
		for _, k := range orderedKeys(of, nil) {
			out = append(out, fmt.Sprintf("%s %d", word(k), count(of[k])))
		}
		return strings.Join(out, ", ")
	}
	var out []string
	if n := count(m["unread"]); n > 0 {
		s := fmt.Sprintf("%d unread (%s)", n, each("unread_per_target", address))
		if u := count(m["unclaimed"]); u > 0 {
			s += fmt.Sprintf(", %d unclaimed (%s)", u, each("unclaimed_by_reason", func(k string) string { return strings.ReplaceAll(k, "_", " ") }))
		}
		out = append(out, s)
	}
	if n := count(m["failed"]); n > 0 {
		out = append(out, fmt.Sprintf("%d failed", n))
	}
	opened := obj(m["new_sessions"])
	if n := count(opened["working"]); n > 0 {
		out = append(out, fmt.Sprintf("%d new %s at work", n, plural(n, "session", "sessions")))
	}
	if n := count(opened["waiting"]); n > 0 {
		out = append(out, fmt.Sprintf("%d %s for a new session", n, plural(n, "message waits", "messages wait")))
	}
	if n := count(m["items_without_session"]); n > 0 {
		out = append(out, fmt.Sprintf("%d delivery %s another session", n, plural(n, "item needs", "items need")))
	}
	return strings.Join(out, "; ")
}
