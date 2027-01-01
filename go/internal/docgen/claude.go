package docgen

import "nestbox/internal/decl"

// claudeSetting is one of Claude Code's own settings that the reference
// explains: the few that matter most to the folders nestbox runs. Claude
// Code's documentation has the rest.
type claudeSetting struct {
	key string
	// in is the file that the example writes, as --claude names it, and set the end of
	// its command line.
	in, set string
	doc     string
}

const claudeAbout = "nestbox leaves these in Claude Code's own files, where they also count for the sessions you start by " +
	"hand. `nestbox settings set --claude` writes one after showing you the file and what changes in it; editing the file by hand does " +
	"the same. `user` names your user settings, `local` with `--folder` a folder's local ones."

// claudeDocs is where Claude Code describes every setting of its own.
const claudeDocs = "https://code.claude.com/docs/en/settings-reference"

var claudeSettings = []claudeSetting{
	{"model", "user", "sonnet", "The model new sessions start with: a short name such as `sonnet` or a full model name. You can " +
		"still switch in a session."},
	{"effortLevel", "local --folder notes", "high", "How much the model thinks in new sessions, such as `low` or `high`. In your user " +
		"settings, newer models ignore it. In the same file, a level saved for one model comes before it."},
	{"permissions.defaultMode", "local --folder notes", "acceptEdits", "The permission mode new sessions start in. Claude Code takes " +
		"`auto` and `bypassPermissions` not from a folder's files; set them in your user settings. For one folder's service, `folder.permission_mode` " +
		"comes before it."},
	{"permissions.allow", "local --folder notes", `--add "Bash(git status)"`, "The tool uses that run without asking. A change applies " +
		"at once, also in running sessions."},
	{"permissions.deny", "local --folder notes", `--add "Read(./.env)"`, "The tool uses that are blocked, whatever else allows them. A " +
		"change applies at once, also in running sessions."},
	{"sandbox.enabled", "local --folder notes", "true", "Runs Bash commands in a sandbox. Linux needs `bubblewrap` and `socat` for it; " +
		"without them, commands run outside a sandbox. " +
		"Without a sandbox, a session's commands can change every file your account can, nestbox's own included."},
	{"autoUpdatesChannel", "user", "stable", "Which releases of Claude Code nestbox takes: `latest`, or `stable`, which is " +
		"usually about a week older. nestbox reads it from your user settings."},
	{"minimumVersion", "user", "2.1.345", "The lowest version of Claude Code nestbox switches to. nestbox reads it from your " +
		"user settings."},
	{"disableRemoteControl", "user", "--remove", "While this is `true`, no folder it covers can come online, and the event " +
		"`folder_needs_action` names the file. The example removes it from your user settings."},
}

// line is the command line that writes the setting.
func (s claudeSetting) line() string {
	return "nestbox settings set --claude " + s.in + " " + s.key + " " + s.set
}

// ClaudeExamples are the command lines the reference shows for Claude Code's
// own settings.
func ClaudeExamples() []decl.Example {
	var out []decl.Example
	for _, s := range claudeSettings {
		out = append(out, decl.Example{Line: s.line(), Doc: s.doc})
	}
	return out
}
