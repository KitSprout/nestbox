package status

import (
	"fmt"
	"strings"
)

// inboxWords is the inbox in the full text: "3 unread, 2 of them unclaimed (needs
// session 1, put off 1); 1 failed; for studio/git 3".
func inboxWords(m map[string]any) string {
	each := func(name string) string {
		var out []string
		of := obj(m[name])
		for _, k := range orderedKeys(of, nil) {
			out = append(out, fmt.Sprintf("%s %d", strings.ReplaceAll(k, "_", " "), count(of[k])))
		}
		return strings.Join(out, ", ")
	}
	var out []string
	if n := count(m["unread"]); n > 0 {
		s := fmt.Sprintf("%d unread", n)
		if u := count(m["unclaimed"]); u > 0 {
			s += fmt.Sprintf(", %d unclaimed (%s)", u, each("unclaimed_by_reason"))
		}
		out = append(out, s, "for "+each("unread_per_target"))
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
		out = append(out, fmt.Sprintf("%d delivery %s no session", n, plural(n, "item names", "items name")))
	}
	return strings.Join(out, "; ")
}
