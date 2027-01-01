package files

import (
	"time"

	"nestbox/internal/claudetext"
)

// lastLines is how long after the line that ends it a session's process can still write to its
// log. What comes later is of another process.
const lastLines = time.Minute

// ownBeat is how long after that line a heartbeat that was under way can still be told as sent.
const ownBeat = 10 * time.Second

// GoneAt is when the own debug log of a session whose process ended said that the backend has
// the session no more; zero where it does not say so. The line counts only as the last word of
// the process that began at since: not where the session connected after it, or another process
// wrote since. One stamped more than a second before a line above it does not count either: it
// is most likely a copy, such as what a command printed of a log, or the clock was set back. The log lies at one of the
// places debugLogs; of several the one written last decides.
func GoneAt(debugLogs []string, since time.Time) time.Time {
	from := since.Add(-time.Second)
	var gone, written time.Time
	for _, log := range debugLogs {
		lines, _, _, err := linesFrom(log, 0)
		if err != nil {
			continue
		}
		var said, newest time.Time
		for _, text := range lines {
			l, ok := claudetext.ParseDebugLine(text)
			if !ok {
				continue
			}
			back := l.At.Before(newest.Add(-time.Second))
			switch l.InSession().(type) {
			case claudetext.NoSession:
				if l.Level == claudetext.LevelError && !back && !l.At.Before(from) {
					said = l.At
				}
			case claudetext.HeartbeatSent:
				if l.At.After(said.Add(ownBeat)) {
					said = time.Time{}
				}
			case claudetext.StreamConnected:
				said = time.Time{}
			}
			if back || l.At.After(said.Add(lastLines)) {
				said = time.Time{}
			}
			if l.At.After(newest) {
				newest = l.At
			}
		}
		if newest.After(written) {
			gone, written = said, newest
		}
	}
	return gone
}
