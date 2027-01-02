package launch

import (
	"fmt"
	"strings"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// Name is the module's name; its table is prefixed with it.
const Name = "launch"

// The fixed values of starting a service.
const (
	// loginShellTimeout bounds one read of the login shell's environment.
	//
	//nestbox:fixed login_shell_timeout
	loginShellTimeout = 10 * time.Second
	// loginShellReuse is how long a read of the login shell's environment is
	// used before a service start reads it again.
	//
	//nestbox:fixed login_shell_reuse
	loginShellReuse = 60 * time.Second
)

// Claude Code's values that nestbox names.
const (
	bypassMode      = "bypassPermissions"
	spawnSameDir    = "same-dir"
	spawnWorktree   = "worktree"
	spawnSession    = "session"
	pluginID        = "nestbox@inline"
	toolPrefix      = "mcp__plugin_nestbox_nestbox__"
	credentialsFile = ".credentials.json"
)

// Settings keys of starting a service. A folder's keys have the host's
// defaults under them where the reference says so; the entry's are
// entry.<name>.
var (
	keyDefaultsCapacity = settings.OptInt("defaults.capacity", decl.Host,
		settings.Confirm(decl.Confirmed), settings.Effect(decl.AtRestart), settings.Min(1),
		settings.DefaultText("unset"),
		settings.Doc("The host default of --capacity, the most sessions a service runs at once; unset: Claude Code's own."),
		settings.Details("It counts for the entry and for every folder without a value of its own. Claude Code's default is "+
			"32. Claude Code applies a capacity only in the spawn modes `same-dir` and `worktree`."),
		settings.Example("8", "Let each service run at most eight sessions."))
	keyDefaultsSpawn = settings.OptString("defaults.spawn", decl.Host,
		settings.Confirm(decl.Confirmed), settings.Effect(decl.AtRestart),
		settings.OneOf(spawnSameDir, spawnWorktree, spawnSession), settings.DefaultText("unset"),
		settings.Doc("The host default of --spawn: same-dir, worktree or session; unset: Claude Code's own."),
		settings.Details("It counts for the entry and for every folder without a value of its own. `folder.spawn` says what "+
			"each mode does."),
		settings.Example("worktree", "Give new sessions a git worktree of their own in every folder."))

	keyEntryMode = settings.OptString("entry.permission_mode", decl.Entry,
		settings.Confirm(decl.Confirmed), settings.Effect(decl.AtRestart), settings.Valid(validMode),
		settings.DefaultText("unset"),
		settings.Doc("The entry's permission mode, as folder.permission_mode."),
		settings.Takes("a permission mode of Claude Code"),
		settings.Details("`folder.permission_mode` says what it does. With `dontAsk` the entry cannot confirm changes any "+
			"more; they are then confirmed in a terminal only."),
		settings.Example("acceptEdits", "Let new entry sessions edit files without asking."))
	keyEntryCapacity = settings.Inherit("entry.capacity", decl.Entry, keyDefaultsCapacity,
		settings.Doc("The entry's --capacity."),
		settings.Details("See `folder.capacity`."),
		settings.Example("4", "Let the entry run at most four sessions."))
	keyEntrySpawn = settings.Inherit("entry.spawn", decl.Entry, keyDefaultsSpawn,
		settings.Doc("The entry's --spawn."),
		settings.Details("See `folder.spawn`."),
		settings.Example("same-dir", "Keep the entry's sessions in its one folder."))
	keyEntryCreate = settings.Bool("entry.create_session", false, decl.Entry,
		settings.Confirm(decl.Confirmed), settings.Effect(decl.AtRestart),
		settings.Doc("On: the entry's service opens a session of its own when it starts. Off: the entry starts with none."),
		settings.Details("Off, you open the first session yourself in the Claude app, and the sessions you open there stay "+
			"over restarts. On, a session is there from the start, and a new one comes at the next restart after you "+
			"archive it. With the spawn mode `session` the service always starts with its one session.\n\n"+
			"When the change is applied, it is about five minutes until Claude Code accepts the entry again. The entry "+
			"then shows as another computer in the app, with none of the sessions of before; changed back, it is the "+
			"earlier computer again. A new Claude Code version that cannot keep sessions this way is not used; where "+
			"the one in use cannot, the entry starts with a session."),
		settings.Example("true", "Have a session in the entry from its start."))
	keyEntryFlags = settings.Strings("entry.service.extra_flags", []string{}, decl.Entry,
		settings.Confirm(decl.Confirmed), settings.Effect(decl.AtRestart), settings.Valid(validFlagsEntry),
		settings.Doc("The entry's other start options, as folder.service.extra_flags."),
		settings.Details("See `folder.service.extra_flags`."),
		settings.Example(`'["--verbose"]'`, "Start the entry's service with one more option."))

	keyFolderMode = settings.OptString("folder.permission_mode", decl.Folder,
		settings.Confirm(decl.Confirmed), settings.Effect(decl.AtRestart), settings.Valid(validMode),
		settings.DefaultText("unset"),
		settings.Doc("The service's permission mode, as --permission-mode; unset: permissions.defaultMode in effect."),
		settings.Takes("a permission mode of Claude Code"),
		settings.Details("It is the mode new sessions start in; you can switch a session to another in the app. The modes are "+
			"Claude Code's, such as `default`, `acceptEdits` or `plan`, and only one that the version in use "+
			"knows is taken.\n\n"+
			"Set here, it comes before `permissions.defaultMode` of Claude Code's own files."),
		settings.Example("acceptEdits", "Let new sessions of a folder edit files without asking."))
	keyFolderCapacity = settings.Inherit("folder.capacity", decl.Folder, keyDefaultsCapacity,
		settings.Doc("The service's --capacity."),
		settings.Details("When a service is full, a new session cannot open and the event `session_open_failed` names the "+
			"idle ones to close. Claude Code's default is 32. Claude Code applies a capacity only in the spawn "+
			"modes `same-dir` and `worktree`."),
		settings.Example("4", "Let a folder run at most four sessions at once."))
	keyFolderSpawn = settings.Inherit("folder.spawn", decl.Folder, keyDefaultsSpawn,
		settings.Doc("The service's --spawn."),
		settings.Details("It says where a new session works. With `same-dir` all sessions share the folder's files, so their "+
			"edits can meet. With `worktree` each has a git worktree of its own, which needs a git repository. "+
			"With `session` the service holds one session only. A session that Nestbox opens for a message works in "+
			"the folder itself too, unless this is `worktree` or your Claude Code settings set "+
			"`worktree.bgIsolation`.\n\n"+
			"Changed to or from `session`, the folder becomes another computer in the app once, as with "+
			"`folder.create_session`."),
		settings.Example("worktree", "Give each new session of a folder its own worktree."))
	keyFolderCreate = settings.Bool("folder.create_session", false, decl.Folder,
		settings.Confirm(decl.Confirmed), settings.Effect(decl.AtRestart),
		settings.Doc("On: the folder's service opens a session of its own when it starts. Off: the folder starts with none."),
		settings.Details("Off, you open the first session yourself in the Claude app, and the sessions you open there stay "+
			"over restarts. On, a session is there from the start, and a new one comes at the next restart after you "+
			"archive it. With the spawn mode `session` the service always starts with its one session.\n\n"+
			"When the change is applied, it is about five minutes until Claude Code accepts the folder again. The folder "+
			"then shows as another computer in the app, with none of the sessions of before; changed back, it is the "+
			"earlier computer again. A new Claude Code version that cannot keep sessions this way is not used; where "+
			"the one in use cannot, the folder starts with a session."),
		settings.Example("true", "Have a session in a folder from its start."))
	keyFolderFlags = settings.Strings("folder.service.extra_flags", []string{}, decl.Folder,
		settings.Confirm(decl.Confirmed), settings.Effect(decl.AtRestart), settings.Valid(validFlagsFolder),
		settings.Doc("Other start options of the service, minus the blacklist and the options nestbox sets itself."),
		settings.Details("Each word is an item of the list, as `claude remote-control` takes it. Refused are an option that "+
			"the Claude Code version in use does not know, one in `blacklist.flags`, and one that nestbox sets "+
			"itself, such as the name, the capacity or the permission mode; the refusal names the setting to use."),
		settings.Example(`'["--verbose"]'`, "Start a folder's service with one more option."))

	keyProtectFiles = settings.Bool("protect.files", true, decl.Host,
		settings.Confirm(decl.Confirmed), settings.Effect(decl.AtNextStart),
		settings.Doc("On: every service's settings file keeps file tools from reading the login data and from "+
			"changing files in the data location. Off: it carries no such rule."),
		settings.Details("The rules are Claude Code permission rules, so they hold back its file tools. A command that a "+
			"session runs is held back only by a sandbox."),
		settings.Example("false", "Leave the rules out."))
	keyEnvExclude = settings.Strings("env.exclude", []string{}, decl.Host,
		settings.Confirm(decl.AtOnce), settings.Effect(decl.AtNextStart),
		settings.Doc("Names of variables the login shell gives that services do not get."),
		settings.Details("A service starts with the variables your login shell gives. Name the ones Claude Code should not "+
			"see. When a service does not register because of a variable, the event `folder_needs_action` names "+
			"it."),
		settings.Example(`'["GH_TOKEN", "AWS_PROFILE"]'`, "Keep two variables from every service."))
	keyBlacklistFlags = settings.Strings("blacklist.flags", []string{}, decl.Host,
		settings.Confirm(decl.Confirmed),
		settings.Doc("Start options nestbox never passes to a service."),
		settings.Details("An option named here is refused in `folder.service.extra_flags` and `entry.service.extra_flags`. One "+
			"that a hand edit put there all the same is left out of the service's start, and a change of this list "+
			"that has the service start otherwise restarts it when it is idle. The change is refused while one of "+
			"those two keys uses the option."),
		settings.Example(`'["--verbose"]'`, "Never pass this option to a service."))
)

// validMode refuses a mode that cannot be one word; Claude Code's own list is
// checked against the version's help before a change is applied.
func validMode(m string) error {
	if m == "" || strings.ContainsAny(m, " \t\n") {
		return fmt.Errorf("%q is not a permission mode", m)
	}
	return nil
}

func validFlagsFolder(flags []string) error { return ownFlagsError(flags, false) }
func validFlagsEntry(flags []string) error  { return ownFlagsError(flags, true) }

func ownFlagsError(flags []string, entry bool) error {
	if p := claudecli.OwnFlags(flags, entry); len(p) > 0 {
		return fmt.Errorf("%s", strings.Join(p, "; "))
	}
	return nil
}

// limits are the marked limits of starting a service.
var limits = []decl.Limit{
	{Name: "launch_plugins_update_by_marketplace",
		Text: "In the services Claude Code's own updates are off; plugins still update by themselves only from a " +
			"marketplace that has autoUpdate on, and others are not updated there."},
	{Name: "launch_settings_file_changeable",
		Text: "Without a sandbox in effect a session's command can change its service's settings file; nestbox " +
			"puts it back within a minute and records it, and sessions opened before that use the changed " +
			"file until their service restarts."},
	{Name: "launch_other_folders_records_readable",
		Text: "Other folders' session records are readable by file tools and commands unless Claude Code's " +
			"rules or a sandbox deny it."},
	{Name: "launch_start_mode_by_restart",
		Text: "A start mode applies by restart: sessions that existed keep their mode, and a re-adopted " +
			"session runs in the mode recorded on the backend. A model changed in the app returns to the folder's " +
			"model when a pre-created session is re-adopted, while the switched mode is kept. After a plan " +
			"is approved, the mode recorded on the backend may stay \"plan\" until the next switch in the app."},
	{Name: "launch_login_values",
		Text: "Variables such as SSH_AUTH_SOCK are whatever the login shell gives when it is read; when it cannot " +
			"be read, the system service manager's environment with the install shell's PATH is used."},
	{Name: "launch_project_session_settings",
		Text: "With a service settings file given, Claude Code lets the computer's settings decide the auto-compact " +
			"and the mode of sessions started from a claude.ai project; nestbox writes nothing for them."},
}

var migrations = []decl.Migration{
	{Version: 1, SQL: `
CREATE TABLE launch_files (
	folder TEXT PRIMARY KEY,
	content BLOB NOT NULL
)`},
	// A service is named by its kind and its name; before, only the entry and
	// the folders had rows, by the folder's name.
	{Version: 2, MinReader: 2, SQL: `
CREATE TABLE launch_files_next (
	service_kind TEXT NOT NULL,
	service_name TEXT NOT NULL,
	content BLOB NOT NULL,
	PRIMARY KEY (service_kind, service_name)
);
INSERT INTO launch_files_next SELECT CASE folder WHEN 'entry' THEN 'entry' ELSE 'folder' END, folder, content FROM launch_files ORDER BY rowid;
DROP TABLE launch_files;
ALTER TABLE launch_files_next RENAME TO launch_files;`},
	// The sessions that nestbox opened in Claude Code's background.
	{Version: 3, SQL: `
CREATE TABLE launch_sessions (
	address TEXT PRIMARY KEY,
	folder TEXT NOT NULL,
	seq INTEGER NOT NULL,
	title TEXT NOT NULL,
	claude TEXT NOT NULL,
	nestbox TEXT NOT NULL,
	began INTEGER NOT NULL,
	job TEXT NOT NULL DEFAULT '',
	session TEXT NOT NULL DEFAULT '',
	pid INTEGER NOT NULL DEFAULT 0,
	start INTEGER NOT NULL DEFAULT 0,
	run TEXT NOT NULL DEFAULT '',
	bridged INTEGER NOT NULL DEFAULT 0,
	archived INTEGER NOT NULL DEFAULT 0,
	stop INTEGER NOT NULL DEFAULT 0
)`},
}

// convertFiles only counts the recorded files: the table's own migration names
// their services by kind and name, and their content stays as it is.
var convertFiles = decl.Converter{Format: store.FormatName, From: 1, Converts: []string{"launch_files"},
	Run: func(c decl.Conversion) error {
		var n int
		if err := c.Tx().QueryRow(`SELECT count(*) FROM launch_files`).Scan(&n); err != nil {
			return fmt.Errorf("launch_files: %w", err)
		}
		c.Count("launch_files", n)
		return nil
	}}

// codeSettingsRestored records a service settings file that a command changed
// and nestbox put back; nothing is left for the user to do.
var codeSettingsRestored = events.Define("service_settings_restored", events.Record, events.PerFolder(), events.Brief("service settings put back"),
	events.Says("", "The service settings file was changed; nestbox put it back.", ""),
	events.Doc("A folder's service settings file was changed, probably by a command in a session, and nestbox put the written file back; the service restarts when its folder is idle."))

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Key(keyDefaultsCapacity, keyDefaultsSpawn, keyEntryMode, keyEntryCapacity, keyEntrySpawn, keyEntryCreate, keyEntryFlags,
		keyFolderMode, keyFolderCapacity, keyFolderSpawn, keyFolderCreate, keyFolderFlags, keyProtectFiles, keyEnvExclude,
		keyBlacklistFlags)
	d.Code(codeSettingsRestored)
	d.Table("launch_files", "launch_sessions")
	d.Migration(migrations...)
	d.Converter(convertFiles)
	d.Limit(limits...)
}

var _ core.Module = (*Module)(nil)
