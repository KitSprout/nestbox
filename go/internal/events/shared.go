package events

// The codes more than one module emits are defined here, once, each by the
// first module that emits it; Declare lists them with the package's own
// declarations so no module declares them twice.

// CodeChangeRefused records a refused request for a nestbox change: the
// wrong caller or not the entry, a forbidden bypass, a blacklisted key, or a
// Claude Code settings file that cannot be written or is not valid JSON.
var CodeChangeRefused = Define("change_refused", Record, Shared(), Brief("change refused: {reason}"),
	Says(RefusedSession, "{subject} refused for session {session} ({reason}).", ""),
	Says(RefusedSessionCaller, "{subject} refused for session {session}: a session may not do this.", ""),
	Says(RefusedTerminal, "{subject} refused at a terminal ({reason}).", ""),
	Says(RefusedNotOwnTerminal, "{subject} refused: not from a terminal of your own.", ""),
	Says(RefusedNotOwnTerminalWhy, "{subject} refused: not from a terminal of your own ({reason}).", ""),
	Doc("A request for a nestbox change was refused, for its caller or for its content; the reason code is in the text and the refusal message in the event's message field."))

// CodeFolderNeedsAction is a folder held for a cause only a person can fix:
// the login, Remote Control, the trust nestbox wrote in advance, an expiry
// that cannot be carried out. Each cause is its own matter, told apart by its
// key, and closes when the cause is gone.
var CodeFolderNeedsAction = Define("folder_needs_action", Action, Shared(), PerFolder(), Brief("{reason}"),
	Says("", "The folder needs you ({reason}).", "See 'nestbox status {folder}'."),
	Says("remote_control_disabled", "Remote Control is turned off for this account.",
		"Turn it on for the account, or ask its administrator."),
	Says(NeedsRemoteControlSetting, "disableRemoteControl is true in {detail:path}.",
		"Remove it from that file or set it to false."),
	Says("login_invalid", "The Remote Control sign-in was refused ({detail}).",
		"Run 'nestbox login renew' from a trusted device, or ask the organization's administrator."),
	Says("remote_control_env", "The service did not register; {variable} in its environment is the likely cause.",
		"Remove {variable}, or add it to env.exclude, then run 'nestbox restart {folder}'."),
	Says(NeedsRemoteControlEnvSource, "The service did not register; {variable}, set in {source:path}, is the likely cause.",
		"Remove {variable} there, or add it to env.exclude if the login shell sets it, then run 'nestbox restart {folder}'."),
	Says(NeedsRemoteControlEnvUnknown, "Claude Code refuses Remote Control for something in the folder's environment or settings, and nestbox finds no variable that does it.",
		"Look in the folder's Claude Code settings for another way to sign in, such as an apiKeyHelper, and remove it there; the service is tried again every few minutes, or at once with 'nestbox restart {folder}'."),
	Says("trust_refused", "Claude Code refused the trust nestbox wrote for the folder.",
		"Run 'claude' in the folder once to accept it, then 'nestbox restart {folder}'."),
	Says("expiry_blocked", "Its expiry has passed, but it cannot be {action} ({error}).",
		"Fix that, or run 'nestbox expire {folder} --cancel'."),
	Says("claude_unavailable", "Claude Code {version} cannot run here and its repair is retried.",
		"Run 'nestbox update' to take a newer version, or wait."),
	Doc("A folder's service needs a person: a cause nestbox cannot clear by itself (login, Remote Control, trust, an expiry that cannot be carried out, an unusable Claude Code). The folder comes back online by itself once the cause is gone, except that a refused trust and a variable in the environment need nestbox restart <name>; an expiry that cannot be carried out is tried again every minute, so nothing more is needed after fixing its cause; the event's fields name the cause."))

// CodeUnconfirmedChangeDetected is a change nobody confirmed: a direct edit
// of a nestbox settings file held pending. Each matter has its own key and
// closes when the edit is confirmed, rejected or reverted, or is
// acknowledged.
var CodeUnconfirmedChangeDetected = Define("unconfirmed_change_detected", Action, Shared(), Brief("edit waits as {change}"),
	Says("", "{file} was edited by hand and waits as {change}.",
		"Run 'nestbox changes confirm {change}' to keep the edit, or 'nestbox changes reject {change}' to put the file back."),
	Doc("A nestbox config file was edited directly with a change that needs confirmation: it is not applied and waits as a change, which closes when confirmed or rejected. The event closes with it, when acknowledged, or when the file is put back by hand."))

// Wordings of folder_needs_action whose name is not a reason code: Remote
// Control turned off by a settings file, a variable named with the file
// that sets it, and a refusal for which no variable is found.
const (
	NeedsRemoteControlSetting    = "remote_control_disabled_setting"
	NeedsRemoteControlEnvSource  = "remote_control_env_source"
	NeedsRemoteControlEnvUnknown = "remote_control_env_unknown"
)

// Wordings of change_refused, by the caller: a session, a terminal of
// the user's own, any other process, and that with a check other than the
// caller's.
const (
	RefusedSession           = "session"
	RefusedSessionCaller     = "session_caller"
	RefusedTerminal          = "terminal"
	RefusedNotOwnTerminal    = "not_own_terminal"
	RefusedNotOwnTerminalWhy = "not_own_terminal_reason"
)

// sharedCodes are the shared codes Declare lists.
var sharedCodes = []*Code{CodeChangeRefused, CodeFolderNeedsAction, CodeUnconfirmedChangeDetected}
