package services

import (
	"time"

	"nestbox/internal/claudetext"
)

// NotifyTexts is sent, with a Texts, by the module that judges whether a service is
// online, at each look at a running service: which texts of Claude Code its logs
// and its output held.
const NotifyTexts = "service_texts"

// Texts is the data of NotifyTexts.
type Texts struct {
	Version string // the Claude Code version that the service runs
	// Seen are the texts of this run, each with when it was last seen.
	Seen claudetext.Matches
	// Online: the service is connected, so the time counts for the texts that do not
	// come. Due are those that should have come, each with since when: of a text that
	// comes at a start, the start of the run or the session that lacks it; of one that
	// comes again and again while a session is open, the look, since one is.
	Online bool
	Due    map[string]time.Time
}
