package resources

import (
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
)

// Name is the module's name.
const Name = "resources"

// Fixed values of this module.
const (
	// recheckInterval is how often free disk, free memory and the figures of
	// each folder are read.
	recheckInterval = 60 * time.Second
	// sweepInterval is the time between sweeps of the logs and what is
	// cleaned with them; one more runs at warden start.
	sweepInterval = time.Hour
	// tmpFileAge is the age from which an entry of the temporary folder is
	// deleted.
	tmpFileAge = time.Hour
	// capEventInterval is the shortest time between two log_cap_reached
	// events.
	capEventInterval = 24 * time.Hour
)

// recentlyWritten is how recently a service's log must have been written to
// count as one its writer keeps open. A service and its sessions keep
// their debug logs open, so such a file is emptied in place at the total cap
// instead of deleted, and a file nobody writes any more is deleted like any
// other once it is old.
const recentlyWritten = time.Hour

const bytesPerMB = 1 << 20

// The settings keys of the limits. Each is a cap that takes a value and can be
// turned off.
var (
	keyLogFileMB = settings.IntOrOff("limits.log_file_mb", settings.On(10), decl.Host,
		settings.Confirm(decl.AtOnce), settings.Effect(decl.Now), settings.Min(1),
		settings.Doc("Size in MB at which a log file is rotated; off: files are not rotated."),
		settings.Example("50", "Let a log file grow to 50 MB."))
	keyLogRetention = settings.DurationOrOff("limits.log_retention", "720h", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Effect(decl.Now), settings.Min(time.Hour),
		settings.Doc("Logs, closed events, change records but the last confirmed copies, and rejected settings "+
			"files are deleted after this; off: they are kept."),
		settings.Details("An event that is still open is never deleted."),
		settings.Example("90d", "Keep logs, closed events and change records for 90 days."))
	keyLogTotalMB = settings.IntOrOff("limits.log_total_mb", settings.On(500), decl.Host,
		settings.Confirm(decl.AtOnce), settings.Effect(decl.Now), settings.Min(1),
		settings.Doc("Total size in MB of all logs; the smaller of this and the share of the partition applies; off: no cap."),
		settings.Details("Over the cap the oldest log files go first, and the event `log_cap_reached` records it, at most "+
			"once a day."),
		settings.Example("200", "Let all logs together take at most 200 MB."))
	keyLogTotalPct = settings.IntOrOff("limits.log_total_partition_pct", settings.On(20), decl.Host,
		settings.Confirm(decl.AtOnce), settings.Effect(decl.Now), settings.Min(1), settings.Max(100),
		settings.Doc("Total size of all logs as a percent of the data location's partition; off: no cap."),
		settings.Details("On a small disk this cap is reached before `limits.log_total_mb`."),
		settings.Example("5", "Let the logs take at most a twentieth of the disk."))
	keyDiskFreePct = settings.IntOrOff("limits.disk_free_pct", settings.On(10), decl.Host,
		settings.Confirm(decl.AtOnce), settings.Effect(decl.Now), settings.Min(1), settings.Max(100),
		settings.Doc("Free disk in percent below which the event disk_low opens; off: not watched."),
		settings.Details("The disk is the one that holds nestbox's data. nestbox keeps running and trims its logs at once."),
		settings.Example("5", "Be told only below five percent."))
	keyMemoryFreePct = settings.IntOrOff("limits.memory_free_pct", settings.On(10), decl.Host,
		settings.Confirm(decl.AtOnce), settings.Effect(decl.Now), settings.Min(1), settings.Max(100),
		settings.Doc("Free memory in percent below which, for the window, the event memory_low opens; off: not watched."),
		settings.Details("Nothing is stopped; `nestbox status -v` shows which folder uses how much."),
		settings.Example("5", "Be told only below five percent."))
	keyMemoryWindow = settings.DurationOrOff("limits.memory_free_window", "5m", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Effect(decl.Now), settings.Min(time.Second),
		settings.Doc("How long free memory stays below limits.memory_free_pct before memory_low opens; off: at once."),
		settings.Details("A longer time leaves out short peaks, such as a build."),
		settings.Example("15m", "Be told only when memory stays low for a quarter of an hour."))
	keyLogDebug = settings.Strings("log.debug", []string{}, decl.Host,
		settings.Confirm(decl.AtOnce), settings.Effect(decl.Now),
		settings.Valid(func(sel []string) error {
			for _, s := range sel {
				if err := logx.CheckSelector(s); err != nil {
					return err
				}
			}
			return nil
		}),
		settings.Doc("Components, folder:<name> or * logged at debug level."),
		settings.Details("An item is the name of a part of nestbox such as `warden` or `keeper`, `folder:<name>`, or `*` for "+
			"everything. It stays on until you take it out; `nestbox logs --debug` does the same for a set time "+
			"and ends by itself."),
		settings.Example(`'["folder:notes"]'`, "Record one folder in more detail."))
)

// The event codes. disk_low and memory_low close when their cause is gone,
// log_cap_reached is told once and closes when shown.
var (
	codeDiskLow = events.Define("disk_low", events.Action, events.Brief("{free_pct}% free (limit {limit_pct}%)"),
		events.Says("", "Free disk {free_pct}% (limit {limit_pct}%).", "Free some space."),
		events.Doc("Free disk on the data location's partition is below limits.disk_free_pct; nestbox goes on, and the oldest logs are deleted by their caps meanwhile. It closes by itself once free disk is back above the limit."))
	codeMemoryLow = events.Define("memory_low", events.Action, events.Brief("memory {free_pct}% free (limit {limit_pct}%)"),
		events.Says("", "Free memory {free_pct}% for {window} (limit {limit_pct}%).", "Close sessions or programs you do not use."),
		events.Doc("Free memory has been below limits.memory_free_pct for limits.memory_free_window; nothing is stopped, and nestbox status -v shows each folder's memory use. It closes by itself once free memory is back above the limit."))
	codeLogCapReached = events.Define("log_cap_reached", events.Record, events.Brief("log cap reached"),
		events.Says("", "The logs reached their total cap; the oldest {deleted} files were deleted and {emptied} emptied.", ""),
		events.Doc("The logs reached their total cap and the oldest files were deleted; told at most once a day."))
)

// OpLogs is the operation behind the debug switch of nestbox logs.
const OpLogs = "logs"

// DebugArgs turn debug records on: for the selector (a component,
// folder:<name> or *) and for a time, such as "10m".
type DebugArgs struct {
	Selector string `json:"selector"`
	For      string `json:"for"`
}

// DebugReply says what the switch now is.
type DebugReply struct {
	Selector string    `json:"selector"`
	Until    time.Time `json:"until"`
	// Active lists every switch in effect.
	Active []ipc.DebugSelector `json:"active"`
}

// Declare lists the module's keys, event codes and operation.
func (*Module) Declare(d *decl.Decl) {
	d.Noun("logs", "The logs and the debug switch.")
	d.Noun("diag", "Timings and the report archive for a bug report.")
	d.Key(keyLogFileMB, keyLogRetention, keyLogTotalMB, keyLogTotalPct, keyDiskFreePct, keyMemoryFreePct,
		keyMemoryWindow, keyLogDebug)
	d.Code(codeDiskLow, codeMemoryLow, codeLogCapReached)
	d.Op(decl.Op{Name: OpLogs, Kind: decl.Query, Args: DebugArgs{}, Reply: DebugReply{},
		Doc: "Turn debug records on for a selector for a time, beside the log.debug setting; unconfirmed. " +
			"Reading the logs needs no warden and is the command line's own."})
	d.Command(commands...)
}

// commands are the diagnostic commands. Those that read the data location
// (logs without --debug, diag perf, diag bundle) are run by the command line
// itself, which needs no warden; logs --debug calls OpLogs.
var commands = []decl.Command{
	{Name: "logs", JSON: logx.RecordForm{}, JSONLines: true, Brief: "show log records",
		Examples: []decl.Example{
			{Line: "nestbox logs", Doc: "Show the newest 100 records."},
			{Line: "nestbox logs --level warn --since 2h", Doc: "Show the warnings and errors of the last two hours."},
			{Line: `nestbox logs --folder notes --since "2026-12-12 14:00"`, Doc: "Show a folder's records from a time on."},
			{Line: "nestbox logs --debug folder:notes --for 10m", Doc: "Record a folder in more detail for ten minutes."},
		},
		Details: "`--since` takes a time, or a duration such as `90m`, `48h` or `7d`. `--debug` and `--for` go " +
			"together and take no other option. The records of one request share a `cid`, so `--cid` follows a " +
			"request through the logs.",
		JSONNote: "One object for each record, on a line of its own, the oldest first; nothing is printed when no record " +
			"matches. A record has its version in `v` in place of `schema`, so name `v` in `--fields` to keep it. Its other fields are details of what it " +
			"tells and may change. How many records the limit left out is said on standard error. With `--debug` the " +
			"answer is another, which is not listed here.",
		Kind: decl.CommandQuery, Op: OpLogs, Group: "logs",
		Synopsis: "nestbox logs [--comp <name>] [--folder <name>] [--level <level>] [--since <time>] [--limit <n>] [--cid <id>] " +
			"[--debug <selector> --for <duration>]",
		Help: "Show the logs, one line for each record, oldest first, read from the files without the warden. " +
			"--comp, --folder, --level (that level and above), --since (a duration back " +
			"such as 2h, or a time) and --cid select records; without --since or --limit the newest 100 are shown, and timing records only with --comp. " +
			"--debug turns debug records on for a component, " +
			"folder:<name> or * for the time given with --for, beside the log.debug setting.",
		Flags: []decl.Flag{{Name: "comp", Value: "name", Doc: "only this component"},
			{Name: "folder", Value: "name", Doc: "only this folder"},
			{Name: "level", Value: "level", Doc: "this level and above: debug, info, warn, error"},
			{Name: "since", Value: "time", Doc: "records from a duration ago, or from a time"},
			{Name: "limit", Value: "n", Doc: "the newest n records; 0 shows all; without it the newest 100, or all with --since"},
			{Name: "cid", Value: "id", Doc: "records of one correlation id"},
			{Name: "debug", Value: "selector", Doc: "turn debug records on for a component, folder:<name> or *"},
			{Name: "for", Value: "duration", Doc: "how long the debug switch stays on, such as 10m"}}},
	{Name: "diag perf", Brief: "show request timings",
		Examples: []decl.Example{
			{Line: "nestbox diag perf --since 24h", Doc: "See how fast nestbox answered its requests in the last day."},
		},
		Details: "It reads the log files, so it works while nestbox is stopped and goes back as far as the logs are kept " +
			"(`limits.log_retention`). A request is what a command, a tool or a hook asks nestbox; the time is nestbox's own, " +
			"without the start of the program that asked. `--since` takes a duration such as `90m`, `48h` or `7d`, or a time such as " +
			"`2026-12-12 14:00`.",
		Kind: decl.CommandQuery, Group: "diag", Synopsis: "nestbox diag perf [--since <duration>] [--op <name>]",
		Help: "Show, from the timing records of the logs, how often nestbox answered each kind of request, how often it " +
			"failed, and the p50, p95, p99 and maximum time the answer took, the kind with the highest p95 first.",
		Flags: []decl.Flag{{Name: "since", Value: "duration", Doc: "only records from this long ago, or from a time"},
			{Name: "op", Value: "name", Doc: "only this kind of request, as the first column names it, such as status"}}},
	{Name: "diag bundle", Brief: "write a report archive",
		Examples: []decl.Example{
			{Line: "nestbox diag bundle", Doc: "Write the archive for a bug report into the current folder."},
		},
		Details: "The file is `nestbox-bundle-<time>.tar.gz`. Masked are the settings whose names hold a word such as " +
			"token, password or secret, and the environment values in the keeper's state. The logs, the events and " +
			"the status still hold folder names and paths, so look through the archive before you share it.",
		Kind: decl.CommandQuery, Group: "diag", Synopsis: "nestbox diag bundle",
		Help: "Write one archive to the current folder for a bug report: the recent logs, the status, the versions, " +
			"the events, the settings with secrets masked and the keeper's state."},
	{Name: "settings keys", JSON: decl.KeysForm{}, Schema: 2, Verbose: []string{"rows.reserved"}, Brief: "list every settings key",
		Examples: []decl.Example{
			{Line: "nestbox settings keys", Doc: "Find the key to set, with its default and meaning."},
			{Line: "nestbox settings keys -q", Doc: "Print only the keys, for a search."},
		},
		Kind: decl.CommandQuery, Group: "settings", Synopsis: "nestbox settings keys",
		Help: "List every nestbox settings key with its default, scope, confirmation, effect and meaning.",
		List: &decl.List{Rows: "keys", Key: "name", Columns: []decl.Column{{Head: "KEY", Field: "name"},
			{Head: "DEFAULT", Field: "default", Key: true, Setting: true}, {Head: "SCOPE", Field: "scope"},
			{Head: "CONFIRM", Field: "confirmation", Words: confirmWords}, {Head: "EFFECT", Field: "effect", Words: effectWords},
			{Head: "MEANING", Field: "description", Sentence: true, Note: "reserved", NoteLabel: "Reserved"}}}},
}

// confirmWords and effectWords write the codes of the CONFIRM and EFFECT
// columns of nestbox settings keys as words, so the table needs no legend:
// whether a change asks for confirmation, and when it takes effect (at once;
// at the service's next restart, which nestbox arranges when the folder is
// idle; at each service's next start; when the folder is idle).
var (
	confirmWords = map[string]string{"C": "yes", "A": "no"}
	effectWords  = map[string]string{"now": "now", "r": "restart", "s": "next start", "i": "when idle"}
)
