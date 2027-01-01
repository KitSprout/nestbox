package sessions

import (
	"encoding/json"
	"fmt"
	"time"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
	"nestbox/internal/sessions/history"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// Name is the module's name; its tables are prefixed with it.
const Name = "sessions"

// The fixed values of sessions.
const (
	// idleDetectBound: idle is judged within this of a session's work
	// ending; the checks that judge it run at least this often.
	//
	//nestbox:fixed idle_detect_bound
	idleDetectBound = 10 * time.Second
	// idleFallbackAfter: with the transcript copy unreadable, a turn whose
	// Stop came counts as ended this long after its last signal.
	//
	//nestbox:fixed idle_fallback_after
	idleFallbackAfter = 8 * time.Second
	// unregisteredProcessAge: a session process this old that never
	// sent a signal has no signals (its hooks do not run).
	//
	//nestbox:fixed unregistered_process_age
	unregisteredProcessAge = 15 * time.Second
	// titleFirstWords: how much of the first message goes into the
	// first-turn title, in characters.
	//
	//nestbox:fixed title_first_words
	titleFirstWords = 40
)

// Bounds of the spool and of the remembered signal ids.
const (
	// signalIDsKept is how many signal ids sessions_signals keeps: as many
	// as the spool can hold files.
	signalIDsKept = 4096
	// spoolMaxAge: a spool file older than this is deleted unread, so files
	// that cannot be placed never fill the spool for good.
	spoolMaxAge = 24 * time.Hour
	// spoolScanInterval is how often the spool is read while the warden
	// runs (a hook that timed out spools while the warden is up).
	spoolScanInterval = time.Minute
	// processScanInterval is how often the session processes under
	// the services are looked at: within idleDetectBound.
	processScanInterval = idleDetectBound / 2
)

var keyTurnTimeout = settings.Duration("sessions.turn_timeout", "6h", decl.Host,
	settings.Confirm(decl.AtOnce), settings.Min(time.Minute),
	settings.Doc("A turn with no signal this long counts as ended, except while it waits for the user."),
	settings.Details("Restarts and updates wait while a session works. This keeps a turn whose end was never reported "+
		"from holding them up."),
	settings.Example("12h", "Allow turns that are silent for half a day."))

// Settings keys of the sessions history.
var (
	keyHistory = settings.Bool("sessions.history", true, decl.Host,
		settings.Confirm(decl.AtOnce),
		settings.Doc("Keep a row per active session at intervals when its turns, context, state, title or model changed."),
		settings.Details("`nestbox sessions history` shows the rows."),
		settings.Example("false", "Keep no history of the sessions."))
	keyHistoryInterval = settings.Duration("sessions.history_interval", "10m", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(time.Minute),
		settings.Doc("The time between two looks of the sessions history; at least a minute."),
		settings.Example("5m", "Look every five minutes."))
	keyHistoryRetention = settings.DurationOrOff("sessions.history_retention", "2160h", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(24*time.Hour),
		settings.Doc("The sessions history's rows are deleted after this; off keeps them."),
		settings.Example("30d", "Keep the history for a month."))
)

// Operation and tool names.
const (
	OpList       = "sessions_list"
	OpWhoami     = "whoami"
	ToolWhoami   = "whoami"
	ToolList     = "sessions_list"
	OpHistory    = "sessions_history"
	ToolHistory  = "sessions_history"
	commandGroup = "sessions"
)

// ListArgs are the arguments of the list and of the search. An address or
// id names one session. The search filters (All, Since, Until, Title,
// State) make a query a search.
// Since and Until are times as textfmt.ReadTime takes them; Title holds words that must all be in the title; State is one
// or more of active, ended, archived and folder_removed.
type ListArgs struct {
	Folder      string   `json:"folder,omitempty"`
	AddressOrID string   `json:"address_or_id,omitempty"`
	All         bool     `json:"all,omitempty"`
	Since       string   `json:"since,omitempty"`
	Until       string   `json:"until,omitempty"`
	Title       string   `json:"title,omitempty"`
	State       []string `json:"state,omitempty"`
	Limit       int      `json:"limit,omitempty"`
}

// Entry is one session as listed. A value that is not known is null.
type Entry struct {
	ID       string  `json:"id" doc:"the session's id, which it keeps"`
	Address  *string `json:"address" doc:"host/folder/number; null for one opened by hand"`
	Title    *string `json:"title" doc:"its title"`
	Folder   string  `json:"folder" doc:"its folder's short name"`
	Kind     string  `json:"kind" doc:"service (a Remote Control session), background (opened by nestbox for a message) or by_hand (opened with nestbox claude)"`
	State    string  `json:"state" doc:"active, ended, archived or folder_removed"`
	Activity *string `json:"activity" doc:"what an active session does: working, waiting (for you), background (its turn ended, its work goes on), idle or unknown (its folder's service is not running); null for one that is not active or was opened by hand" unsure:"unknown"`
	// LastSignalAt is the newest hook signal; a session opened by hand sends none.
	LastSignalAt *time.Time `json:"last_signal_at" doc:"when it last told of itself"`
	// What the record keeps (the stored figures, no transcript is read):
	// the start, the end time (null while active), the number of turns, and
	// the model and context at the last turn's end or last whoami.
	StartedAt time.Time           `json:"started_at" doc:"when it started"`
	EndedAt   *time.Time          `json:"ended_at" doc:"when it ended"`
	Turns     *int                `json:"turns" doc:"how many turns it has had; null for one opened by hand"`
	Model     *string             `json:"model" doc:"the model of its last reply"`
	Context   *history.ContextUse `json:"context" doc:"its context use; null before the first reply"`
	// Unread are the names of what could not be read.
	Unread []string `json:"not_read,omitempty" doc:"-"`
}

// ListReply is the list and the search. Truncated and Total tell a search
// cut at its limit.
type ListReply struct {
	Schema     int       `json:"schema" doc:"the version of this answer's form"`
	Host       string    `json:"host" doc:"this host's name"`
	ObservedAt time.Time `json:"observed_at" doc:"when this was read"`
	Truncated  bool      `json:"truncated" doc:"whether rows were left out at the limit"`
	Total      int       `json:"total" doc:"how many rows match, those left out at the limit included"`
	// OfOtherAccounts are those that match and are of another account than the one in
	// use: nothing else is told of them.
	OfOtherAccounts int     `json:"of_other_accounts" doc:"how many sessions match and are left out since they are of another account than the one in use; they are not in total"`
	Sessions        []Entry `json:"sessions" as:"rows" doc:"the sessions"`
}

// IdentitySchema is the version of the identity's form.
const IdentitySchema = 2

// Identity is a session's own identity with what the record and the
// host's clock add. A value that is not known is null: of a session opened by
// hand all that only a hook tells, and the folder outside the listed ones.
type Identity struct {
	Schema         int              `json:"schema"`
	Host           string           `json:"host"`
	ID             *string          `json:"id"`
	Address        *string          `json:"address"`
	Title          *string          `json:"title"`
	Folder         *string          `json:"folder"`
	Model          *string          `json:"model"`
	StartedAt      *time.Time       `json:"started_at"`
	Context        *IdentityContext `json:"context"`
	TranscriptPath *string          `json:"transcript_path"`
	Now            string           `json:"now"`
	TimeZone       string           `json:"time_zone"`
	// NotRead are the names of what could not be read.
	NotRead []string `json:"not_read"`
}

// IdentityContext is how much of its context a session uses.
type IdentityContext struct {
	UsedTokens   int64    `json:"used_tokens"`
	WindowTokens *int64   `json:"window_tokens"`
	Percent      *float64 `json:"percent"`
	NotRead      []string `json:"not_read"`
}

var migrations = []decl.Migration{
	{Version: 1, SQL: `
CREATE TABLE sessions (
	id TEXT PRIMARY KEY,
	local_id TEXT NOT NULL DEFAULT '',
	address TEXT NOT NULL DEFAULT '',
	folder TEXT NOT NULL,
	seq INTEGER NOT NULL DEFAULT 0,
	title TEXT NOT NULL DEFAULT '',
	titled INTEGER NOT NULL DEFAULT 0,
	kind TEXT NOT NULL,
	state TEXT NOT NULL,
	activity TEXT NOT NULL,
	track TEXT NOT NULL DEFAULT '{}',
	transcript TEXT NOT NULL DEFAULT '',
	model TEXT NOT NULL DEFAULT '',
	created INTEGER NOT NULL,
	updated INTEGER NOT NULL
);
CREATE TABLE sessions_seq (
	short TEXT PRIMARY KEY,
	next INTEGER NOT NULL
);
CREATE TABLE sessions_signals (
	id TEXT PRIMARY KEY,
	at INTEGER NOT NULL
);`},
	// A session opened by hand is of kind manual.
	{Version: 2, SQL: `UPDATE sessions SET kind = 'manual' WHERE kind = 'hand';`},
	// The end time (empty while a session is active) and the newest
	// hook signal's kind and time, as columns. Rows already there take the
	// row's last save as their end time and the signal from their track.
	{Version: 3, SQL: `
ALTER TABLE sessions ADD COLUMN ended INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN last_signal TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN last_signal_at INTEGER NOT NULL DEFAULT 0;
UPDATE sessions SET ended = updated WHERE state <> 'active';
UPDATE sessions SET last_signal = COALESCE(json_extract(track, '$.LastSignal'), ''),
	last_signal_at = MAX(0, COALESCE(CAST(strftime('%s', json_extract(track, '$.LastSignalAt')) AS INTEGER), 0) * 1000);`},
	// The sessions history: a row per service session and look whose
	// figures changed since its last row. The window is the one in effect at
	// the look; used is null while the session has no context yet.
	{Version: 4, SQL: `
CREATE TABLE sessions_history (
	id INTEGER PRIMARY KEY,
	at INTEGER NOT NULL,
	session TEXT NOT NULL,
	address TEXT NOT NULL DEFAULT '',
	folder TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL,
	activity TEXT NOT NULL DEFAULT '',
	turns INTEGER NOT NULL DEFAULT 0,
	model TEXT NOT NULL DEFAULT '',
	used INTEGER,
	window INTEGER,
	window_source TEXT NOT NULL DEFAULT '',
	response_at INTEGER NOT NULL DEFAULT 0,
	cache_ttl INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX sessions_history_at ON sessions_history (at);
CREATE INDEX sessions_history_session ON sessions_history (session, id);`},
	// The account a session was begun under, as the hash of its organisation; empty
	// while its transcript has not said it.
	{Version: 5, SQL: `
ALTER TABLE sessions ADD COLUMN organization TEXT NOT NULL DEFAULT '';`},
	// Kind and activity are stored in the words that are shown.
	{Version: 6, MinReader: 2, SQL: `
UPDATE sessions SET kind = 'by_hand' WHERE kind = 'manual';
UPDATE sessions SET activity = 'working' WHERE activity = 'turn';
UPDATE sessions SET track = json_set(track, '$.Activity', 'working')
	WHERE CASE WHEN json_valid(track) THEN json_extract(track, '$.Activity') END = 'turn';
UPDATE sessions_history SET activity = 'working' WHERE activity = 'turn';`},
}

// convertWords counts the sessions and the rows of their history, whose words the
// tables' own migration writes.
var convertWords = decl.Converter{Format: store.FormatName, From: 1,
	Converts: []string{"sessions.kind", "sessions.activity", "sessions.track", "sessions_history.activity"},
	Run: func(c decl.Conversion) error {
		for _, table := range []string{"sessions", "sessions_history"} {
			var n int
			if err := c.Tx().QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
				return fmt.Errorf("%s: %w", table, err)
			}
			c.Count(table, n)
		}
		return nil
	}}

var emptySchema = json.RawMessage(`{"type":"object","properties":{}}`)

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Noun("sessions", "Sessions of the services, current and earlier.")
	d.Key(keyTurnTimeout, keyHistory, keyHistoryInterval, keyHistoryRetention)
	d.Code(codeOpenFailed)
	d.Op(
		decl.Op{Name: OpList, Kind: decl.Query, Args: ListArgs{}, Reply: ListReply{},
			Doc: "List the sessions in state active, or one by address or id; with a search filter, search every session of the host, earlier ones included, newest first."},
		decl.Op{Name: OpHistory, Kind: decl.Query, Args: history.Args{}, Reply: history.Reply{},
			Doc: "List the sessions history, newest first: a row per session and look whose turns, context, state, title or model changed, by session, folder and time range."},
		decl.Op{Name: OpWhoami, Kind: decl.Query, Reply: Identity{},
			Doc: "Give the calling session its id, address, title, host, folder, model, start, context use, transcript path and the host's date, time and time zone."},
		decl.Op{Name: OpOpened, Kind: decl.Action, Args: OpenedArgs{}, Reply: OpenedReply{},
			Doc: "List the session the calling nestbox claude is about to open, known by its process until that ends."},
	)
	d.Tool(
		decl.Tool{Name: ToolWhoami, Op: OpWhoami, Render: renderWhoami, Alone: "nestbox does not know which session a command runs in", Confirm: decl.NoConfirm, Group: commandGroup, Schema: emptySchema,
			Description: "Show this session's id, address, title, host, folder, model, start time, context use and transcript path, and the host's date, time and time zone."},
		decl.Tool{Name: ToolList, Op: OpList, Command: "sessions", Confirm: decl.NoConfirm, Group: commandGroup,
			Description: "List the active sessions of this host with address, title, state, activity and context use, one of them, or with a search filter earlier ones too.",
			Schema: json.RawMessage(`{"type":"object","properties":{"address_or_id":{"type":"string","description":"One session, by its address, such as web/3, or its id."},` +
				`"folder":{"type":"string","description":"Only this folder's sessions."},` +
				`"all":{"type":"boolean","description":"Search every state: ended, archived and removed folders' sessions too."},` +
				`"since":{"type":"string","description":"Search: the last signal is from this time or this long ago (7d)."},` +
				`"until":{"type":"string","description":"Search: the last signal is before this time."},` +
				`"state":{"type":"array","description":"Search: only these states.","items":{"type":"string","enum":` +
				`["active","ended","archived","folder_removed"]}},"title":{"type":"string","description":"Search: the title has all these words."},` +
				`"limit":{"type":"integer","minimum":1,"maximum":500,"description":"The most sessions to list; without it a search lists ` + coredecl.RowsText + `, and the active ones are all listed."},` +
				`"verbose":{"type":"boolean","description":"Add each session's model, turns, start, folder and id."}}}`)},
		decl.Tool{Name: ToolHistory, Op: OpHistory, Command: "sessions history", Confirm: decl.NoConfirm, Group: commandGroup,
			Description: "List the sessions history, newest first: each session's state, model and context use over time, optionally by address_or_id, folder, since, until and limit.",
			Schema: json.RawMessage(`{"type":"object","properties":{"address_or_id":{"type":"string"},"folder":{"type":"string"},` +
				`"since":{"type":"string"},"until":{"type":"string"},"limit":{"type":"integer"}}}`)},
	)
	d.Command(decl.Command{Name: "sessions", JSON: ListReply{}, Schema: 3, Verbose: listVerbose, WholeWith: "address-or-id",
		JSONNote: "One session that is asked for by its address or its id is given with every field, also without `--verbose`.", Brief: "list sessions",
		Examples: []decl.Example{
			{Line: "nestbox sessions", Doc: "List the active sessions.", Output: "sessions"},
			{Line: "nestbox sessions journal/1", Doc: "Show one session."},
			{Line: "nestbox sessions --folder notes --since 7d", Doc: "Find a folder's sessions of the last seven days, ended ones included."},
			{Line: "nestbox sessions --all --title release", Doc: "Search every session by a word of its title."},
		},
		Details: "The sessions of the account in use are listed, and those of which nestbox does not know the account. Those of " +
			"another account are kept; a line says how many there are, and they are listed again once their account is in use.\n\n" +
			"STATE says what an active session is doing: working, waiting (for your answer), background (its turn has ended and " +
			"work it began goes on) or idle; it is unknown while the folder's service is not running, and - for a session opened " +
			"by hand. CONTEXT is the tokens in use and, when the window is " +
			"known, their share of it; it reads - until the first reply. " +
			"CACHE reads cold once the prompt cache has run out.",
		Synopsis: "nestbox sessions [<address-or-id>] [--folder <name>] [--all] [--since <time>] [--until <time>] [--title <words>] [--state <state>] [-v]",
		Kind:     decl.CommandQuery, Op: OpList, Group: commandGroup,
		Help: "List the active sessions, or show one; a search filter (--all, --since, --until, --title, --state) searches every session, newest first. " +
			"CACHE is the time left before the session's prompt cache runs out, estimated from its transcript.",
		Flags: []decl.Flag{{Name: "folder", Value: "name", Doc: "only this folder's sessions"},
			{Name: "all", Doc: "search every state: ended, archived and removed folders' sessions too"},
			{Name: "since", Value: "time", Doc: "only sessions whose last signal is from this time or this long ago"},
			{Name: "until", Value: "time", Doc: "only sessions whose last signal is before this time"},
			{Name: "title", Value: "words", Doc: "only sessions whose title has all these words"},
			{Name: "state", Value: "state", Doc: "only this state: active, ended, archived or folder_removed (repeat it for more)"},
			{Name: "v", Short: true, Doc: "add the columns MODEL, TURNS, STARTED, FOLDER and ID; with --json every field"}},
		List: &decl.List{Rows: "sessions", Key: "address", Limit: coredecl.ListRows, LimitArg: true, CutWith: []string{"all", "since", "until", "title", "state"},
			Empty: "No sessions.", Unshown: "sessions",
			Columns: []decl.Column{{Head: "ADDRESS", Field: "address", Address: true}, {Head: "TITLE", Field: "title", Text: true, Repeats: "address"},
				{Head: "STATE", Field: "activity", Else: "state", Words: noActivity},
				{Head: "CONTEXT", Field: "context.used_tokens", Count: true, Share: "context.percent", NotRead: "context"},
				{Head: "CACHE", Field: "context.cache_expires_at", Left: true, Past: "cold"},
				{Head: "LAST ACTIVE", Field: "last_signal_at", Time: true},
				{Head: "MODEL", Field: "model", Full: true, NotRead: "model"}, {Head: "TURNS", Field: "turns", Full: true},
				{Head: "STARTED", Field: "started_at", Time: true, Full: true}, {Head: "FOLDER", Field: "folder", Full: true},
				{Head: "ID", Field: "id", Full: true}}}})
	d.Command(decl.Command{Name: "sessions history", JSON: history.Reply{}, Schema: 3, Verbose: historyVerbose, Brief: "list the sessions history",
		Examples: []decl.Example{
			{Line: "nestbox sessions history", Doc: "See how the sessions changed over time.", Output: "sessions-history-100"},
			{Line: "nestbox sessions history web/3 --since 1d", Doc: "Follow one session over the last day."},
		},
		Details: "The rows of sessions of another account than the one in use are left out, as in `nestbox sessions`; a line says how many.\n\n" +
			"nestbox looks at the active sessions every `sessions.history_interval`; what changed and changed back " +
			"between two looks is not seen. Rows are kept for `sessions.history_retention`, and `sessions.history` " +
			"turns the record off.",
		Synopsis: "nestbox sessions history [<address-or-id>] [--folder <name>] [--since <time>] [--until <time>] [-v]",
		Kind:     decl.CommandQuery, Op: OpHistory, Group: commandGroup,
		Help: "List the sessions history, newest first; " + coredecl.RowsText + " rows unless --limit says otherwise. A row is written when a " +
			"session's turns, context, state, title or model changed since its last row; CACHE is the time its prompt " +
			"cache had left at the row's time.",
		Flags: []decl.Flag{{Name: "folder", Value: "name", Doc: "only this folder's sessions"},
			{Name: "since", Value: "time", Doc: "only rows from this time or this long ago"},
			{Name: "until", Value: "time", Doc: "only rows up to this time or this long ago"},
			{Name: "v", Short: true, Doc: "add the columns TURNS, FOLDER and ID; with --json every field"}},
		List: &decl.List{Rows: "records", Key: "address", Limit: coredecl.ListRows, LimitArg: true, Empty: "No sessions history.", Unshown: "rows",
			EmptyFiltered: "No sessions history matches.",
			EmptyBecause: []decl.EmptyReason{{Member: "recording.on", Value: "false",
				Line: "No sessions history: recording is off; sessions.history turns it on."}},
			Columns: []decl.Column{{Head: "READ AT", Field: "read_at", Time: true}, {Head: "ADDRESS", Field: "address", Address: true},
				{Head: "TITLE", Field: "title", Text: true, Repeats: "address"},
				{Head: "STATE", Field: "activity", Else: "state"}, {Head: "MODEL", Field: "model"},
				{Head: "CONTEXT", Field: "context.used_tokens", Count: true, Share: "context.percent"},
				{Head: "CACHE", Field: "context.cache_expires_at", Left: true, Past: "cold", From: "read_at"},
				{Head: "TURNS", Field: "turns", Full: true}, {Head: "FOLDER", Field: "folder", Full: true}, {Head: "ID", Field: "id", Full: true}}}})
	d.Table("sessions", "sessions_seq", "sessions_signals", "sessions_history")
	d.Migration(migrations...)
	d.Converter(convertWords)
}

// contextVerbose are the parts of a session's context use that come with
// --verbose, listVerbose and historyVerbose those of a session and of a row of the history.
var (
	contextVerbose = []string{"rows.context.window_tokens", "rows.context.window_source", "rows.context.response_at",
		"rows.context.cache_ttl_seconds"}
	listVerbose    = append([]string{"rows.kind", "rows.ended_at", "rows.turns"}, contextVerbose...)
	historyVerbose = append([]string{"rows.id", "rows.folder", "rows.turns", "recording.interval", "recording.retention"}, contextVerbose...)
)

// noActivity leaves the cell empty of an active session that has no activity: one
// opened by hand, which sends no signal.
var noActivity = map[string]string{stateActive: ""}
