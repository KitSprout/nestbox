package claudetext

import "time"

// Matches says when each text was last seen, by the name of its Pattern: the time
// that its line is stamped with, or that of the look for one without a stamp.
type Matches map[string]time.Time

// Add takes that the text of that name was seen at at; "" is none.
func (m Matches) Add(name string, at time.Time) {
	if name != "" && at.After(m[name]) {
		m[name] = at
	}
}

// ServiceText is the name of the text that a line of a service's debug log is, from
// what OfConnection or OfProcesses said of it; "" for none.
func ServiceText(said any) string {
	switch said.(type) {
	case Registered:
		return "bridge_registered"
	case HeartbeatFailed:
		return "bridge_heartbeat_failed"
	case HeartbeatAnswered:
		return "bridge_heartbeat_answered"
	case LoginRefused:
		return "poll_login_refused"
	case Watch:
		return "bridge_watch"
	case NeedsPerson:
		return "needs_person"
	case CopyNamed:
		return "transcript_copy_named"
	case AtCapacity:
		return "service_at_capacity"
	case CannotStart:
		return "session_cannot_start"
	case ProcessEnded:
		return "session_process_ended"
	}
	return ""
}

// SessionText is the same for a line of a session's debug log, from what InSession
// said of it.
func SessionText(said any) string {
	switch v := said.(type) {
	case HeartbeatSent:
		return "session_heartbeat_sent"
	case HeartbeatFailed:
		return "session_heartbeat_failed"
	case StreamConnected:
		return "stream_connected"
	case StreamFailed:
		return "stream_failed"
	case ArchiveEnd:
		if v.Stale {
			return "archive_end_stale"
		}
		return "archive_end"
	case Refused:
		return "epoch_mismatch"
	case NoSession:
		return "session_not_found"
	}
	return ""
}

// Pattern is the name of the text that the status line is.
func (l StatusLine) Pattern() string {
	switch {
	case l.Kind == KindReconnecting:
		return "status_reconnecting"
	case l.Kind == KindGaveUp:
		return "status_gave_up"
	case l.Kind == KindConnected && reconnected(l.Text):
		return "status_reconnected"
	case l.Kind == KindConnected:
		return "status_connected"
	}
	return ""
}
