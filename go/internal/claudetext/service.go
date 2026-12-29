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

// TrustField is the key of a project's entry in the same file that says its
// folder is trusted.
const TrustField = "hasTrustDialogAccepted"

// KeepEnvironment is the service's option that keeps its computer without a
// first session. No help lists it (2.1.352; the service names it itself when it
// stops), so whether a version has it is seen by the program file's own text.
const KeepEnvironment = "--keep-environment"

// VersionWord is the version in what `claude --version` prints, its first word
// ("2.1.327 (Claude Code)"); "" when it printed none.
func VersionWord(out string) string {
	words := strings.Fields(out)
	if len(words) == 0 {
		return ""
	}
	return words[0]
}

// optionRefused begins what Claude Code says of an option that it does not have,
// also of one behind a command that it does not have.
const optionRefused = "error: unknown option"

// OptionRefused tells whether a command failed for that.
func OptionRefused(stderr []byte) bool { return strings.Contains(string(stderr), optionRefused) }

// RefusedOption is the line that says so, "" without one. What else the command printed can
// hold words of its arguments.
func RefusedOption(said []byte) string {
	for line := range strings.Lines(string(said)) {
		if strings.HasPrefix(line, optionRefused) {
			return FirstLine([]byte(line))
		}
	}
	return ""
}

// The classes of a failed turn, in the input of the StopFailure hook, that say
// the login is the cause, or a usage limit.
const (
	failedLogin        = "authentication_failed"
	failedOrganization = "oauth_org_not_allowed"
	failedAccount      = "account_on_hold"
	failedLimit        = "rate_limit"
)

// LoginFailed tells whether a turn that failed with that class failed for the
// login.
func LoginFailed(class string) bool {
	return class == failedLogin || class == failedOrganization || class == failedAccount
}

// LimitMet tells whether a turn that failed with that class met a usage limit.
func LimitMet(class string) bool { return class == failedLimit }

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
