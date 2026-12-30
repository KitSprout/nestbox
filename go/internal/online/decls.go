package online

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// Name is the module's name; its table is prefixed with it.
const Name = "online"

// Settings keys of keeping folders online.
var (
	keyRestartAfter = settings.Duration("online.restart_after", "180s", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(time.Second),
		settings.Doc("A service unreachable this long while the probe of the backend succeeds is restarted once idle."),
		settings.Details("The probe tells a broken service from a lost network. After a lost network `online.recovery_grace` "+
			"counts instead."),
		settings.Example("10m", "Give a service ten minutes to reconnect by itself."))
	keyProbeInterval = settings.Duration("online.probe_interval", "60s", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(time.Second),
		settings.Doc("The time between two probes of the backend."),
		settings.Details("The backend is Anthropic's side of Remote Control. A shorter time notices a lost or returned "+
			"network sooner."),
		settings.Example("30s", "Probe twice a minute."))
	keyRecoveryGrace = settings.Duration("online.recovery_grace", "60s", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(time.Second),
		settings.Doc("A service not online this long after the network returns is restarted once idle."),
		settings.Example("3m", "Give services three minutes to reconnect after the network returns."))
	keyDownEventAfter = settings.Duration("online.down_event_after", "15m", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(time.Second),
		settings.Doc("A folder down this long gets one folder_down event."),
		settings.Details("nestbox keeps restarting the folder all the while; this decides only when the event is recorded."),
		settings.Example("5m", "Be told after five minutes."))
	keyHistory = settings.Bool("folders.history", true, decl.Host,
		settings.Confirm(decl.AtOnce),
		settings.Doc("Keep one row per folder and local day (restarts, time not online and Claude Code versions), and one for each change of a folder's state."),
		settings.Details("`nestbox folders history` shows the days and `nestbox folders states` the changes."),
		settings.Example("false", "Keep neither record."))
	keyHistoryRetention = settings.DurationOrOff("folders.history_retention", "2160h", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(24*time.Hour),
		settings.Doc("The rows of the daily and the state record are deleted after this; off keeps them."),
		settings.Example("365d", "Keep both records for a year."))
)

// formOutput is the wording of folder_down that quotes the last line its
// last run printed.
// Wordings of folder_down beside the plain one: a run that ended by itself
// with its last line of output, one that ended without output, and a
// running service that waits for the network before it is restarted.
const (
	formOutput   = "output"
	formNoOutput = "no_output"
	formNetwork  = "network"
)

// seeLog is where to look when a folder stays down.
const seeLog = "If it stays so, see 'nestbox logs --folder {folder}'."

// Event codes of keeping folders online. folder_needs_action is shared and
// defined by the events package.
var (
	codeFolderDown = events.Define("folder_down", events.Action, events.PerFolder(), events.Brief("down: {how}"),
		events.Says("", "Not online since {since:time} ({how}); nestbox keeps restarting it.", seeLog),
		events.Says(formOutput, "Not online since {since:time} ({how}, last output \"{output}\"); nestbox keeps restarting it.", seeLog),
		events.Says(formNoOutput, "Not online since {since:time} ({how}, no output); nestbox keeps restarting it.", seeLog),
		events.Says(formNetwork, "Not online since {since:time} (no network); nestbox restarts it once the network is back.", ""),
		events.Doc("A folder has not been online for longer than online.down_event_after; nestbox keeps trying, and the event closes once it is online again."))
	codeFolderRecovered = events.Define("folder_recovered", events.Record, events.PerFolder(), events.Brief("back online"),
		events.Says("", "Online again.", ""),
		events.Doc("A folder that was down is online again."))
	codeFolderNewComputer = events.Define("folder_new_computer", events.Action, events.PerFolder(), events.Brief("new computer"),
		events.Says("", "The service registered as a different computer; its earlier sessions stay under the old one in the app.",
			"Archive them there if they are not wanted, then acknowledge this."),
		events.Doc("A folder's service registered as a different computer; its old sessions stay under the old one in the app and the new one starts empty. Archive the old ones in the Claude app if they are not wanted; it closes when acknowledged or when the folder is removed."))
	codeFirstEnableDone = events.Define("first_enable_done", events.Record, events.Brief("setup complete"),
		events.Says("", "Setup complete.", ""),
		events.Doc("Setup is complete: the host entry is online for the first time."))
)

// OpRestart is the operation that restarts a folder's service.
const OpRestart = "folder_restart"

// ToolRestart is the session tool of OpRestart.
const ToolRestart = "folder_restart"

// RestartArgs are the arguments of OpRestart. A session's tool call
// without a short name restarts its own folder.
type RestartArgs struct {
	// Folder is a folder's short name; "all" in a tool call, as All on the
	// command line, restarts the warden and then every enabled folder.
	Folder string `json:"folder,omitempty"`
	Now    bool   `json:"now,omitempty"`
	All    bool   `json:"all,omitempty"`
}

// RestartReply says what was ordered.
type RestartReply struct {
	Short   string `json:"short"`
	Now     bool   `json:"now"`
	Waiting bool   `json:"waiting"` // the restart waits for the folder to be idle
	// Unshown are the folders, of those that wait, that a session keeps busy which
	// no list shows, since it is of another account than the one in use.
	Unshown []string `json:"unshown,omitempty"`
	All     bool     `json:"all,omitempty"`
	Folders int      `json:"folders,omitempty"` // with All: the folders whose services restart
	// EndsJob is set with All when a login renewal waiting for its code or a
	// running backup is under way: the warden's restart ends it.
	EndsJob bool `json:"ends_job,omitempty"`
}

// Text is the reply as a sentence.
func (r RestartReply) Text() string {
	if r.All {
		text := fmt.Sprintf("%d %s %s restarting.\n", r.Folders, plural(r.Folders, "folder", "folders"), plural(r.Folders, "is", "are"))
		if !r.Now {
			text = fmt.Sprintf("%d %s will restart when idle.\n", r.Folders, plural(r.Folders, "folder", "folders"))
		}
		if len(r.Unshown) > 0 {
			text += r.unshown() + "\n"
		}
		if r.EndsJob {
			text += "A login renewal or a backup is under way; restarting nestbox's background process ends it.\n"
		}
		return text
	}
	if r.Waiting {
		text := fmt.Sprintf("%s restarts once it is idle.\n", r.Short)
		if len(r.Unshown) > 0 {
			text += r.unshown() + "\n"
		}
		return text
	}
	return fmt.Sprintf("%s is restarting.\n", r.Short)
}

// unshown says what no list shows of a restart that waits, and the way round it.
func (r RestartReply) unshown() string {
	if len(r.Unshown) == 1 {
		return fmt.Sprintf("%s is busy with a session of another account, which is not listed. To restart it now and interrupt that session: nestbox restart %[1]s --now", r.Unshown[0])
	}
	return textfmt.And(r.Unshown) + " are busy with sessions of another account, which are not listed. To restart every folder now, which interrupts what runs there: nestbox restart --all --now"
}

// restartForm is the answer of nestbox restart --json.
type restartForm struct {
	Message string `json:"message" doc:"what is true now, as a person reads it"`
	Folder  string `json:"folder" doc:"the folder whose service restarts; null for all of them" is:"text or null"`
	All     bool   `json:"all" doc:"whether every folder's service restarts"`
	Folders *int   `json:"folders" doc:"with all, how many restart; null for one folder"`
	Now     bool   `json:"now" doc:"whether it was asked for at once"`
	Waiting bool   `json:"waiting" doc:"whether it waits for the folder, or with all for each of them, to be idle"`
	EndsJob bool   `json:"ends_job" doc:"whether a login renewal or a backup under way ends with it"`
}

func answerRestart(reply json.RawMessage, _ bool) (any, error) {
	var r RestartReply
	err := json.Unmarshal(reply, &r)
	folder, waiting := r.Short, r.Waiting
	var folders *int
	if r.All {
		folder, waiting, folders = "", !r.Now, &r.Folders
	}
	return restartForm{strings.Join(strings.Fields(r.Text()), " "), folder, r.All, folders, r.Now, waiting, r.EndsJob}, err
}

func renderRestart(reply json.RawMessage, out decl.Out) error {
	var r RestartReply
	if err := json.Unmarshal(reply, &r); err != nil {
		return err
	}
	out.Line(0, 2, r.Text())
	return nil
}

var limits = []decl.Limit{
	{Name: "online_no_network", Text: "Without a network no folder is online; status shows unreachable."},
	{Name: "online_slow_retry",
		Text: "A folder that keeps failing with no known cause is retried every five minutes; it is then not back " +
			"within five minutes of the cause clearing."},
	{Name: "online_unseen_failures",
		Text: "Failures only session heartbeats show, a cut on a service with no session, a gap on the " +
			"phone's side, a service with a running turn and a service whose hook program is not running are not " +
			"guaranteed back within five minutes."},
	{Name: "online_new_computer_after_long_stop",
		Text: "A service stopped for 30 days or more may come back as a new computer in the app."},
	{Name: "online_old_sessions_after_four_hours",
		Text: "A folder down for more than about four hours keeps its old sessions, but they cannot be continued."},
}

var migrations = []decl.Migration{
	{Version: 1, SQL: `
CREATE TABLE online_runtime (
	folder TEXT PRIMARY KEY,
	state TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	version TEXT NOT NULL DEFAULT '',
	last_restart_at INTEGER NOT NULL DEFAULT 0,
	last_restart_reason TEXT NOT NULL DEFAULT '',
	last_restart_by TEXT NOT NULL DEFAULT '',
	env_id TEXT NOT NULL DEFAULT '',
	seen INTEGER NOT NULL DEFAULT 0,
	new_computer INTEGER NOT NULL DEFAULT 0,
	first_enable_done INTEGER NOT NULL DEFAULT 0
);`},
	// The limited mark of the verdict, and a restart ordered and not yet
	// carried out, so both survive a warden restart.
	{Version: 2, SQL: `
ALTER TABLE online_runtime ADD COLUMN limited INTEGER NOT NULL DEFAULT 0;
ALTER TABLE online_runtime ADD COLUMN pending TEXT NOT NULL DEFAULT '';
ALTER TABLE online_runtime ADD COLUMN pending_by TEXT NOT NULL DEFAULT '';`},
	// The run the recorded verdict was judged for: a later warden takes the
	// verdict up only for that run.
	{Version: 3, SQL: `
ALTER TABLE online_runtime ADD COLUMN pid INTEGER NOT NULL DEFAULT 0;`},
	// The daily record: per folder and local day, with the day's bounds so a
	// query and the retention need no time zone, and the time up to which a
	// folder was last accounted (0 while it is closed: disabled, or the
	// record is off). offline_ms and unobserved_ms are of the versions that
	// added the times up here; they are read for the days before the state
	// record and written no more.
	{Version: 4, SQL: `
CREATE TABLE online_daily (
	folder TEXT NOT NULL,
	day TEXT NOT NULL,
	day_start INTEGER NOT NULL,
	day_end INTEGER NOT NULL,
	restarts INTEGER NOT NULL DEFAULT 0,
	unplanned INTEGER NOT NULL DEFAULT 0,
	offline_ms INTEGER NOT NULL DEFAULT 0,
	unobserved_ms INTEGER NOT NULL DEFAULT 0,
	versions TEXT NOT NULL DEFAULT '[]',
	flushed_at INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (folder, day)
);
CREATE INDEX online_daily_start ON online_daily (day_start);`},
	// Since when the recorded run has been cut off from the backend, so a
	// warden restart does not start the count again.
	{Version: 5, SQL: `
ALTER TABLE online_runtime ADD COLUMN cut_from INTEGER NOT NULL DEFAULT 0;`},
	// The state record: a row where a folder's state begins, which holds
	// until the folder's next row.
	{Version: 6, SQL: `
CREATE TABLE online_states (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	folder TEXT NOT NULL,
	at INTEGER NOT NULL,
	state TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX online_states_folder ON online_states (folder, id);`},
	// A day's times are worked out from the state record, which is read for
	// those days alone.
	{Version: 7, SQL: `
CREATE INDEX online_states_at ON online_states (folder, at);`},
	// The account that the recorded run was started under, as the hash of its
	// organisation; empty while it is not known. account_waits: the read of the
	// login that tells it is still to come. A run of before these columns has
	// neither, and its account is never known.
	{Version: 8, SQL: `
ALTER TABLE online_runtime ADD COLUMN organization TEXT NOT NULL DEFAULT '';
ALTER TABLE online_runtime ADD COLUMN account_waits INTEGER NOT NULL DEFAULT 0;`},
}

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Key(keyRestartAfter, keyProbeInterval, keyRecoveryGrace, keyDownEventAfter, keyHistory, keyHistoryRetention)
	d.Code(codeFolderDown, codeFolderRecovered, codeFolderNewComputer, codeFirstEnableDone)
	d.Op(decl.Op{Name: OpRestart, Kind: decl.Action, Unattended: true, Args: RestartArgs{}, Reply: RestartReply{},
		Doc: "Restart a folder's service once the folder is idle, or at once; recorded with the time and who asked. With all, the warden restarts first, which stops no service, then every enabled folder's service. A session's tool call gets the answer as text."})
	d.Tool(decl.Tool{Name: ToolRestart, Op: OpRestart, Command: "restart", Confirm: decl.NoConfirm, Group: "folders",
		Description: "Restart a folder's service, by default this session's folder, once it is idle or at once with now; with all, restarts the warden, then every folder's service, this session's folder last.",
		Schema:      json.RawMessage(`{"type":"object","properties":{"folder":{"type":"string"},"now":{"type":"boolean"},"all":{"type":"boolean"}}}`)})
	d.Command(decl.Command{Name: "restart", JSON: restartForm{}, Schema: 2, Answer: answerRestart, TextOfReply: true, Brief: "restart a folder's service",
		Examples: []decl.Example{
			{Line: "nestbox restart journal", Doc: "Restart a folder's service once the folder is idle.", Output: "restart"},
			{Line: "nestbox restart journal --now", Doc: "Restart it at once, in the middle of a turn if need be."},
			{Line: "nestbox restart --all", Doc: "Restart nestbox's background process, then every folder once it is idle."},
		},
		Details: "The command does not wait: for a busy folder the restart follows later by itself. A disabled folder is " +
			"not restarted; enable it instead.",
		Synopsis: "nestbox restart <name> | --all [--now]", Kind: decl.CommandAction,
		ArgFields: map[string]string{"name": "folder"},
		Op:        OpRestart, Group: "folders", Render: renderRestart,
		Help: "Restart a folder's service once the folder is idle, or at once with --now; --all first restarts nestbox's " +
			"background process (the warden), which stops no service, then every enabled folder's service.",
		Flags: []decl.Flag{{Name: "all", Doc: "restart nestbox's background process, then every enabled folder's service"},
			{Name: "now", Doc: "restart at once, not when the folder is idle"}}})
	d.Op(decl.Op{Name: OpHistory, Kind: decl.Query, Args: HistoryArgs{}, Reply: HistoryReply{},
		Doc: "List the daily record per folder, newest first: restarts, those not planned, time not online, time not observed and Claude Code versions."})
	d.Tool(decl.Tool{Name: ToolHistory, Op: OpHistory, Command: "folders history", Confirm: decl.NoConfirm, Group: "folders",
		Description: "List the daily record per folder, newest first, optionally by folder, since, until and limit.",
		Schema: json.RawMessage(`{"type":"object","properties":{"folder":{"type":"string"},"since":{"type":"string"},` +
			`"until":{"type":"string"},"limit":{"type":"integer"}}}`)})
	d.Command(decl.Command{Name: "folders history", JSON: HistoryReply{}, Schema: 3, Brief: "list the daily record per folder",
		Examples: []decl.Example{
			{Line: "nestbox folders history --folder journal --since 7d", Doc: "See how a folder did in the last seven days."},
			{Line: "nestbox folders history --since 2026-12-01 --limit 0", Doc: "List every day since a date, for every folder."},
		},
		Details: "UNPLANNED counts the restarts after the service ended by itself or could not be reached, but not those while Claude Code refused the folder for some minutes, as it does after a change of how the service starts. OFFLINE is the " +
			"time the folder was not online; UNOBSERVED is the time nestbox or the host was not running, " +
			"or the record was off, counted apart from it.\n\n" +
			"A day is kept for `folders.history_retention`, and `folders.history` turns the record off.",
		Kind: decl.CommandQuery, Op: OpHistory, Group: "folders",
		Synopsis: "nestbox folders history [--folder <name>] [--since <time>] [--until <time>]",
		Help:     "List the daily record per folder, newest first; " + coredecl.RowsText + " rows unless --limit says otherwise.",
		Flags: []decl.Flag{
			{Name: "folder", Value: "name", Doc: "only this folder"},
			{Name: "since", Value: "time", Doc: "only days from this time or this long ago"},
			{Name: "until", Value: "time", Doc: "only days up to this time or this long ago"}},
		List: &decl.List{Rows: "days", Limit: coredecl.ListRows, LimitArg: true, Key: "folder", Empty: "No daily record matches.",
			Columns: []decl.Column{{Head: "DAY", Field: "day"}, {Head: "FOLDER", Field: "folder", Key: true},
				{Head: "RESTARTS", Field: "restarts"}, {Head: "UNPLANNED", Field: "unplanned_restarts"},
				{Head: "OFFLINE", Field: "offline_seconds", Seconds: true},
				{Head: "UNOBSERVED", Field: "unobserved_seconds", Seconds: true},
				{Head: "VERSIONS", Field: "versions"}}}})
	d.Op(decl.Op{Name: OpStates, Kind: decl.Query, Args: StatesArgs{}, Reply: StatesReply{},
		Doc: "List when each folder's state changed, newest first: the state, its reason, from when and until when; a time nobody watched is listed as unobserved."})
	d.Command(decl.Command{Name: "folders states", JSON: StatesReply{}, Schema: 3, Brief: "list when folders came online or went offline",
		Examples: []decl.Example{
			{Line: "nestbox folders states --folder journal --since 7d", Doc: "See when a folder was offline in the last seven days, and why."},
			{Line: "nestbox folders states --since 2026-12-01 --limit 0 --json", Doc: "Give a program every change since a date."},
		},
		Details: "Each row is a stretch of one folder in one state, up to the folder's next row; UNTIL is empty for the " +
			"state now. STATE is as `nestbox status` shows it, or `unobserved` while the host or nestbox was not running " +
			"for more than three minutes or the record was off, or `removed` once the folder was taken off the list.\n\n" +
			"The record is kept with the daily one: for `folders.history_retention`, and while `folders.history` is on.",
		Kind: decl.CommandQuery, Op: OpStates, Group: "folders",
		Synopsis: "nestbox folders states [--folder <name>] [--since <time>] [--until <time>]",
		Help:     "List when each folder came online, went offline or changed otherwise, newest first; " + coredecl.RowsText + " rows unless --limit says otherwise.",
		Flags: []decl.Flag{
			{Name: "folder", Value: "name", Doc: "only this folder"},
			{Name: "since", Value: "time", Doc: "only states that lasted into this time or this long ago"},
			{Name: "until", Value: "time", Doc: "only states that began up to this time or this long ago"}},
		List: &decl.List{Rows: "states", Limit: coredecl.ListRows, LimitArg: true, Key: "folder", Empty: "No state record matches.",
			Columns: []decl.Column{{Head: "FROM", Field: "since", Time: true}, {Head: "UNTIL", Field: "until", Time: true},
				{Head: "FOLDER", Field: "folder", Key: true}, {Head: "STATE", Field: "state"},
				{Head: "REASON", Field: "reason", Words: textfmt.StateReasons}}}})
	d.Table("online_runtime", "online_daily", "online_states")
	d.Migration(migrations...)
	d.Limit(limits...)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
