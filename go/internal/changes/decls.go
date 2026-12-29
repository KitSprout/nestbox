package changes

import (
	"encoding/json"
	"time"

	"nestbox/internal/changes/convert"
	"nestbox/internal/changes/stored"
	"nestbox/internal/changes/view"
	"nestbox/internal/core/change"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/settings"
)

// Name is the module's name; its tables are prefixed with it.
const Name = stored.Module

// The fixed values of the module.
const (
	// settingsCompareInterval is how often nestbox's settings files are
	// compared with their confirmed copies.
	//
	//nestbox:fixed settings_compare_interval
	settingsCompareInterval = 5 * time.Second
	// fallbackTries is how many failed starts after a start-option change
	// make the options fall back.
	//
	//nestbox:fixed fallback_tries
	fallbackTries = 3
)

// Settings keys of the module. blacklist.flags is the launch module's.
var keyBlacklistSettings = settings.Strings("blacklist.settings", []string{}, decl.Host,
	settings.Confirm(decl.Confirmed),
	settings.Doc("Claude Code setting key paths nestbox never writes; a hand edit of Claude Code's files is not affected."),
	settings.Details("Write a key as `nestbox settings set --claude` takes it, such as `permissions.defaultMode`; it also "+
		"covers the keys under it. A change of such a key is refused, whoever asks for it."),
	settings.Example(`'["permissions.defaultMode"]'`, "Keep nestbox from ever writing the default permission mode."))

// formOutput is the wording of settings_rolled_back that quotes the last
// line of the failed run's output.
const formOutput = "output"

// formLacks is that of options that the service's Claude Code version lacks.
const formLacks = "lacks"

// formEdited and formLacksEdited are those of the first form and of formLacks where the
// options were put back over an edit by hand of the same ones.
const (
	formEdited      = "edited"
	formLacksEdited = "lacks_edited"
)

// The wordings of config_invalid for a confirmed copy: one with values this
// version cannot use, and one it cannot use at all.
const (
	formLeftOut   = "left_out"
	formCopyUnfit = "copy_unfit"
)

// Event codes of the module. unconfirmed_change_detected and change_refused
// are shared and defined by the events package.
var (
	codeRolledBack = events.Define("settings_rolled_back", events.Record, events.PerFolder(), events.Brief("start options fell back"),
		events.Says("", "Failed to start with the options of {change} ({reason}); the previous ones were restored.",
			"Run 'nestbox changes show {change}' to see what it set."),
		events.Says(formOutput, "Failed to start with the options of {change} ({reason}, last output \"{last_output}\"); the previous ones were restored.",
			"Run 'nestbox changes show {change}' to see what it set."),
		events.Says(formLacks, "Failed to start ({reason}): Claude Code {version} lacks {what}, which was taken out of the start options.", ""),
		events.Says(formEdited, "Failed to start with the options of {change} ({reason}); the previous ones were restored, over an edit by hand that was not confirmed yet ({edited}).",
			"Run 'nestbox changes show {change}' to see what it set."),
		events.Says(formLacksEdited, "Failed to start ({reason}): Claude Code {version} lacks {what}, which was taken out of the start options, over an edit by hand that was not confirmed yet ({edited}).", ""),
		events.Doc("A service did not come online with its new start options and the last ones that worked were put back; the reason, the settings put back and the end of the service's output are in the event's fields. Or a service did not start with an option that the Claude Code version in use lacks, and that option was taken out. Where an edit by hand of the same option was not confirmed yet, it is overwritten, and the event names it."))
	codeConfigInvalid = events.Define("config_invalid", events.Action, events.Brief("settings file invalid"),
		events.Says("", "{file} cannot be read ({problems}); the last good copy stays in force.", "Fix {path:path}."),
		events.Says(formLeftOut, "{file} has a value this version cannot use ({problems}); it counts as not set, the rest applies.", "Correct it in {path:path}."),
		events.Says(formCopyUnfit, "{file} cannot be used by this version ({problems}); no setting applies and no folder is served.", "Fix {path:path}."),
		events.Doc("A nestbox settings file does not read; the last confirmed copy stays in force, so the edit is ignored. Fix the file, or put the confirmed copy back over it (the copy is the file of the same name in state/confirmed under the data location). Or the settings as last confirmed hold something this version cannot use, as after going back to an earlier version: a value counts as not set and the rest applies; when the file cannot be used at all, every setting takes its default and only the entry is served. Correct the value or the file, or go back to the version that wrote it. It closes when all of it can be used again."))
)

// Operation and tool names.
const (
	OpShow   = "settings_show"
	OpMenu   = "settings_menu"
	OpLook   = "settings_look"
	ToolShow = "settings_show"
)

// The kinds of change the module registers; the entry proposes them by name
// with changes_propose.
const (
	KindSetting       = stored.KindSetting
	KindClaudeSetting = stored.KindClaudeSetting
	KindMany          = stored.KindMany
	KindDirectEdit    = stored.KindDirectEdit
)

var ops = []decl.Op{
	{Name: OpShow, Kind: decl.Query, Args: view.ShowArgs{}, Reply: view.Shown{},
		Doc: "Show a service's nestbox settings, start options and Claude Code settings by file, or in effect."},
	{Name: OpMenu, Kind: decl.Query, Args: struct{}{}, Reply: view.Menu{},
		Doc: "Give the settings as the settings menu shows them: each with its value, where that comes from and how it is given."},
	{Name: OpLook, Kind: decl.Query, Args: stored.Many{}, Reply: LookReply{},
		Doc: "Say what a change of several settings would do, and change and propose nothing."},
}

// changeKinds are the changes of settings.
var changeKinds = []decl.ChangeKind{
	{Name: KindSetting, Content: stored.Setting{}, Session: true, Rule: "one of value, remove, add and drop",
		Doc: "Changes one nestbox setting or start option.", Confirmed: "where the setting asks for it, and whenever a session asks", Undone: "the value before"},
	{Name: KindClaudeSetting, Content: stored.Claude{}, Session: true, Rule: "one of value, remove, add and drop",
		Doc: "Writes one Claude Code setting into the file it belongs in.", Undone: "the value before"},
	{Name: KindMany, Content: stored.Many{}, Session: true, Rule: "all that is asked for together, for one yes; each has key or key_path, and one of value, remove, add and drop", Also: "the settings menu, the `nestbox extensions` commands for an extension's messages",
		Confirmed: "where one of the settings asks for it, and whenever a session asks", Undone: "all of them together",
		Doc: "Changes several settings, nestbox's own and Claude Code's, as one change."},
	{Name: KindDirectEdit, Content: stored.Direct{}, Also: "a hand edit of one of nestbox's settings files",
		Confirmed: "where one of the settings it changes asks for it", Undone: "the values before",
		Doc: "Takes up what was changed by hand in one of nestbox's settings files."},
}

var tools = []decl.Tool{
	{Name: ToolShow, Op: OpShow, Command: "settings", Confirm: decl.NoConfirm, Group: "settings",
		Description: "Show nestbox settings, start options and Claude Code settings by file, or the settings in effect.",
		Schema: json.RawMessage(`{"type":"object","properties":{"folder":{"type":"string","description":"The folder to show, entry for the entry; without it the host's settings and a row for each folder, or with effective the entry's."},` +
			`"effective":{"type":"boolean","description":"The settings in effect, combined."},"verbose":{"type":"boolean","description":"List every key, those at their default too."}}}`)},
}

var commands = []decl.Command{
	{Name: view.CommandName, JSON: view.Answered{}, Schema: 3, Answer: view.Answer, TextOfReply: true, Verbose: view.VerboseFields, Brief: "show settings",
		Examples: []decl.Example{
			{Line: "nestbox settings", Doc: "See the host's settings and what is in effect in each folder.", Output: "settings"},
			{Line: "nestbox settings --folder journal", Doc: "See one folder's settings and where each value comes from.", Output: "settings-folder"},
			{Line: "nestbox settings -v", Doc: "List every setting of the host with its default."},
			{Line: "nestbox settings --folder journal --effective", Doc: "List every key and rule in effect with the file it is in."},
		},
		Details: "LEVEL names the place of a value: `user`, `shared` (the folder's `.claude/settings.json`), `local` (its " +
			"`.claude/settings.local.json`), `service` (the file nestbox gives the service), `managed`, or `folder` " +
			"for nestbox's own setting of the folder. `-` is the default.",
		Synopsis: "nestbox settings [--folder <name>] [--effective] [-v]", Kind: decl.CommandQuery,
		Op: OpShow, Group: "settings", Render: view.Render,
		Help: "Show the host's nestbox settings and, for each folder, the values in effect of its permission mode, " +
			"sandbox, model and messages; --folder shows one folder's keys with the level each value comes from, " +
			"--effective every key and rule in effect with its file, -v every key, those at their default too.",
		Flags: []decl.Flag{{Name: "folder", Value: "name",
			Doc: "the folder to show (entry for the entry); every folder when left out"},
			{Name: "effective", Doc: "the settings in effect, combined"},
			{Name: "v", Short: true, Field: "verbose", Doc: "every key, those at their default too; with --json every field"}}},
	{Name: "settings set", JSON: change.Changed{}, Schema: 2, Answer: change.AnswerChanged, TextOfReply: true, Brief: "change settings, in a menu or by key", NoFields: true, Cancelled: "Not set.",
		Examples: []decl.Example{
			{Line: "nestbox settings set", Doc: "See and change every setting in a menu."},
			{Line: "nestbox settings set --folder notes", Doc: "Open the menu on the settings of one folder, its model and sandbox among them."},
			{Line: "nestbox settings set backup.destination ~/backups", Doc: "Change a setting that asks for confirmation.", Output: "settings-set"},
			{Line: "nestbox settings set backup.schedule 03:00", Doc: "Change a setting that is applied at once.", Output: "settings-set-schedule"},
			{Line: "nestbox settings set folder.capacity 4 --folder notes --now", Doc: "Change a start option of one folder and restart its service now."},
			{Line: "nestbox settings set folder.deliver --add '{way = \"next_turn\"}' --folder notes", Doc: "Bring the messages sent to a session of a folder into it when you next speak there."},
			{Line: "nestbox settings set usage.interval --remove", Doc: "Put a setting back to its default."},
			{Line: "nestbox settings set --claude user model sonnet", Doc: "Set the model in your user settings."},
			{Line: `nestbox settings set --claude local --folder notes permissions.allow --add "Bash(ls:*)" --add "Bash(cat:*)"`, Doc: "Allow several commands in one folder, as one change."},
			{Line: `nestbox settings set --claude local --folder notes 'enabledPlugins."helper@my.market"' false`, Doc: "Turn a plugin off in one folder."},
			{Line: "nestbox settings set --claude local --folder notes model --remove", Doc: "Remove a key from a folder's file, so that the value from another level (shared or user settings) applies."},
		},
		Details: "Without a key it opens a menu of the settings: each with its value, where that comes from and what it is " +
			"for. Typing searches them. Nothing is changed until you save, and all of it is one change, reverted together. Where one " +
			"of the settings asks for confirmation, and when you leave with Esc, the menu first lists what changes and when it takes effect. The menu needs a " +
			"terminal of your own.\n\n" +
			"With a key, give one operation: a value, `--remove`, or for a list `--add` or `--drop`, each of them several " +
			"times if you like; an item that is there already, or is not there, is left out and named. A folder that follows the " +
			"host's list gets one of its own when you add an item to it or drop one.\n\n" +
			"`nestbox settings keys` lists nestbox's keys, which of them ask for confirmation and when each takes effect. " +
			"Text is written as it is (`30m`, `auto`) and a list in brackets with quoted items.\n\n" +
			"With `--claude` it is a setting of Claude Code's, and the option names the file: `user` (your user settings), " +
			"`entry` (the entry folder's `.claude/settings.json`), or, with `--folder`, `local` or `shared` (that folder's " +
			"`.claude/settings.local.json` or `.claude/settings.json`). Values and items are JSON; other text is a string. It shows " +
			"the file and what changes in it, and asks before it writes. In the key path, a name with a dot in it is in double " +
			"quotes; a key that is there already is found without them too. The setting also applies to sessions you start by hand " +
			"where Claude Code reads that file. A key covered by `blacklist.settings` is never written.\n\n" +
			"If a service fails to start three times with a new start option, or is not online within three minutes, " +
			"the previous option is put back and the event `settings_rolled_back` says why.",
		Synopsis: "nestbox settings set [<key> [<value>]] [--claude <target>] [--folder <name>] [--remove | --add <item> | --drop <item>] [--now]",
		Kind:     decl.CommandChange, Op: KindSetting, Group: "settings",
		Help: "Change settings in a menu or, with a key, one setting: nestbox's own or, with --claude, one of Claude Code's in the file " +
			"it names. A start option applies when the services it changes restart, each when its folder is idle, or at once with --now. " +
			"The Claude Code update mode is the setting update.claude.",
		Flags: []decl.Flag{
			{Name: "claude", Value: "target", Field: "target", Op: KindClaudeSetting, ArgFields: map[string]string{"key": "key_path"},
				Doc: "a setting of Claude Code's, in the user settings (user), the entry folder's file (entry) or, with --folder, the folder's local or shared file (local, shared)"},
			{Name: "folder", Value: "name", Doc: "the folder whose setting it is (entry for the entry)"},
			{Name: "remove", Doc: "take the value out, so that the default or another level's value counts"},
			{Name: "add", Value: "item", Doc: "add an item to a list; can be given several times"},
			{Name: "drop", Value: "item", Doc: "take an item out of a list; can be given several times"},
			{Name: "now", Doc: "with a start option: restart at once, not when the folder is idle"}}},
}

var migrations = []decl.Migration{
	{Version: 1, SQL: `
CREATE TABLE changes_snapshots (
	file TEXT NOT NULL,
	confirmed_at TEXT NOT NULL,
	change_id TEXT NOT NULL,
	content TEXT NOT NULL
);
CREATE INDEX changes_snapshots_file ON changes_snapshots (file, confirmed_at);
CREATE TABLE changes_applies (
	folder TEXT PRIMARY KEY,
	change_id TEXT NOT NULL,
	previous TEXT NOT NULL,
	restarted_at TEXT NOT NULL,
	tries INTEGER NOT NULL
);
`},
	// The folders whose start options are now fallen back, until new ones
	// come online.
	{Version: 2, SQL: `
CREATE TABLE changes_fallen (
	folder TEXT PRIMARY KEY,
	at TEXT NOT NULL
);
`},
}

var limits = []decl.Limit{
	{Name: "changes_messaging_deny_rule",
		Text: "A deny rule for Claude Code's messaging tool has no recipient, so it also stops messages to the " +
			"session's own subagents."},
	{Name: "changes_ask_in_dontask",
		Text: "In dontAsk mode a call an ask rule covers is refused."},
	{Name: "changes_remote_control_tools_by_name",
		Text: "Rules on Remote Control's tools match by tool name only."},
	{Name: "changes_managed_unreadable",
		Text: "Where managed settings cannot be read, the settings in effect show the managed level as unknown: any " +
			"value shown may be overridden."},
	{Name: "changes_claude_settings_reach_hand_started",
		Text: "A Claude Code setting written to the user or project settings file also applies to sessions " +
			"started by hand, not only to nestbox's."},
	{Name: "changes_no_temporary_mode",
		Text: "The settings in effect do not show a mode a running session was switched to."},
}

// Declare lists the module's declarations.
func (m *Module) Declare(d *decl.Decl) {
	d.Noun("settings", "nestbox settings, start options and Claude Code settings.")
	d.Key(keyBlacklistSettings, keyByHand)
	d.Code(codeRolledBack, codeConfigInvalid)
	d.Op(ops...)
	d.ChangeKind(changeKinds...)
	d.Tool(tools...)
	d.Command(commands...)
	d.Table("changes_snapshots", "changes_applies", "changes_fallen")
	d.Migration(migrations...)
	d.Converter(convert.Changes(m.former))
	d.Limit(limits...)
}
