package folders

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/settings"
)

// Name is the module's name; its tables are prefixed with it.
const Name = "folders"

// The fixed values of the folder list.
const (
	// recheckInterval is how often the warden compares confirmed expiries
	// with the clock, and how often an expiry action that could not be
	// prepared is tried again.
	recheckInterval = 60 * time.Second
	// expiryTextMax is the longest list of affected items an event carries
	// in words; a longer one is given as counts.
	expiryTextMax = 600
)

// AddWait is folders.add_wait in s: how long a new folder's add, and the
// host entry at install, waits for the service to come online.
func AddWait(s *settings.Set) time.Duration { return keyAddWait.Get(s) }

// ListedPaths are the paths of the folders s lists, which install checks a
// new place of the entry against.
func ListedPaths(s *settings.Set) []string {
	if s == nil {
		return nil
	}
	var out []string
	for _, short := range s.Folders() {
		out = append(out, keyPath.For(s, short))
	}
	return out
}

// EntryText is the entry's own CLAUDE.md, which says what the entry is.
func EntryText() []byte { return []byte(entryNote) }

// entryTexts are the SHA-256 of every text that a release has written there, the
// one of now last. An entry keeps the text it was made with, so a text that is
// changed is added here and none goes: a folder with one that is not known counts
// as the user's.
var entryTexts = []string{
	"a5ca4ec09793eb1c44b09c3ddee11ab180c1be569930565064d3859c0443bb55", // since 0.2.0
}

// IsEntryText says whether b is the entry's text of this version or of an
// earlier one.
func IsEntryText(b []byte) bool {
	return slices.Contains(entryTexts, fmt.Sprintf("%x", sha256.Sum256(b)))
}

// nameArg says the positional <name> of a folder command fills the
// argument member short.
var nameArg = map[string]string{"name": "short"}

// Settings keys of the folder list.
var (
	keyHostName = settings.String("host_name", fallbackHost, decl.Host,
		settings.Confirm(decl.AtOnce), settings.Effect(decl.AtNextStart),
		settings.Valid(validHostName),
		settings.Doc("This host's name in session addresses and in the app: lowercase letters, "+
			"digits and hyphens, at most 32; earlier names still resolve."),
		settings.Takes("lowercase letters, digits and hyphens, at most 32 characters"),
		settings.Details("It is the first part of a session's address, such as `studio/notes/3`, and of the name "+
			"a folder's service registers with Claude under. nestbox reads it when it starts: run `nestbox restart --all` for a new name to count."),
		settings.Example("studio", "Name this host studio.")).
		DefaultFrom("the hostname", osHostname)
	keyAddWait = settings.Duration("folders.add_wait", "3m", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(time.Second),
		settings.Doc("How long a new folder's add waits for its service to come online."),
		settings.Details("After it the command stops waiting; the folder stays on the list and nestbox keeps trying. `nestbox "+
			"enable` waits as long."),
		settings.Example("10m", "Wait longer on a slow connection."))
	keyMissingCheck = settings.Duration("folders.missing_check", "60s", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(time.Second),
		settings.Doc("How often the folders whose path is missing are looked at."),
		settings.Details("A folder whose path is gone, for example on an unplugged disk, waits; its service starts again once "+
			"the path is back."),
		settings.Example("10s", "Notice a returned disk within ten seconds."))

	keyShort = settings.String("folder.short", "", decl.Folder, settings.Required(),
		settings.Doc("The folder's short name, fixed once chosen; a direct edit never changes it."),
		settings.Details("It is set when the folder is added with `nestbox add`. For another name, remove the folder and add "+
			"it again."))
	keyPath = settings.String("folder.path", "", decl.Folder, settings.Required(),
		settings.Doc("The folder's path; a direct edit never changes it."),
		settings.Takes("an absolute path"),
		settings.Details("It is set when the folder is added with `nestbox add`. For another path, remove the folder and add "+
			"the new one."))
	keyState = settings.String("folder.state", stateEnabled, decl.Folder, settings.OneOf(stateEnabled, stateDisabled),
		settings.Effect(decl.WhenIdle), settings.Doc("Whether the folder's service runs: enabled or disabled."),
		settings.Details("Change it with `nestbox enable` and `nestbox disable`."))
	keyExpires = settings.OptTable[expiry]("folder.expires", decl.Folder,
		settings.Valid(validExpiry),
		settings.Doc("When the folder expires and what then happens: { at = <time with zone>, action = "+
			"\"disable\" or \"remove\" }; absent for none."),
		settings.Details("Set or cancel it with `nestbox expire`."))
	keyConfigDir = settings.OptString("folder.config_dir", decl.Folder, settings.Effect(decl.AtRestart),
		settings.Reserved("one config folder per service, for several accounts"),
		settings.Doc("The Claude Code config folder of this folder's service."))
)

// Folder states in folders.toml, and the two expiry actions.
const (
	stateEnabled  = "enabled"
	stateDisabled = "disabled"
	actionDisable = "disable"
	actionRemove  = "remove"
)

// expiry is the value of folder.expires.
type expiry struct {
	At     time.Time `toml:"at"`
	Action string    `toml:"action"`
}

func validExpiry(e expiry) error {
	if e.At.IsZero() {
		return errors.New("needs a time with its zone")
	}
	if e.Action != actionDisable && e.Action != actionRemove {
		return fmt.Errorf("the action is %q, not %q or %q", e.Action, actionDisable, actionRemove)
	}
	return nil
}

func osHostname() string {
	h, _ := os.Hostname()
	return HostNameFrom(h)
}

// Wordings of the folder list's events beside those named by an action:
// an expiry removal with the items it affected, and the two causes of a
// trust that was not taken back.
const (
	formRemovedAffected = "remove_affected"
	formNotJSON         = "not_json"
	formNotChanged      = "not_changed"
)

// Event codes of the folder list. folder_needs_action is shared and defined
// by the events package.
var (
	codeFolderMissing = events.Define("folder_missing", events.Action, events.PerFolder(), events.Brief("path missing"),
		events.Says("", "{path:path} does not exist.", "Restore it, or run 'nestbox remove {folder}'."),
		events.Doc("A folder's path does not exist; its service waits and starts again by itself once the path returns, so nothing is needed in that case."))
	codeFolderExpired = events.Define("folder_expired", events.Record, events.PerFolder(), events.Brief("expired: {action}"),
		events.Says(actionRemove, "Expired and removed; nothing on disk was deleted.", ""),
		events.Says(formRemovedAffected, "Expired and removed; nothing on disk was deleted; affected: {affected}.", ""),
		events.Says(actionDisable, "Expired and disabled; nothing on disk was changed.", ""),
		events.Doc("A folder's expiry passed and its disable or removal was carried out; this is a record, nothing is needed."))
	codeTrustRevokeFailed = events.Define("trust_revoke_failed", events.Action, events.Brief("trust not taken back"),
		events.Says(formNotJSON, "The trust for {key:path} was not taken back ({path:path} is not valid JSON).",
			"Fix the file, or acknowledge this to leave the trust."),
		events.Says(formNotChanged, "The trust for {key:path} was not taken back ({path:path} could not be changed).",
			"Fix the file, or acknowledge this to leave the trust."),
		events.Doc("The trust nestbox wrote for a removed folder could not be taken back; nestbox tries again at each start, and the error is in the event's error field. What is left is a trust entry in Claude Code's global file, which does no harm. It closes when the entry is taken back or when acknowledged."))
)

// Operation names.
const (
	OpAdd     = "folder_add"
	OpDisable = "folder_disable"
	OpEnable  = "folder_enable"
	OpRemove  = "folder_remove"
	OpExpire  = "folder_expire"
)

// The kinds of change the module registers; the entry proposes them by name
// with propose_change.
const (
	KindAdd    = "folder_add"
	KindState  = "folder_state"
	KindRemove = "folder_remove"
	KindExpiry = "folder_expiry"
)

// Arguments of the operations. A time is a time with its zone or a duration
// from now.
type (
	AddArgs struct {
		Path         string `json:"path"`
		Short        string `json:"short,omitempty"`
		Expires      string `json:"expires,omitempty"`
		ExpireAction string `json:"expire_action,omitempty"`
		// Yes: the command states the add and does not ask.
		Yes bool `json:"yes,omitempty"`
	}
	ShortArgs struct {
		Short string `json:"short"`
	}
	DisableArgs struct {
		Short string `json:"short"`
		Now   bool   `json:"now,omitempty"`
	}
	RemoveArgs struct {
		Short string `json:"short"`
		Now   bool   `json:"now,omitempty"`
	}
	ExpireArgs struct {
		Short  string `json:"short"`
		At     string `json:"at,omitempty"`
		Action string `json:"action,omitempty"`
		Cancel bool   `json:"cancel,omitempty"`
	}
)

var ops = []decl.Op{
	{Name: OpList, Kind: decl.Query, Args: ListArgs{}, Reply: ListReply{},
		Doc: "List the host entry and each listed folder: short name, path, enabled or disabled, and expiry."},
	{Name: OpAdd, Kind: decl.Change, Args: AddArgs{}, Reply: change.Proposed{},
		Doc: "Propose adding a folder to the list: its path, a short name and an expiry."},
	{Name: OpDisable, Kind: decl.Change, Args: DisableArgs{}, Reply: change.Proposed{},
		Doc: "Propose disabling a folder: its service stops and stays stopped."},
	{Name: OpEnable, Kind: decl.Change, Args: ShortArgs{}, Reply: change.Proposed{},
		Doc: "Propose enabling a disabled folder."},
	{Name: OpRemove, Kind: decl.Change, Args: RemoveArgs{}, Reply: change.Proposed{},
		Doc: "Propose removing a folder from the list; nothing on disk is deleted. Its service stops when the folder is idle, or at once when now is set."},
	{Name: OpExpire, Kind: decl.Change, Args: ExpireArgs{}, Reply: change.Proposed{},
		Doc: "Propose setting, changing or cancelling a folder's expiry."},
}

var commands = []decl.Command{
	{Name: "folders", JSON: ListReply{}, Schema: 2, Brief: "list folders with path, state, expiry and subscriptions",
		Examples: []decl.Example{
			{Line: "nestbox folders", Doc: "List every folder with its path, state and expiry."},
			{Line: "nestbox folders -q", Doc: "Print only the names, for a script."},
		},
		Details:  "This is the list as you set it up; whether a folder's service is online is in `nestbox status`.",
		Synopsis: "nestbox folders",
		Kind:     decl.CommandQuery, Op: OpList, Group: "folders",
		Help: "List the host entry and each listed folder with its path, whether it is enabled, its expiry and its subscriptions.",
		List: &decl.List{Rows: "folders", Key: "short", Empty: "No folders.",
			Columns: []decl.Column{{Head: "FOLDER", Field: "short"}, {Head: "PATH", Field: "path", Path: true},
				{Head: "STATE", Field: "state"}, {Head: "EXPIRES", Field: "expires.at", Time: true},
				{Head: "ON EXPIRY", Field: "expires.action"}, {Head: "SUBSCRIBE", Field: "subscribe", WordList: true}}}},
	{Name: "add", Brief: "list a folder and start its service", Cancelled: "Not added.",
		Examples: []decl.Example{
			{Line: "nestbox add ~/git/journal", Doc: "List a folder under its own name.", Output: "add"},
			{Line: "nestbox add ~/git/site --name web --expires 30d --expire-action disable", Doc: "List a folder under a name you choose and disable it after 30 days."},
			{Line: "nestbox add ~/git/journal --yes", Doc: "Add a folder without the question, as a setup script in a terminal does."},
		},
		Details: "Without `--name` the name comes from the folder's: lowercase letters, digits and hyphens, at most 24 " +
			"characters, with `-2`, `-3` and so on when it is taken. The name of a removed folder is never given " +
			"again, and a name cannot be changed later.\n\n" +
			"Adding trusts the folder, or the whole git repository it belongs to, except git repositories nested in it: " +
			"sessions there can read, edit and run files, and its hooks, MCP servers, permission rules and helper commands " +
			"apply without asking. With `--yes` the command does not ask, and the change records that; it needs a " +
			"terminal of your own all the same, which stops accidents, not a session that poses as you.\n\n" +
			"The command waits up to `folders.add_wait` for the service to come " +
			"online; if that takes longer, the folder stays on the list and nestbox keeps trying.",
		Synopsis: "nestbox add <path> [--name <name>] [--expires <time> --expire-action <action>] [--yes]",
		Kind:     decl.CommandChange, Op: OpAdd, Group: "folders",
		Help: "Add a folder to the list; its service starts and comes online.",
		Flags: []decl.Flag{
			{Name: "name", Value: "name", Field: "short", Doc: "the name to use instead of the folder's own"},
			{Name: "expires", Value: "time", Doc: "when the folder expires: a time in the host's zone, such as 2026-12-31 18:00, or a duration from now, such as 30d"},
			{Name: "expire-action", Value: "action", Doc: "what happens at expiry: disable or remove"},
			{Name: "yes", Doc: "add without the question; what is added and trusted is shown all the same"}}},
	{Name: "disable", Brief: "stop a folder's service and keep it listed", Cancelled: "Not disabled.",
		Examples: []decl.Example{
			{Line: "nestbox disable journal", Doc: "Stop a folder's service once the folder is idle.", Output: "disable"},
			{Line: "nestbox disable journal --now", Doc: "Stop it at once, in the middle of a turn if need be."},
		},
		Details: "The folder keeps its name and its settings. If it stays busy for more than four minutes, the command " +
			"ends and the " +
			"folder is disabled later, once it is idle.\n\n" +
			"The folder's old sessions stay, but after about four hours without the service they cannot be continued.",
		Synopsis: "nestbox disable <name> [--now]", ArgFields: nameArg, Kind: decl.CommandChange, Op: OpDisable,
		Group: "folders", Help: "Disable a folder: its service stops once the folder is idle, or at once with --now.",
		Flags: []decl.Flag{{Name: "now", Doc: "stop at once, not when the folder is idle"}}},
	{Name: "enable", Brief: "start a disabled folder's service", Cancelled: "Not enabled.",
		Examples: []decl.Example{
			{Line: "nestbox enable journal", Doc: "Start a disabled folder's service again.", Output: "enable"},
		},
		Details: "The command waits up to `folders.add_wait` for the service to come online. An expiry that has passed is " +
			"cleared.",
		Synopsis: "nestbox enable <name>", ArgFields: nameArg, Kind: decl.CommandChange, Op: OpEnable,
		Group: "folders", Help: "Enable a disabled folder: its service starts again."},
	{Name: "remove", Brief: "take a folder off the list", Cancelled: "Not removed.",
		Examples: []decl.Example{
			{Line: "nestbox remove journal", Doc: "Take a folder off the list once it is idle.", Output: "remove"},
			{Line: "nestbox remove journal --now", Doc: "Take it off at once, in the middle of a turn if need be."},
		},
		Details: "The folder's sessions stay in the Claude app until you archive them there. The trust nestbox wrote for " +
			"the folder is taken back unless another listed folder uses it. The name is never given to another " +
			"folder.",
		Synopsis: "nestbox remove <name> [--now]", ArgFields: nameArg, Kind: decl.CommandChange, Op: OpRemove,
		Group: "folders", Help: "Remove a folder from the list: its service stops once the folder is idle, or at once with --now; its files on disk stay.",
		Flags: []decl.Flag{{Name: "now", Doc: "stop at once, not when the folder is idle"}}},
	{Name: "expire", Brief: "set or cancel a folder's expiry",
		Examples: []decl.Example{
			{Line: "nestbox expire journal 30d disable", Doc: "Disable a folder in 30 days."},
			{Line: `nestbox expire journal "2026-12-31 18:00" remove`, Doc: "Take a folder off the list at a set time, in the host's time zone."},
			{Line: "nestbox expire journal --cancel", Doc: "Cancel the expiry."},
		},
		Details: "When the time has come and the folder is idle, it is disabled or removed without asking again; nothing " +
			"on disk is deleted. A length of time is written in minutes, hours, days or weeks: `90m`, `12h`, `30d`, " +
			"`2w`.",
		Synopsis: "nestbox expire <name> [<time> <action>] [--cancel]", ArgFields: map[string]string{"name": "short", "time": "at", "action": "action"}, Kind: decl.CommandChange,
		Op: OpExpire, Group: "folders",
		Help:  "Set or change a folder's expiry, or cancel it.",
		Flags: []decl.Flag{{Name: "cancel", Doc: "cancel the expiry"}}},
}

var limits = []decl.Limit{
	{Name: "folders_one_service_each",
		Text: "Each listed folder has one service that always runs, and the entry has one more."},
	{Name: "two_installs_folder_in_both",
		Text: "When two installs share one login and both list the same folder, each runs its own service there " +
			"and acts on it, unaware of the other."},
	{Name: "folders_hooks_and_mcp_run",
		Text: "A folder's hooks (.claude/settings*.json) and the MCP servers in its .mcp.json run with the user's rights " +
			"when Claude Code starts there; nestbox does not check them."},
	{Name: "folders_removed_sessions_stay",
		Text: "A removed folder's sessions are not archived: Claude Code has no command that archives a Remote " +
			"Control session, so they stay listed in the Claude app until archived there by hand."},
	{Name: "folders_trust_asked_again",
		Text: "After a removed folder's trust is revoked, Claude Code asks again when the user opens that path by hand."},
	{Name: "folders_home_directory",
		Text: "The home directory can be listed, but its recorded trust stays: Claude Code started there or in a " +
			"folder under it asks no trust question, and that folder's hook and environment settings take effect " +
			"at once. Everything under it, the other listed folders, the config folder and the data location, " +
			"is inside its working folder, with a sandbox in effect commands can still write the whole home " +
			"directory, and its sessions can read the login file and nestbox's stored sensitive content " +
			"with commands. It is refused where it is the file system root or cannot be listed."},
	{Name: "folders_trust_above_home",
		Text: "When the home directory, or a folder above it, is the root of the git repository that holds a listed " +
			"folder, adding that folder may record trust on or above the home directory, which Claude Code then " +
			"extends to everything under it except git repositories nested in it."},
	{Name: "folders_prewritten_answers_refused",
		Text: "If a Claude Code version stops accepting the trust or consent that nestbox writes ahead of time, the " +
			"user answers once in a terminal; status marks the folder that needs it."},
	{Name: "folders_home_trust_not_accepted",
		Text: "If a Claude Code version stops accepting the trust nestbox writes for the home directory, its " +
			"service is handled like a folder that needs a person."},
}

var migrations = []decl.Migration{
	{Version: 1, SQL: `
CREATE TABLE folders_names (
	short TEXT PRIMARY KEY,
	state TEXT NOT NULL,
	path TEXT NOT NULL DEFAULT '',
	since INTEGER NOT NULL
);
CREATE TABLE folders_host_names (
	name TEXT PRIMARY KEY,
	current INTEGER NOT NULL,
	since INTEGER NOT NULL
);
CREATE TABLE folders_trust (
	key TEXT PRIMARY KEY,
	predates INTEGER NOT NULL,
	folders TEXT NOT NULL DEFAULT '[]',
	covers_home INTEGER NOT NULL DEFAULT 0,
	revoke_failed INTEGER NOT NULL DEFAULT 0,
	since INTEGER NOT NULL
);`},
}

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Noun("folders", "The listed folders: add, remove, enable, disable, restart and expire them, and their daily record.")
	d.Key(keyHostName, keyAddWait, keyMissingCheck, keyShort, keyPath, keyState, keyExpires, keyConfigDir)
	d.Code(codeFolderMissing, codeFolderExpired, codeTrustRevokeFailed)
	d.Op(ops...)
	d.Command(commands...)
	d.Table("folders_names", "folders_host_names", "folders_trust")
	d.Migration(migrations...)
	d.Limit(limits...)
}

// asJSON is the content of a change as the kinds read it.
func asJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
