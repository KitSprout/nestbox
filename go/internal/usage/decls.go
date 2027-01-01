package usage

import (
	"encoding/json"
	"fmt"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// Name is the module's name; its tables are prefixed with it.
const Name = "usage"

// Fixed values.
const (
	// reuseWithin is how old a successful or rate-limited read may be to
	// answer a direct query instead of a new read.
	//
	//nestbox:fixed usage_reuse
	reuseWithin = 30 * time.Second
	// intervalFloor is the smallest recording interval.
	//
	//nestbox:fixed usage_interval_floor
	intervalFloor = 5 * time.Minute
	// retentionFloor is the shortest time the readings are kept.
	//
	//nestbox:fixed usage_retention_floor
	retentionFloor = time.Hour
	// capWindow is the span the per-session cap counts reads over.
	capWindow = time.Hour
	// workerTimeout bounds the worker of one read: the account check, then the
	// read itself, each limited by Claude Code's own command limits.
	workerTimeout = claudecli.UsageReadTimeout + 40*time.Second
	// schema is the version of every structured reply.
	schema = 1
)

// Settings keys of reading and recording usage.
var (
	keyRecord = settings.Bool("usage.record", true, decl.Host,
		settings.Confirm(decl.AtOnce),
		settings.Doc("Read the account's usage at intervals and keep the readings."),
		settings.Details("Reading the usage normally spends none of it. `nestbox usage history` shows what was kept."),
		settings.Example("false", "Stop keeping the readings."))
	keyInterval = settings.Duration("usage.interval", "10m", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(intervalFloor),
		settings.Doc("The time between two recorded usage readings; at least five minutes."),
		settings.Example("30m", "Keep a reading every half hour."))
	keyRetention = settings.DurationOrOff("usage.retention", "2160h", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(retentionFloor),
		settings.Doc("Recorded usage readings are deleted after this; off keeps them."),
		settings.Example("365d", "Keep the readings for a year."))
	keyReadsPerHour = settings.IntOrOff("usage.session_reads_per_hour", settings.Off[int](), decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(1), settings.DefaultText(`"off"`),
		settings.Doc("The most usage reads one session may start in an hour; later queries get the latest reading."),
		settings.Example("6", "Let a session start at most six readings an hour."))
)

// Event code of a read that spent usage.
var codeReadSpent = events.Define("usage_read_spent", events.Action, events.Brief("usage read spent usage"),
	events.Says("", "Reading your usage used some of it (Claude Code {claude_version}), so nestbox stopped reading it.", "Acknowledge this to read again."),
	events.Doc("A usage read ran a model turn or cost something, so reading stopped; it resumes with a new Claude Code version or once the event is acknowledged."))

// Operation names, and the tools of the same names.
const (
	OpUsage   = "usage_show"
	OpHistory = "usage_history"
	OpTime    = "time_show"
)

// NoArgs are the arguments of the queries that take none.
type NoArgs struct{}

// HistoryArgs select recorded readings. Since and Until are times as
// textfmt.ReadTime takes them; Kind is a quota kind; Limit is the number of
// records, from 1.
type HistoryArgs struct {
	Since string `json:"since,omitempty"`
	Until string `json:"until,omitempty"`
	Kind  string `json:"kind,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

var limits = []decl.Limit{
	{Name: "usage_experimental",
		Text: "Claude Code's /usage result is experimental and may change; other kinds of login than claude.ai cannot be read."},
	{Name: "usage_figures_old",
		Text: "A usage figure may be up to about a minute old; when the usage backend gives Claude Code none, nestbox shows none rather than an older one."},
	{Name: "usage_read_starts_claude",
		Text: "Each usage read starts Claude Code twice, for the login and for the figures; it may leave an empty folder in the config folder and runs none of your hooks and plugins."},
	{Name: "usage_whole_account",
		Text: "Usage is the whole account's; several hosts that record read separately."},
	{Name: "usage_gaps_while_down",
		Text: "While the host sleeps or nestbox is down nothing is recorded; the history shows the gap."},
	{Name: "usage_read_spent_stops_reading",
		Text: "A read that spent usage stops the reading: an event that needs you is recorded, and reading " +
			"resumes when it is acknowledged or another Claude Code version is in use."},
}

var migrations = []decl.Migration{
	{Version: 1, SQL: `
CREATE TABLE usage_reads (
	id INTEGER PRIMARY KEY,
	read_at INTEGER NOT NULL,
	trigger_kind TEXT NOT NULL,
	ok INTEGER NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	source TEXT NOT NULL DEFAULT '',
	login TEXT NOT NULL DEFAULT '',
	cached_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX usage_reads_at ON usage_reads (read_at);
CREATE TABLE usage_quotas (
	read_id INTEGER NOT NULL REFERENCES usage_reads (id) ON DELETE CASCADE,
	pos INTEGER NOT NULL,
	kind TEXT NOT NULL DEFAULT '',
	scope TEXT NOT NULL DEFAULT '',
	percent REAL,
	resets_at INTEGER,
	severity TEXT NOT NULL DEFAULT '',
	raw TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (read_id, pos)
);`},
	{Version: 2, SQL: `
ALTER TABLE usage_reads ADD COLUMN plan TEXT NOT NULL DEFAULT '';
ALTER TABLE usage_reads ADD COLUMN answer TEXT NOT NULL DEFAULT '';`},
	// The account stands under its own name, beside the login that was read: the one
	// that all services share. Nothing read when the figures were cached: no answer
	// says it.
	{Version: 3, MinReader: 2, SQL: `
ALTER TABLE usage_reads RENAME COLUMN login TO account;
ALTER TABLE usage_reads ADD COLUMN login TEXT NOT NULL DEFAULT 'default';
ALTER TABLE usage_reads DROP COLUMN cached_at;`},
}

// convertReads counts the readings, whose login and account the table's own migration
// names.
var convertReads = decl.Converter{Format: store.FormatName, From: 1, Converts: []string{"usage_reads.login", "usage_reads.cached_at"},
	Run: func(c decl.Conversion) error {
		var n int
		if err := c.Tx().QueryRow(`SELECT count(*) FROM usage_reads`).Scan(&n); err != nil {
			return fmt.Errorf("usage_reads: %w", err)
		}
		c.Count("usage_reads", n)
		return nil
	}}

var schemaObject = json.RawMessage(`{"type":"object","properties":{}}`)

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Noun("usage", "The account usage, now and recorded.")
	d.Noun("time", "The host time and zone.")
	d.Key(keyRecord, keyInterval, keyRetention, keyReadsPerHour)
	d.Code(codeReadSpent)
	d.Op(
		decl.Op{Name: OpUsage, Kind: decl.Query, Args: NoArgs{}, Reply: UsageReply{},
			Doc: "Read the account's usage through Claude Code, or reuse a reading under thirty seconds old; spends no usage."},
		decl.Op{Name: OpHistory, Kind: decl.Query, Args: HistoryArgs{}, Reply: HistoryReply{},
			Doc: "List recorded usage readings, newest first, by time range and quota kind."},
		decl.Op{Name: OpTime, Kind: decl.Query, Args: NoArgs{}, Reply: TimeReply{},
			Doc: "Give the host's current date, time and time zone."},
	)
	d.Tool(
		decl.Tool{Name: OpUsage, Op: OpUsage, Command: "usage", Confirm: decl.NoConfirm, Group: "usage", Schema: schemaObject,
			Description: "Show the account's usage: each quota's percent used and reset time, from Claude Code."},
		decl.Tool{Name: OpHistory, Op: OpHistory, Command: "usage history", Confirm: decl.NoConfirm, Group: "usage",
			Description: "List recorded usage readings, newest first, optionally by since, until, kind and limit.",
			Schema: json.RawMessage(`{"type":"object","properties":{"since":{"type":"string"},"until":{"type":"string"},` +
				`"kind":{"type":"string"},"limit":{"type":"integer"},` +
				`"verbose":{"type":"boolean","description":"Add the column LOGIN."}}}`)},
	)
	d.Command(
		decl.Command{Name: "usage", JSON: UsageReply{}, Schema: 3, Verbose: []string{"rows.login", "rows.account", "rows.reused", "rows.reuse_reason", "rows.source", "rows.quotas.raw"}, Brief: "show the account's usage",
			Examples: []decl.Example{
				{Line: "nestbox usage", Doc: "See how much of each limit is used and when it resets."},
			},
			Details: "A reading starts Claude Code to see which account is logged in, then once more to ask for its `/usage`, " +
				"which normally spends no usage; if a reading does, readings stop until the `usage_read_spent` event is " +
				"acknowledged. A reading less than 30 seconds old is given again. It covers the whole account, not only this host, and needs a claude.ai " +
				"login.",
			Synopsis: "nestbox usage", Kind: decl.CommandQuery, Op: OpUsage,
			Group: "usage", Render: renderUsage, Waiting: "Asking Claude Code for the usage...",
			Help: "Show the account's usage: each quota's percent used and reset time, with when and from where it was read."},
		decl.Command{Name: "usage history", JSON: HistoryReply{}, Schema: 3,
			Verbose: []string{"rows.id", "rows.trigger", "rows.login", "rows.account", "rows.reused", "rows.reuse_reason", "rows.source", "rows.plan",
				"rows.answer", "rows.quotas.raw", "recording.retention"}, Brief: "list recorded usage",
			Examples: []decl.Example{
				{Line: "nestbox usage history --since 7d", Doc: "List the readings of the last seven days."},
				{Line: "nestbox usage history --kind weekly_all --limit 100", Doc: "List the last 100 readings that have the weekly limit for all models."},
			},
			Details: "The readings of the account in use are listed, and those without an account. Those of another account are kept; a line " +
				"says how many there are, and they are listed again once their account is in use.\n\n" +
				"While `usage.record` is true, as it is by default, a reading is kept every " +
				"`usage.interval`, for as long as `usage.retention` says. An interval reading that fails as the " +
				"newest recorded interval reading did (the same reason and account) is kept once, until the outcome changes.",
			Synopsis: "nestbox usage history [--since <time>] [--until <time>] [--kind <kind>] [-v]",
			Kind:     decl.CommandQuery, Op: OpHistory, Group: "usage",
			Help: "List recorded usage readings, newest first; " + coredecl.RowsText + " unless --limit says otherwise.",
			Flags: []decl.Flag{
				{Name: "since", Value: "time", Doc: "only readings from this time or this long ago"},
				{Name: "until", Value: "time", Doc: "only readings up to this time or this long ago"},
				{Name: "kind", Value: "kind", Doc: "only readings that have this quota kind, as --json names it: five_hour, session, weekly_all, weekly_scoped"},
				{Name: "v", Short: true, Doc: "add the column LOGIN; with --json every field"}},
			List: &decl.List{Rows: "records", Key: "id", Limit: coredecl.ListRows, LimitArg: true, Empty: "No usage records.", Unshown: "readings",
				EmptyBecause: []decl.EmptyReason{{Member: "recording.on", Value: "false",
					Line: "No usage records: recording is off; usage.record turns it on."}},
				Columns: []decl.Column{{Head: "ID", Field: "id"}, {Head: "READ AT", Field: "read_at", Time: true},
					{Head: "TRIGGER", Field: "trigger"}, {Head: "LOGIN", Field: "login", Full: true}, {Head: "STATE", Field: "state"},
					{Head: "FIGURES", Field: "reason", Cell: figuresCell, Reads: []string{"quotas.kind", "quotas.scope", "quotas.percent", "quotas.severity"}}}}},
		decl.Command{Name: "time", JSON: TimeReply{}, Schema: 2, Brief: "show the host's time and zone",
			Examples: []decl.Example{
				{Line: "nestbox time", Doc: "See the clock and zone that schedules and times on this host follow."},
			},
			Synopsis: "nestbox time", Kind: decl.CommandQuery, Op: OpTime,
			Group: "time", Render: renderTime,
			Help: "Show the host's current date, time and time zone."},
	)
	d.Table("usage_reads", "usage_quotas")
	d.Migration(migrations...)
	d.Converter(convertReads)
	d.Limit(limits...)
}
