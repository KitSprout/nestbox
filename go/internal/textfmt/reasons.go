package textfmt

// StateReasons are the reason codes of a folder's state in a few words;
// "exit <n>" and "signal <s>" read as they are.
var StateReasons = map[string]string{
	"login_invalid":           "login invalid",
	"claude_unavailable":      "no usable Claude Code",
	"remote_control_disabled": "Remote Control off",
	"remote_control_env":      "Remote Control off by its environment",
	"trust_refused":           "trust refused",
	"expired":                 "expired",
	"path_missing":            "path missing",
	"stopped":                 "stopped",
	"unreachable":             "unreachable",
	"not_online_after_start":  "not online after start",
	"cannot_register":         "cannot register",
	"already_served":          "waiting for Claude Code to accept it",
	"claude_repairing":        "Claude Code repairing",
	"start_refused":           "its program could not be started",
	"not_allowed":             "nobody has allowed its background service yet",
	"not_run":                 "nothing of it is run",
	"waiting_environment":     "waiting for the login shell's environment",
	"waiting_preparation":     "waiting for its preparation",
	"waiting_settings":        "waiting for its settings",
}
