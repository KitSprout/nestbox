package claudetext

import (
	"strings"
	"time"
)

// RemoteControlOffVars are the variables that stop Remote Control, as
// Claude Code's Remote Control documentation names them. ANTHROPIC_BASE_URL
// counts only when it names another host than the backend's.
//
//nestbox:fixed remote_control_off_vars
var RemoteControlOffVars = []string{
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "CLAUDE_CODE_DISABLE_FEATURE_FLAGS", "DISABLE_GROWTHBOOK",
	"ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX",
	"CLAUDE_CODE_USE_FOUNDRY", "CLAUDE_CODE_OAUTH_TOKEN",
}

// ConsentKey is the key of Claude Code's global state file that says the question
// whether Remote Control may be used was answered with yes.
const ConsentKey = "remoteDialogSeen"

// Exit codes of a service (Claude Code 2.1.325 on).
const (
	ExitCannotRegister = 69
)

// DisconnectedFor reads how long a Reconnecting status line says the service
// has been disconnected: "Reconnecting · retrying in 36.9s · disconnected
// 9m 29s" is 9m29s.
func DisconnectedFor(text string) (time.Duration, bool) {
	_, after, ok := strings.Cut(text, "disconnected ")
	if !ok {
		return 0, false
	}
	var b strings.Builder
	for _, f := range strings.Fields(after) {
		if f == "" || !strings.ContainsAny(f[len(f)-1:], "hms") {
			break
		}
		b.WriteString(f)
	}
	d, err := time.ParseDuration(b.String())
	return d, err == nil
}
