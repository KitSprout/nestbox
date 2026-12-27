package claudetext

import (
	"regexp"
	"strings"
	"time"
)

// Line patterns of Claude Code's debug logs (2.1.323 to 2.1.328, real runs).
// Each counts only as the logger's own message: the text after the time and
// the level tag begins with it. The same words elsewhere in a line (a hook's
// output echoed in a session's log, say) never count.
const (
	// The service's log.
	PatRegistered    = "[bridge:init] Registered, server environmentId="
	PatServiceFailed = "[bridge:heartbeat] Failed"
	PatAuthFailed    = "Poll: Authentication failed (401)"
	// PatWatch: the service's connection to the backend changing state,
	// "[bridge:watch] connected -> backoff after network" (2.1.345).
	PatWatch = "[bridge:watch] "
	// A session's log.
	PatHeartbeat   = "CCRClient: Heartbeat sent"
	PatHeartFailed = "CCRClient: Heartbeat failed"
	PatNoResponse  = "SSETransport: No response within"
	PatConnError   = "SSETransport: Connection error"
	PatStreamUp    = "SSETransport: Connected"
)

// SessionLog names a session's debug log beside the service's.
var SessionLog = regexp.MustCompile(`^debug-cse_[A-Za-z0-9_]+\.log$`)

// DebugLine is one stamped line: "<ISO time> [<LEVEL>] <message>".
type DebugLine struct {
	At  time.Time
	Msg string
}

func ParseDebugLine(s string) (DebugLine, bool) {
	tok, rest, ok := strings.Cut(s, " ")
	if !ok || len(tok) < 20 || tok[4] != '-' || tok[10] != 'T' {
		return DebugLine{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, tok)
	if err != nil || len(rest) < 3 || rest[0] != '[' {
		return DebugLine{}, false
	}
	end := strings.Index(rest, "] ")
	if end < 2 {
		return DebugLine{}, false
	}
	for _, c := range rest[1:end] {
		if c < 'A' || c > 'Z' {
			return DebugLine{}, false
		}
	}
	return DebugLine{At: at, Msg: rest[end+2:]}, true
}
