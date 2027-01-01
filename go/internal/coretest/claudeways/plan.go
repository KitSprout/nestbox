// Package claudeways gives the inbox's tests the way into Claude Code's sessions, which the
// inbox itself does not know.
package claudeways

import (
	"time"

	"nestbox/internal/claudeway/ways"
	"nestbox/internal/core/reach"
)

// Session is what the way knows of a session, Ability of a version.
type (
	Session = ways.Session
	Ability = ways.Ability
)

// Can is how a session can be reached that takes everything, with its hook gone for long,
// but for what change makes of it.
func Can(change func(*Session)) func(reach.Ask) reach.Answer {
	s := Session{Takes: true, Socket: "/s", Waits: ways.Waits{Wake: 30 * time.Second, PassOver: 24 * time.Hour, Retry: time.Minute, Socket: 3 * time.Second}}
	if change != nil {
		change(&s)
	}
	return s.Can
}
