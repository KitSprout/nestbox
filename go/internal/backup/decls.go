package backup

import (
	"encoding/json"
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/schedule"
	"nestbox/internal/settings"
)

// Name is the module's name; its tables are prefixed with it.
const Name = "backup"

// Fixed values.
const (
	// notSet is what status shows for a destination that is not set.
	notSet = "not set"
)

// Settings keys.
var (
	keyDestination = settings.String("backup.destination", "", decl.Host,
		settings.Confirm(decl.Confirmed),
		settings.Doc("The folder backups are written to; empty: no backup."),
		settings.Takes("an absolute path"),
		settings.Details("Choose a folder on another disk, so that a backup is not lost together with the original. Each host "+
			"writes to a folder of its own name there, so several hosts can share one destination. Create the folder first; nestbox does not.\n\n"+
			"When the folder cannot be used, the run is skipped and the event `backup_destination_unusable` "+
			"opens."),
		settings.Example("~/backups", "Start making backups."),
		settings.Example(`""`, "Stop making backups."))
	keySchedule = settings.String("backup.schedule", "03:30", decl.Host,
		settings.Confirm(decl.AtOnce),
		settings.Valid(func(s string) error { _, err := schedule.ReadTime(s); return err }),
		settings.Doc("The daily backup time, HH:MM in the host's local time."),
		settings.Takes("a time of day, HH:MM"),
		settings.Details("A run missed while the host was off is made up for."),
		settings.Example("03:00", "Back up at three in the morning."))
	keyKeepCount = settings.Int("backup.keep_count", 14, decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(1),
		settings.Doc("The number of newest backup runs kept."),
		settings.Details("A run is deleted only when it is not among this many newest ones and also older than "+
			"`backup.keep_age`."),
		settings.Example("30", "Keep the 30 newest runs whatever their age."))
	keyKeepAge = settings.Duration("backup.keep_age", "2160h", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(time.Duration(0)),
		settings.Doc("Backup runs older than this are deleted once they are not among the newest kept."),
		settings.Details("The newest `backup.keep_count` runs stay whatever their age."),
		settings.Example("180d", "Keep every run for half a year."))
	keyExclude = settings.Bool("folder.backup.exclude", false, decl.Folder,
		settings.Confirm(decl.AtOnce),
		settings.Doc("Leave the folder out of backups and summaries; its sessions are still listed."),
		settings.Example("true", "Leave a folder out of the backups."))
	keyEntryExclude = settings.Bool("entry.backup.exclude", false, decl.Entry,
		settings.Confirm(decl.AtOnce),
		settings.Doc("As folder.backup.exclude, for the entry."),
		settings.Example("true", "Leave the entry's sessions out of the backups."))
)

// Event codes.
var (
	codeUnusable = events.Define("backup_destination_unusable", events.Action, events.Brief("backup destination unusable"),
		events.Says("", "Backup skipped, {destination:path} cannot be used.", "Check that it exists, is mounted and can be written."),
		events.Doc("The backup destination cannot be used, so a backup was skipped; the next backup goes on by itself and a working one closes the event, and the error is in its error field. If this host's earlier backups there were removed on purpose, create the folder <destination>/<host> again."))
	codeRetentionFailed = events.Define("backup_retention_failed", events.Action, events.Brief("backup run unreadable"),
		events.Says("", "Backup run {run_folder:path} has an unreadable manifest and cannot be restored.",
			"Repair its manifest, and keep its folder, since newer runs may name copies in it."),
		events.Doc("A backup run's manifest cannot be read, so that run is no restore point and its folder is left as it is; do not delete or move it, because newer runs may name copies in it. Repair the manifest, for example from a copy kept elsewhere; the event closes once it reads again or the folder is gone."))
)

// Operation names; the tools have the same names.
const (
	OpBackup    = "backup_show"
	OpBackupNow = "backup_run"
	// KindRestore is the change kind of a restore.
	KindRestore = "backup_restore"
)

// NoArgs are the arguments of the operations that take none.
type NoArgs struct{}

// RestoreArgs name what is restored: one session by address or id, or
// one folder by short name; To restores under another path.
type RestoreArgs struct {
	AddressOrID string `json:"address_or_id,omitempty"`
	Folder      string `json:"folder,omitempty"`
	To          string `json:"to,omitempty"`
}

var migrations = []decl.Migration{
	{Version: 1, SQL: `
CREATE TABLE backup_runs (
	id INTEGER PRIMARY KEY,
	at INTEGER NOT NULL,
	trigger_kind TEXT NOT NULL,
	destination TEXT NOT NULL,
	run_dir TEXT NOT NULL DEFAULT '',
	files INTEGER NOT NULL DEFAULT 0,
	copied INTEGER NOT NULL DEFAULT 0,
	bytes INTEGER NOT NULL DEFAULT 0,
	manifest_sha256 TEXT NOT NULL DEFAULT '',
	result TEXT NOT NULL,
	message TEXT NOT NULL DEFAULT ''
);
CREATE INDEX backup_runs_at ON backup_runs (at);`},
	{Version: 2, SQL: `
CREATE TABLE backup_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	destination TEXT NOT NULL,
	schedule TEXT NOT NULL,
	set_at INTEGER NOT NULL
);`},
}

var limits = []decl.Limit{
	{Name: "backup_files_as_they_are",
		Text: "A backup copies each file as it is at that moment; a session writing meanwhile may leave its newest lines for the next run."},
	{Name: "backup_unusable_only_an_event",
		Text: "An unusable backup destination shows only as the event backup_destination_unusable; nothing notifies you of it."},
}

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Noun("backup", "Backups of sessions and folders.")
	d.Key(keyDestination, keySchedule, keyKeepCount, keyKeepAge, keyExclude, keyEntryExclude)
	d.Code(codeUnusable, codeRetentionFailed)
	d.Format(decl.Format{Name: "session_backup", Label: "the backups of session records", Where: "the manifests under the folder that backup.destination names",
		Writes: manifestSchema, Reads: manifestSchema})
	d.ChangeKind(decl.ChangeKind{Name: KindRestore, Content: restoreContent{}, Rule: "one of address_or_id and folder",
		Doc:     "Restores a session or a folder from the backups, to its place or under another path.",
		Instead: "a file that was replaced is kept beside the restored one"})
	d.Op(
		decl.Op{Name: OpBackup, Kind: decl.Query, Args: NoArgs{}, Reply: StateReply{},
			Doc: "Show the backup destination, schedule, retention and the last run."},
		decl.Op{Name: OpBackupNow, Kind: decl.Action, Unattended: true, Args: NoArgs{}, Reply: RunReply{},
			Doc: "Run a backup now, without confirmation; a session's call answers once it started."},
	)
	d.Tool(
		decl.Tool{Name: OpBackupNow, Op: OpBackupNow, Command: "backup run", Confirm: decl.NoConfirm, Group: "backup",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
			Description: "Run a backup of the sessions' records now; nestbox backup shows its result."},
	)
	d.Command(
		decl.Command{Name: "backup", JSON: StateReply{}, Schema: 3, Verbose: stateVerbose, Brief: "show the backup state",
			Examples: []decl.Example{
				{Line: "nestbox backup", Doc: "See where backups go, when the next one runs and how the last one went."},
			},
			Details: "A backup holds the transcripts of the folders' sessions and Claude Code's memory files, not the files " +
				"of your projects. It runs daily at `backup.schedule` once `backup.destination` names a folder; a run " +
				"missed while the host was off is made up for. `folder.backup.exclude` leaves a folder out, `entry.backup.exclude` the entry.\n\n" +
				"A run copies what changed and refers to earlier runs for the rest, so leave the run folders to nestbox: " +
				"it deletes the old ones itself.",
			Synopsis: "nestbox backup", Kind: decl.CommandQuery, Op: OpBackup,
			Group: "backup", Render: renderState,
			Help: "Show the backup state: the destination, the schedule, the retention and the last run."},
		decl.Command{Name: "backup run", JSON: RunReply{}, Schema: 2, TextOfReply: true, Brief: "back up now",
			Examples: []decl.Example{
				{Line: "nestbox backup run", Doc: "Back up now, outside the daily schedule."},
			},
			Synopsis: "nestbox backup run", Kind: decl.CommandAction, Op: OpBackupNow,
			Group: "backup", Render: renderRun,
			Help: "Run a backup now, without confirmation; nestbox backup shows its result."},
		decl.Command{Name: "backup restore", JSON: change.Changed{}, Schema: 2, Answer: change.AnswerChanged, TextOfReply: true, Brief: "restore a backup",
			Examples: []decl.Example{
				{Line: "nestbox backup restore studio/notes/3", Doc: "Put one session's transcript back in its original place."},
				{Line: "nestbox backup restore --folder notes --to ~/restored", Doc: "Write a folder's sessions and memory under another path and leave the originals alone."},
			},
			Details: "The newest intact copy of each file is used, and the question says how many files are written and how " +
				"many of them replace one. A session in progress is not restored in place; use `--to` for it.\n\n" +
				"`nestbox changes revert` does not undo a restore; the renamed files are the way back.",
			Synopsis: "nestbox backup restore <address-or-id> | --folder <name> [--to <path>]",
			Kind:     decl.CommandChange, Op: KindRestore, Group: "backup",
			Help: "Restore a session, or with --folder a folder, from the backups after confirmation; files in " +
				"the way keep their content under their name with .pre-restore-<time> added, never overwritten.",
			Flags: []decl.Flag{
				{Name: "folder", Value: "name", Doc: "restore this folder's sessions and memory"},
				{Name: "to", Value: "path", Doc: "restore under this absolute path instead of the original place"}}},
	)
	d.Table("backup_runs", "backup_state")
	d.Migration(migrations...)
	d.Limit(limits...)
}
