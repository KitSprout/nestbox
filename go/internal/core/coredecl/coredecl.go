// Package coredecl holds the core's own declarations: its settings keys, its
// operations, tools and commands with their arguments and replies, its tables
// and its stated limits. The core registers them; modules and tests name the
// operations and tools through these constants.
package coredecl

import (
	"encoding/json"
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// KeyChangeExpiry is how long a pending change waits for its confirmation.
var KeyChangeExpiry = settings.Duration("changes.expiry", "24h", decl.Host,
	settings.Confirm(decl.AtOnce), settings.Doc("A pending change expires after this."),
	settings.Details("A change that waits longer is marked expired and nothing is applied; ask for it again. A hand edit "+
		"that waits for your answer does not expire."),
	settings.Example("3d", "Give yourself three days to answer."))

// KeyUnattended lets programs on the host call the actions marked for it
// (decl.Op.Unattended) without a terminal.
var KeyUnattended = settings.Bool("actions.unattended", false, decl.Host, settings.Confirm(decl.Confirmed),
	settings.Doc("On: programs on this host may restart a folder, install updates and run a backup without a terminal."),
	settings.Details("For a scheduled job or a home automation: `nestbox restart` with one folder, `nestbox update run` and "+
		"`nestbox backup run`, and nothing else. A command that a session runs stays refused, but one it leaves running in "+
		"the background, whose parent has ended, counts as a program of the host."),
	settings.Example("true", "Let a scheduled job restart a folder."))

// The update keys shared by Claude Code's updates and nestbox's own, declared
// here so both modules read one key.
var (
	KeyCheckInterval = settings.Duration("update.check_interval", "24h", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(time.Minute),
		settings.Doc("Time between update checks, of Claude Code and of nestbox."),
		settings.Details("`nestbox update run` checks at once, whatever the interval."),
		settings.Example("6h", "Check four times a day."))
	KeyCheckFailedAfter = settings.Duration("update.check_failed_after", "168h", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(time.Minute),
		settings.Doc("With no successful update check this long, status carries a warning mark and an event opens."),
		settings.Details("The events are `claude_check_failed` and `nestbox_check_failed`. The versions in use keep running "+
			"meanwhile."),
		settings.Example("2d", "Be told after two days without a successful check."))
	// KeyRestart is the one switch for every restart an update causes.
	KeyRestart = settings.String("update.restart", RestartIdle, decl.Host, settings.OneOf(RestartIdle, RestartNow),
		settings.Confirm(decl.AtOnce),
		settings.Doc("After an update of Claude Code or nestbox, services restart when idle (idle) or at once, one at a time (now)."),
		settings.Details("`now` does not wait for a turn in progress. A new nestbox that needs all services stopped does not go by "+
			"this setting: once you have asked for it, they all stop together, at once."),
		settings.Example("now", "Move the services to a new version without waiting."))
)

// Reserved keys, of one-shot runs, summaries and timed triggers, which nestbox does not
// have, and of who starts it at boot, which nothing else can do yet: each is declared, has no effect and is refused as reserved.
var (
	KeyRunsTimeout = settings.Duration("runs.timeout", "10m", decl.Host, settings.Confirm(decl.AtOnce),
		settings.Reserved("nestbox has no one-shot runs; setting it is refused"),
		settings.Doc("The time cap of a one-shot run."))
	KeyRunsMaxCost = settings.Float("runs.max_cost_usd", 1, decl.Host, settings.Confirm(decl.AtOnce),
		settings.Reserved("nestbox has no one-shot runs; setting it is refused"),
		settings.Doc("The cost cap of a one-shot run, in US dollars."))
	KeyRunsPerFolder = settings.Int("runs.per_folder", 1, decl.Host, settings.Confirm(decl.AtOnce),
		settings.Reserved("nestbox has no one-shot runs; setting it is refused"),
		settings.Doc("How many one-shot runs a folder has at a time."))
	KeySummariesWhen = settings.String("summaries.when", "off", decl.Host, settings.Confirm(decl.AtOnce),
		settings.Reserved("nestbox makes no summaries; setting it is refused"),
		settings.Doc("When sessions are summarized."))
	KeySummariesMaxCost = settings.Float("summaries.max_cost_usd", 1, decl.Host, settings.Confirm(decl.AtOnce),
		settings.Reserved("nestbox makes no summaries; setting it is refused"),
		settings.Doc("The cost cap of all summaries of a day, in US dollars."))
	KeyStartAtBoot = settings.String("provider.start_at_boot", "nestbox", decl.Host, settings.Confirm(decl.AtOnce),
		settings.Reserved("nothing but nestbox can do it yet; setting it is refused"),
		settings.Doc("Who starts the services when the computer starts."))
	KeySchedule = settings.Items("rules.schedule", []any{}, decl.Rules,
		settings.Reserved("nestbox has no timed triggers; setting it is refused"),
		settings.Doc("The [[schedule]] tables: timed triggers, each naming a folder and a task."))
)

// The values of KeyRestart.
const (
	RestartIdle = "idle"
	RestartNow  = "now"
)

// Operation names of the core.
const (
	OpPropose  = "changes_propose"
	OpConfirm  = "changes_confirm"
	OpReject   = "changes_reject"
	OpRevert   = change.KindRevert
	OpDisplay  = "changes_statement"
	OpList     = "changes_list"
	OpShow     = "changes_show"
	OpStatus   = "changes_status"
	OpUpdate   = "update_show"
	OpUpdateNw = "update_run"
	OpToolCall = "tool_call"
	OpSignal   = "hook_signal"
	OpQuestion = "hook_confirm"
)

// Tool names of the core.
const (
	ToolPropose     = "changes_propose"
	ToolConfirm     = "changes_confirm"
	ToolReject      = "changes_reject"
	ToolCheckUpdate = "update_run"
)

// ToolsNamedSince is the first version whose tools have the names of their
// commands.
const ToolsNamedSince = "0.5.0"

// FormerTools are the tools that had another name up to 0.4, by that name: a
// permission rule of the user's can still hold it.
var FormerTools = map[string]string{
	"backup_now":        "backup_run",
	"check_update":      ToolCheckUpdate,
	"propose_change":    ToolPropose,
	"confirm_change":    ToolConfirm,
	"reject_change":     ToolReject,
	"event_ack":         "events_ack",
	"list_sessions":     "sessions_list",
	"search_sessions":   "sessions_list",
	"renew_login_start": "login_renew",
	"renew_login_code":  "login_renew_code",
	"restart_folder":    "folder_restart",
	"send":              "inbox_send",
	"reply":             "inbox_reply",
	"sent_status":       "inbox_sent_status",
	"show_settings":     "settings_show",
	"status":            "status_show",
	"usage":             "usage_show",
}

// SignalArgs are the arguments of a hook signal. ID is the hook's own id
// for it, which a spooled copy of the same signal carries too, and T when the hook
// began, which an earlier plugin does not say.
type SignalArgs struct {
	Event   string          `json:"event"`
	ID      string          `json:"id,omitempty"`
	T       time.Time       `json:"t,omitzero"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// SignalReply acknowledges a hook signal. Tells says, at the end of a turn, that
// there may be something to show the user, which the hook then asks for.
type SignalReply struct {
	Tells bool `json:"tells,omitempty"`
}

// ToolCallArgs are the arguments of a tool call.
type ToolCallArgs struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

// UpdatePart is one module's answer to an update request.
type UpdatePart struct {
	Module string `json:"module"`
	Text   string `json:"text"`
	// Key and State, when the module has them, are the part's stable
	// fields: the name it goes by in the JSON form and what it holds.
	Key   string `json:"key,omitempty"`
	State any    `json:"state,omitempty"`
	// Row, when the module has one, is the part as a row of the update
	// table; the JSON form of the command gives State instead.
	Row *UpdateRow `json:"row,omitempty"`
}

// UpdateRow is one program in the update table.
type UpdateRow struct {
	Program   string    `json:"program"`
	Version   string    `json:"version"`
	Channel   string    `json:"channel,omitempty"`
	Mode      string    `json:"mode"`
	LastCheck time.Time `json:"last_check,omitzero"`
	// State is how its updates stand, a few words.
	State string `json:"state"`
}

// UpdateArgs are the options of update_run, for the updates it starts or
// finds waiting.
type UpdateArgs struct {
	Now     bool `json:"now,omitempty"`      // do not wait for idle, as update.restart now
	NoTrial bool `json:"no_trial,omitempty"` // as update.trial 0
}

// UpdateReply is the answer of version_show and update_run.
type UpdateReply struct {
	Parts []UpdatePart `json:"parts"`
}

var ops = []decl.Op{
	{Name: OpPropose, Kind: decl.Change, Args: change.ProposeArgs{}, Reply: change.Proposed{},
		Doc: "Propose a nestbox change, of any kind that a session can ask for."},
	{Name: OpConfirm, Kind: decl.Change, Args: change.ConfirmArgs{}, Reply: change.StateReply{},
		Doc: "Confirm a pending change: from the session that asked for it, or one of the entry, with its text, which Claude Code's question showed, from a terminal after the yes."},
	{Name: OpReject, Kind: decl.Change, Args: change.IDArgs{}, Reply: change.StateReply{},
		Doc: "Withdraw or reject a pending change."},
	{Name: OpDisplay, Kind: decl.Change, Args: change.IDArgs{}, Reply: change.Proposed{},
		Doc: "Show a pending change to a terminal that asks the yes/no question about it."},
	{Name: OpList, Kind: decl.Query, Args: change.ListArgs{}, Reply: change.ListReply{},
		Doc: "List the changes waiting for the user, or with all every recorded change, newest first."},
	{Name: OpShow, Kind: decl.Query, Args: change.IDArgs{}, Reply: change.RecordReply{},
		Doc: "Show one recorded change."},
	{Name: OpStatus, Kind: decl.Query, Args: change.StatusArgs{}, Reply: change.StateReply{},
		Doc: "Read a change's state, as recorded, without asking again."},
	{Name: OpUpdate, Kind: decl.Query, Args: struct{}{}, Reply: UpdateReply{},
		Doc: "Show the update state of Claude Code and nestbox as nestbox update prints it."},
	{Name: OpUpdateNw, Kind: decl.Action, Unattended: true, Args: UpdateArgs{}, Reply: UpdateReply{},
		Doc: "Check for and start updates of Claude Code and nestbox now."},
	{Name: OpToolCall, Kind: decl.ToolCall, Args: ToolCallArgs{}, Reply: json.RawMessage{},
		Doc: "Carry out one call of a session tool."},
	{Name: OpSignal, Kind: decl.HookRequest, Args: SignalArgs{}, Reply: SignalReply{},
		Doc: "Take one hook signal; it is acknowledged when it is queued."},
	{Name: OpQuestion, Kind: decl.HookRequest, Args: change.IDArgs{}, Reply: change.QuestionReply{},
		Doc: "Give the text of a pending change for the question that Claude Code asks before changes_confirm runs."},
}

// changeKinds are the revert of any change, and the kinds of what nestbox does not
// have yet.
var changeKinds = []decl.ChangeKind{
	{Name: change.KindRevert, Content: change.RevertContent{}, Session: true, Doc: "Undoes a recorded change, as a change of the same kind that names the one it undoes.",
		Confirmed: "as the change it undoes, and whenever a session asks", Undone: "by a revert of its own"},
	{Name: "schedule", Reserved: "nestbox has no timed triggers", Doc: "Sets a time at which nestbox does something by itself."},
	{Name: "run", Reserved: "nestbox has no one-shot runs", Doc: "Starts one task in a folder, without a session of yours."},
}

var tools = []decl.Tool{
	{Name: ToolPropose, Op: OpPropose, Render: change.RenderProposed, Alone: "each kind of change has a command of its own", Confirm: decl.Propose, EntryOnly: true, Group: "changes",
		Description: "Propose a nestbox change, which waits until the user says yes to changes_confirm: settings asked for together are one change of the kind settings, " +
			"with one question, and undoing a change is one of the kind change_revert.", Proposes: true},
	{Name: ToolConfirm, Op: OpConfirm, Command: "changes confirm", Confirm: decl.Asks, OwnOnly: true, Group: "changes",
		Description: "Confirm a pending nestbox change by its id: Claude Code shows the user the change and asks, " +
			"so call it at once, without asking them first; outside the entry it takes only what this session asked for with inbox_subscribe or " +
			"inbox_unsubscribe; status shows when an added folder's service is online.",
		Schema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},` +
			`"change":{"type":"string","description":"Leave it out: nestbox puts in the change's text."},` +
			`"details":{"type":"string","description":"As change."}},"required":["id"]}`)},
	{Name: ToolReject, Op: OpReject, Command: "changes reject", Confirm: decl.NoConfirm, OwnOnly: true, Group: "changes",
		Description: "Withdraw or reject a pending nestbox change by its id, outside the entry only one that this session asked for.",
		Schema:      json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`)},
	{Name: ToolCheckUpdate, Op: OpUpdateNw, Command: "update run", Confirm: decl.NoConfirm, Group: "update",
		Description: "Check for and start updates of Claude Code and nestbox now; a new nestbox is switched to at once, which restarts every " +
			"service, the asking folder's last, and interrupts turns in progress; folders take a new Claude Code as update.restart says; results come later in status and events.",
		Schema: json.RawMessage(`{"type":"object","properties":{}}`)},
}

var commands = []decl.Command{
	{Name: "changes", JSON: change.ListReply{}, Schema: 3, TextOfReply: true, Answer: change.AnswerList,
		Verbose: []string{"rows.statement", "rows.old", "rows.new", "rows.revert_of", "rows.reverted_by", "rows.waits_for", "rows.output", "rows.diff", "rows.replaces"}, Brief: "list changes waiting for your answer",
		Examples: []decl.Example{
			{Line: "nestbox changes", Doc: "List what waits for your answer.", Output: "changes"},
			{Line: "nestbox changes --all --limit 100", Doc: "List the last 100 changes in every state."},
		},
		Details: "A change waits here when it was asked for in an entry session, or when one of nestbox's settings files " +
			"was edited by hand in a way that needs your confirmation. It expires after `changes.expiry`; one made " +
			"by a hand edit stays until you answer it.\n\n" +
			"STATE is pending, applying, applied, failed, rejected, expired or superseded (a newer change of the " +
			"same thing replaced it).",
		Synopsis: "nestbox changes [--all]", Kind: decl.CommandQuery, Op: OpList, Group: "changes",
		Help:  "List the changes waiting for your answer; --all adds the others with their state, newest first.",
		Flags: []decl.Flag{{Name: "all", Doc: "include the changes that are not pending"}},
		List: &decl.List{Rows: "changes", Limit: ListRows, CutWith: []string{"all"}, Empty: "No pending changes.", EmptyFiltered: "No changes are recorded.",
			Footer:     decl.Hint{Text: "To answer one: {do}", Command: "changes confirm", Args: []decl.HintArg{{Name: "id", Value: "<id>"}}},
			FooterWhen: map[string]string{"state": "pending"},
			Columns: []decl.Column{{Head: "ID", Field: "id"}, {Head: "STATE", Field: "state"}, {Head: "FOLDER", Field: "folder"},
				{Head: "DESCRIPTION", Field: "what", Sentence: true, Note: "reverted_by", NoteLabel: "reverted by"},
				{Head: "FROM", Field: "source", Key: true}}}},
	{Name: "changes show", JSON: change.RecordReply{}, Schema: 3, Answer: change.AnswerRecord, Brief: "show one change and its state",
		Examples: []decl.Example{
			{Line: "nestbox changes show chg-7K3M", Doc: "See what a change does, who asked for it, when it takes effect and its state."},
		},
		Synopsis: "nestbox changes show <id>", Kind: decl.CommandQuery, Op: OpShow,
		Group: "changes", Help: "Show one recorded change and its state.", Render: renderJSON},
	{Name: "changes confirm", JSON: change.Changed{}, Schema: 2, Answer: change.AnswerChanged, TextOfReply: true, Brief: "confirm a pending change",
		Examples: []decl.Example{
			{Line: "nestbox changes confirm chg-7K3M", Doc: "Read a pending change and apply it by answering y.", Output: "changes-confirm"},
		},
		Details:  "Any answer but yes leaves the change pending; `nestbox changes reject` ends it.",
		Synopsis: "nestbox changes confirm <id>", Kind: decl.CommandConfirm, Op: OpConfirm,
		Group: "changes", Render: change.RenderState,
		Help: "Show a pending change and confirm it when you answer yes."},
	{Name: "changes reject", JSON: change.Changed{}, Schema: 2, Answer: change.AnswerChanged, TextOfReply: true, Brief: "reject a pending change, or end a stalled one",
		Examples: []decl.Example{
			{Line: "nestbox changes reject chg-7K3M", Doc: "Turn a pending change down, so that nothing is applied."},
		},
		Details: "A confirmed change that keeps failing to apply is ended the same way: it is not tried again, and the " +
			"steps already made stay.",
		Synopsis: "nestbox changes reject <id>", Kind: decl.CommandConfirm, Op: OpReject,
		Group: "changes", Help: "Reject a pending change.", Render: change.RenderState},
	{Name: "changes revert", JSON: change.Changed{}, Schema: 2, Answer: change.AnswerChanged, TextOfReply: true, Brief: "undo a recorded change",
		Examples: []decl.Example{
			{Line: "nestbox changes revert chg-7K3M", Doc: "Put back what an applied change replaced."},
		},
		Details: "Settings, Claude Code settings, what was chosen for an extension, an extension's update while the version before is kept, expiries, enabling or disabling a folder and an earlier undoing can be undone. Adding or " +
			"removing a folder or an extension, a restore and a deletion cannot: add or remove it again instead.\n\n" +
			"Undoing is a change of its own: it asks first where the original did, and is recorded with the id of " +
			"the change it undoes. In an entry session Claude can propose it too, and it always asks you.",
		Synopsis: "nestbox changes revert <id>", Kind: decl.CommandChange, Op: OpRevert,
		Group: "changes", Help: "Undo a recorded change by restoring the previous version.", Render: renderJSON},
	{Name: "update", JSON: UpdateForm{}, Schema: 3, Answer: answerUpdate, TextOfReply: true, Brief: "show versions, channel and update state",
		Examples: []decl.Example{
			{Line: "nestbox update", Doc: "See which versions run and when they were last checked."},
		},
		Details: "With `update.claude` and `update.nestbox` on auto, a new version is checked for every " +
			"`update.check_interval`, verified, and taken by itself; a version that fails is rolled back. A nestbox " +
			"that needs all services stopped is taken only by `nestbox update run` and the tool update_run. Set to off, a program " +
			"changes only on `nestbox update run` or the tool update_run. The channel, latest or stable, is Claude Code's own setting `autoUpdatesChannel`.\n\n" +
			"After an update of nestbox every service comes onto the new version by itself once it is idle; " +
			"until then the folders it still waits for are named here and in `nestbox version`.",
		Synopsis: "nestbox update", Kind: decl.CommandQuery, Op: OpUpdate, Group: "update",
		Render: renderJSON, Help: "Show the versions, the channel and the update state of Claude Code and nestbox."},
	{Name: "update run", Brief: "check and update Claude Code and nestbox now",
		Examples: []decl.Example{
			{Line: "nestbox update run", Doc: "Check both programs now instead of waiting for the next check."},
			{Line: "nestbox update run --now", Doc: "Take a new Claude Code at once in every folder too, interrupting turns in progress."},
		},
		Details: "The command stays until the switch to a new nestbox begins, which goes on without it, and ends at once when there is " +
			"none; the result shows in `nestbox update`, and a problem in `nestbox events`. Its exit code is 1 when the check for " +
			"a new nestbox fails. A new nestbox is switched to at once: one folder tries it first, then every service restarts " +
			"together, that of the folder that asked last, and turns in progress are interrupted. An update that waits for idle " +
			"folders is finished at once. A new Claude Code is tried on one folder first, and every other service " +
			"moves to it once it is idle, or at once, one at a time, with `--now` or when `update.restart` is now. While a login " +
			"is renewed, a backup made or the usage read, the update moves no service but one that goes back from a version that " +
			"failed.\n\n" +
			"The command fetches and checks a new nestbox while everything runs, and names the extensions that cannot run on it " +
			"and the folders at work, whose turns are interrupted. Ctrl+C cancels the update until the switch begins, " +
			"and a restart of nestbox before that ends it. A version that needs all services stopped, as `nestbox update` then " +
			"says, is never taken by itself, only by this command and the tool update_run. When the switch does not work, the " +
			"earlier version runs again on its data as it was, and an event says why.\n\n" +
			"Before the switch the command waits for a login renewal, a backup or a usage reading, and first takes a newer Claude " +
			"Code into use where the version needs one, at once and also without `--now`. An " +
			"update that fails before the switch is told by the command and by `nestbox update`; a release or a switch that was refused, and a " +
			"new Claude Code that did not work, are recorded as events too. The exit code is 1 then, and after Ctrl+C has cancelled it. While the switch is under " +
			"way, `install` is refused with exit code 1, and `autostart on`, `autostart off` and the " +
			"commands that change extensions with exit code 4; `uninstall` waits for its end.\n\n" +
			"As JSON the answer also has, under `nestbox` once there is a new one, the version as `to`, the `extensions` that cannot run on it, the " +
			"folders interrupted as `interrupts`, the `outcome` (started, cancelled or failed) and the `code` of a failure, or `cancelled`.",
		Flags: []decl.Flag{{Name: "now", Doc: "do not wait for the folders to be idle with a new Claude Code, as with update.restart now"},
			{Name: "no-trial", Doc: "without effect: an update asked for waits for no trial"}},
		Synopsis: "nestbox update run [--now] [--no-trial]", Kind: decl.CommandAction, Op: OpUpdateNw, Group: "update",
		Render: renderUpdateRun, Help: "Check for updates of Claude Code and nestbox and install them now. The Claude Code " +
			"update mode is the setting update.claude (nestbox settings set update.claude auto|off)."},
}

// migrations create the core's tables: the recorded changes, the holds and
// the actions waiting for idle.
var migrations = []decl.Migration{
	{Version: 1, SQL: `
CREATE TABLE changes (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL,
	target TEXT NOT NULL,
	lock TEXT NOT NULL,
	content TEXT NOT NULL,
	description TEXT NOT NULL,
	description_hash TEXT NOT NULL,
	source TEXT NOT NULL,
	asked_by TEXT NOT NULL,
	needs_confirm INTEGER NOT NULL,
	state TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL DEFAULT 0,
	decided_at INTEGER NOT NULL DEFAULT 0,
	applied_at INTEGER NOT NULL DEFAULT 0,
	confirmed_by TEXT NOT NULL DEFAULT '',
	progress TEXT NOT NULL DEFAULT '',
	failures INTEGER NOT NULL DEFAULT 0,
	next_try_at INTEGER NOT NULL DEFAULT 0,
	code_shown TEXT NOT NULL DEFAULT '',
	code_tries INTEGER NOT NULL DEFAULT 0,
	old_value TEXT NOT NULL DEFAULT '',
	new_value TEXT NOT NULL DEFAULT '',
	details TEXT NOT NULL DEFAULT '{}',
	revert_of TEXT NOT NULL DEFAULT ''
);
CREATE INDEX changes_state ON changes(state);
CREATE TABLE holds (
	folder TEXT NOT NULL,
	module TEXT NOT NULL,
	reason TEXT NOT NULL,
	since INTEGER NOT NULL,
	PRIMARY KEY (folder, module, reason)
);
CREATE TABLE waits (
	folder TEXT NOT NULL,
	kind TEXT NOT NULL,
	module TEXT NOT NULL,
	name TEXT NOT NULL,
	reason TEXT NOT NULL,
	data TEXT NOT NULL DEFAULT '',
	since INTEGER NOT NULL,
	PRIMARY KEY (folder, kind, module, name)
);`},
	// A terminal asks a yes/no question about a short statement of the
	// change; no code is shown or typed.
	{Version: 2, SQL: `
ALTER TABLE changes ADD COLUMN statement TEXT NOT NULL DEFAULT '';
ALTER TABLE changes DROP COLUMN code_shown;
ALTER TABLE changes DROP COLUMN code_tries;`},
	// A change made at a terminal is from "terminal"; earlier builds wrote
	// "the terminal".
	{Version: 3, SQL: `UPDATE changes SET source = 'terminal' WHERE source = 'the terminal';`},
	// A service is named by its kind and its name; before, only the entry and
	// the folders had rows, by the folder's name.
	{Version: 4, MinReader: 2, SQL: `
CREATE TABLE holds_next (
	service_kind TEXT NOT NULL,
	service_name TEXT NOT NULL,
	module TEXT NOT NULL,
	reason TEXT NOT NULL,
	since INTEGER NOT NULL,
	PRIMARY KEY (service_kind, service_name, module, reason)
);
INSERT INTO holds_next SELECT CASE folder WHEN 'entry' THEN 'entry' ELSE 'folder' END, folder, module, reason, since FROM holds ORDER BY rowid;
DROP TABLE holds;
ALTER TABLE holds_next RENAME TO holds;
CREATE TABLE waits_next (
	service_kind TEXT NOT NULL,
	service_name TEXT NOT NULL,
	kind TEXT NOT NULL,
	module TEXT NOT NULL,
	name TEXT NOT NULL,
	reason TEXT NOT NULL,
	data TEXT NOT NULL DEFAULT '',
	since INTEGER NOT NULL,
	PRIMARY KEY (service_kind, service_name, kind, module, name)
);
INSERT INTO waits_next SELECT CASE folder WHEN 'entry' THEN 'entry' ELSE 'folder' END, folder, kind, module, name, reason, data, since FROM waits ORDER BY rowid;
DROP TABLE waits;
ALTER TABLE waits_next RENAME TO waits;`},
	// The record of each service (core/services), and which waiting restarts are the
	// user's: before, their module and their reason told that.
	{Version: 5, SQL: `
CREATE TABLE services (
	service_kind TEXT NOT NULL,
	service_name TEXT NOT NULL,
	started_at INTEGER NOT NULL,
	ended_at INTEGER NOT NULL,
	exit_code INTEGER,
	signal TEXT NOT NULL,
	asked INTEGER NOT NULL,
	restarts INTEGER NOT NULL,
	short_ends INTEGER NOT NULL,
	on_purpose INTEGER NOT NULL,
	pid INTEGER NOT NULL,
	keeper TEXT NOT NULL,
	keeper_restarts INTEGER NOT NULL,
	next_start TEXT NOT NULL,
	PRIMARY KEY (service_kind, service_name)
);
ALTER TABLE waits ADD COLUMN on_purpose INTEGER NOT NULL DEFAULT 0;
UPDATE waits SET on_purpose = 1 WHERE module = 'online' AND kind = 'restart' AND reason = 'requested' OR module = 'changes' AND kind = 'apply';`},
	// The folder of each change, which its target named in words or its content
	// holds. The column lock has the list of the change's targets since, which the
	// converter of the changes writes before this.
	{Version: 6, SQL: `
ALTER TABLE changes ADD COLUMN folder TEXT NOT NULL DEFAULT '';
UPDATE changes SET folder = CASE
	WHEN kind = 'claude_setting' THEN CASE WHEN NOT json_valid(content) THEN ''
		WHEN json_extract(content, '$.target') = 'entry' THEN 'entry'
		WHEN json_extract(content, '$.target') IN ('local', 'shared') THEN ifnull(json_extract(content, '$.folder'), '') ELSE '' END
	WHEN target LIKE 'the expiry of folder %' THEN substr(target, length('the expiry of folder ') + 1)
	WHEN target LIKE 'folder %' THEN substr(target, length('folder ') + 1)
	WHEN target = 'the entry' THEN 'entry'
	ELSE '' END;`},
	// A change has one text, its statement, and one line of what it changes. The
	// converter of the changes writes that line and the statement's hash into the two
	// columns of the text that a session was shown before, which are named so since.
	{Version: 7, MinReader: 2, SQL: `
ALTER TABLE changes RENAME COLUMN description TO what;
ALTER TABLE changes RENAME COLUMN description_hash TO statement_hash;`},
	// The lines that a change alters in the files, which its text held before; a
	// change of before has them there.
	{Version: 8, SQL: `ALTER TABLE changes ADD COLUMN diff TEXT NOT NULL DEFAULT '';`},
	// The session that asked for a change, which may confirm it in a folder too; no
	// folder's session asked for one before.
	{Version: 9, SQL: `ALTER TABLE changes ADD COLUMN asked_session TEXT NOT NULL DEFAULT '';`},
}

// limits are the stated limits of confirmation.
var limits = []decl.Limit{
	{Name: "commands_bypass_confirmation",
		Text: "Without a sandbox in effect, or where nestbox runs as root (as with its Home Assistant and Unraid service backends), a session's " +
			"commands can edit nestbox's files or pose as another caller; such an edit is held as a pending " +
			"change, and status shows the bypass mark."},
	{Name: "dontask_entry_confirms_by_terminal",
		Text: "An entry started in dontAsk mode cannot use changes_confirm, which Claude Code denies in that " +
			"mode; such an entry's changes are confirmed only at a terminal, and so is which messages come into a folder's session in that mode, asked for there."},
}

// Declare adds the core's operations, tools, commands, tables, migrations,
// keys and limits to d; the core adds its event codes.
func Declare(d *decl.Decl) {
	d.Noun("changes", "Changes to settings and folders, and their confirmation.")
	d.Noun("update", "Versions of Claude Code and nestbox, and updating them.")
	d.Op(ops...)
	d.ChangeKind(changeKinds...)
	d.Tool(tools...)
	d.Command(commands...)
	d.Table("changes", "holds", "waits", "services")
	d.Migration(migrations...)
	d.Converter(convertServices)
	d.Key(KeyUnattended, KeyChangeExpiry, KeyCheckInterval, KeyCheckFailedAfter, KeyRestart,
		KeyRunsTimeout, KeyRunsMaxCost, KeyRunsPerFolder, KeySummariesWhen, KeySummariesMaxCost, KeyStartAtBoot, KeySchedule)
	d.Limit(limits...)
}

// renderJSON prints a reply as indented JSON; the command-line front end
// gives the core's commands their text form.
func renderJSON(reply json.RawMessage, out decl.Out) error {
	var v any
	if err := json.Unmarshal(reply, &v); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	out.Verbatim(string(b))
	return nil
}
