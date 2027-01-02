// Package tables is what the module extensions keeps in the database: a row for each
// installed extension, and the targets that each registered. Nobody else writes them.
package tables

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// Module is the name of the module whose tables these are.
const Module = "extensions"

// Declare declares the tables, their migrations and what is converted into them.
func Declare(d *decl.Decl) {
	d.Table("extensions_installed", "extensions_targets", "extensions_found")
	d.Migration(Migrations...)
	d.Converter(convertRecords)
}

// Migrations make and change the tables, in order.
var Migrations = []decl.Migration{
	// revision rises with each change of what was chosen or of the version; built_from is
	// the one that the launch spec at the keeper was built from. manifest is the text that
	// was last taken up, choices what the user chose, credential the hash of what it
	// proves with who it is. failure is why its last item was not taken, unread why the
	// record of an earlier version could not be read, unsettled how a change of its data
	// was left that was cut off.
	{Version: 1, SQL: `
CREATE TABLE extensions_installed (
	name TEXT PRIMARY KEY,
	revision INTEGER NOT NULL,
	built_from INTEGER NOT NULL DEFAULT 0,
	source_kind TEXT NOT NULL,
	source TEXT NOT NULL,
	version TEXT NOT NULL DEFAULT '',
	previous_version TEXT NOT NULL DEFAULT '',
	environment TEXT NOT NULL DEFAULT '',
	previous_environment TEXT NOT NULL DEFAULT '',
	added_at INTEGER NOT NULL DEFAULT 0,
	manifest TEXT NOT NULL DEFAULT '',
	credential TEXT NOT NULL DEFAULT '',
	choices TEXT NOT NULL,
	failure TEXT NOT NULL DEFAULT '',
	unread TEXT NOT NULL DEFAULT '',
	unsettled TEXT NOT NULL DEFAULT ''
);
CREATE TABLE extensions_targets (
	extension TEXT NOT NULL,
	pos INTEGER NOT NULL,
	scheme TEXT NOT NULL,
	name TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	folders TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (extension, pos)
);
CREATE INDEX extensions_targets_name ON extensions_targets (scheme, name);`},
	// moving notes a move of its data while an update or a way back lasts.
	{Version: 2, SQL: `ALTER TABLE extensions_installed ADD COLUMN moving TEXT NOT NULL DEFAULT '';`},
	// says is what it last said of itself: how it stands and where its page is.
	{Version: 3, SQL: `ALTER TABLE extensions_installed ADD COLUMN says TEXT NOT NULL DEFAULT '';`},
	// fetched is how far the runs are that look for messages. extensions_found has, by the
	// extension's own ids, the messages that are written of a run which is not taken yet.
	{Version: 4, SQL: `
ALTER TABLE extensions_installed ADD COLUMN fetched TEXT NOT NULL DEFAULT '';
CREATE TABLE extensions_found (
	extension TEXT NOT NULL,
	id TEXT NOT NULL,
	PRIMARY KEY (extension, id)
) WITHOUT ROWID;`},
}

// choices are what the user chose, as the column holds it: the object that is shown,
// but for the settings, which are kept as texts, and what the manifest asks for, which
// is not looked at.
type choices struct {
	Settings map[string]string `json:"settings"`
	Sessions map[string]who    `json:"sessions"`
	Messages *messages         `json:"messages,omitempty"`
	Service  *onOff            `json:"service"` // null while nobody was asked
	Health   every             `json:"health"`
	Fetch    *fetch            `json:"fetch,omitempty"`
	Report   *reportEvery      `json:"report,omitempty"`
}

type who struct {
	All     bool     `json:"all"`
	Folders []string `json:"folders"`
}

type messages struct {
	Folders  []string `json:"folders"`
	Handling string   `json:"handling"`
	Task     string   `json:"task,omitempty"`
	Senders  who      `json:"senders"`
	// Events are those turned off or on by their codes; one that is not named is on.
	Events map[string]bool `json:"events"`
}

type onOff struct {
	On bool `json:"on"`
}

type every struct {
	Every string `json:"every"`
}

type fetch struct {
	On     bool  `json:"on"`
	Timing every `json:"timing"`
}

type reportEvery struct {
	On    bool   `json:"on"`
	Every string `json:"every"`
}

func whoOf(a extform.Allowed) who { return who{a.All, append([]string{}, a.Folders...)} }

func (w who) allowed() extform.Allowed {
	a := extform.Allowed{All: w.All}
	if len(w.Folders) > 0 {
		a.Folders = w.Folders
	}
	return a
}

func choicesOf(r extform.Record) choices {
	c := choices{Settings: map[string]string{}, Sessions: map[string]who{}, Health: every{extform.HealthEveryText(r.HealthEvery)}}
	for k, v := range r.Settings {
		c.Settings[k] = v
	}
	for k, a := range r.Allowed {
		c.Sessions[k] = whoOf(a)
	}
	if m := r.Messages; m != nil {
		c.Messages = &messages{Folders: append([]string{}, m.Folders...), Handling: m.Handling, Task: m.Task, Senders: whoOf(m.From), Events: map[string]bool{}}
		maps.Copy(c.Messages.Events, m.Events)
	}
	if r.ServiceAsked {
		c.Service = &onOff{!r.ServiceOff}
	}
	if r.Fetch != nil {
		c.Fetch = &fetch{r.Fetch.On, every{r.Fetch.EveryText()}}
	}
	if r.Report != nil {
		c.Report = &reportEvery{r.Report.On, r.Report.EveryText()}
	}
	return c
}

func (c choices) into(r *extform.Record) error {
	r.Settings, r.Allowed = map[string]string{}, map[string]extform.Allowed{}
	for k, v := range c.Settings {
		r.Settings[k] = v
	}
	for k, w := range c.Sessions {
		r.Allowed[k] = w.allowed()
	}
	if m := c.Messages; m != nil {
		r.Messages = &extform.Sending{Folders: m.Folders, Handling: m.Handling, Task: m.Task, From: m.Senders.allowed(), Events: m.Events}
	}
	if c.Service != nil {
		r.ServiceAsked, r.ServiceOff = true, !c.Service.On
	}
	r.HealthEvery, _ = extform.ParseHealthEvery(c.Health.Every) // what does not read is when it is looked at
	if c.Fetch != nil {
		chosen, err := manifest.FetchAt(c.Fetch.On, c.Fetch.Timing.Every)
		if err != nil {
			return err
		}
		r.Fetch = &chosen
	}
	if c.Report != nil {
		chosen, err := manifest.ReportAt(c.Report.On, c.Report.Every)
		if err != nil {
			return err
		}
		r.Report = &chosen
	}
	return nil
}

// Choices are what is chosen in r, in the form in which it is kept.
func Choices(r extform.Record) json.RawMessage {
	b, _ := json.Marshal(choicesOf(r))
	return b
}

// FromChoices puts what is chosen by text, as Choices gives it, into r in place of all
// that was chosen there.
func FromChoices(text json.RawMessage, r *extform.Record) error {
	var c choices
	if err := json.Unmarshal(text, &c); err != nil {
		return err
	}
	r.Messages, r.Fetch, r.Report, r.ServiceAsked, r.ServiceOff, r.HealthEvery = nil, nil, nil, false, false, 0
	return c.into(r)
}

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// Load reads every row, by the extension's name.
func Load(tx *store.Tx) (map[string]extform.Row, error) { return load(tx, columns) }

// LoadAsKept is Load for a program that works on a database which another version kept and
// nothing has brought to this one's tables: what a column says that is not there yet is
// empty. There is asked before.
func LoadAsKept(tx *store.Tx) (map[string]extform.Row, error) {
	q, err := tx.Query(`SELECT name FROM pragma_table_info('extensions_installed')`)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	there := map[string]bool{}
	for q.Next() {
		var name string
		if err := q.Scan(&name); err != nil {
			return nil, err
		}
		there[name] = true
	}
	if err := q.Err(); err != nil {
		return nil, err
	}
	from := slices.Clone(columns)
	for i, c := range from {
		if !there[c] {
			from[i] = "''" // each column that was added later is a text
		}
	}
	return load(tx, from)
}

// ServicesOn is how many extensions have a background service that is on; 0 in a database
// of a form without these rows.
func ServicesOn(tx *store.Tx) (on int, err error) {
	var there int
	err = tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'extensions_installed'`).Scan(&there)
	if err != nil || there == 0 {
		return 0, err
	}
	rows, err := LoadAsKept(tx)
	for _, r := range rows {
		if m, _ := manifest.Parse([]byte(r.Manifest), ""); m != nil && m.Service != nil && r.ServiceAsked && !r.ServiceOff {
			on++
		}
	}
	return on, err
}

// columns are those of extensions_installed, as load reads them.
var columns = []string{"name", "revision", "built_from", "source_kind", "source", "version", "previous_version", "environment", "previous_environment",
	"added_at", "manifest", "credential", "choices", "failure", "unread", "unsettled", "moving", "says", "fetched"}

func load(tx *store.Tx, from []string) (map[string]extform.Row, error) {
	q, err := tx.Query(`SELECT ` + strings.Join(from, ", ") + ` FROM extensions_installed`)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	out := map[string]extform.Row{}
	for q.Next() {
		var name, credential, chosen, says, fetched string
		var added int64
		var r extform.Row
		if err := q.Scan(&name, &r.Revision, &r.BuiltFrom, &r.Source.Kind, &r.Source.Address, &r.Version, &r.Previous, &r.Environment, &r.PreviousEnvironment,
			&added, &r.Manifest, &credential, &chosen, &r.Failure, &r.Unread, &r.Unsettled, &r.Moving, &says, &fetched); err != nil {
			return nil, err
		}
		if added != 0 {
			r.Added = time.UnixMilli(added).UTC()
		}
		if says != "" {
			_ = json.Unmarshal([]byte(says), &r.Says) // what does not read was not said
		}
		if fetched != "" {
			_ = json.Unmarshal([]byte(fetched), &r.Fetched) // what does not read begins anew
		}
		var c choices
		err := json.Unmarshal([]byte(chosen), &c)
		if err == nil {
			err = c.into(&r.Record)
		}
		if err != nil && r.Unread == "" {
			r.Unread = fmt.Sprintf("what was chosen for it cannot be read: %v", err)
		}
		if r.Credential = credential; r.Messages != nil {
			r.Messages.Credential = credential
			r.Messages.Subscribe, r.Messages.Inbox, r.Messages.Interface = manifest.TakenUp(r.Manifest)
			r.Messages.Sends = manifest.TakenUpSends(r.Manifest)
		}
		out[name] = r
	}
	return out, q.Err()
}

// Save writes the row of the extension name.
func Save(tx *store.Tx, name string, r extform.Row) error {
	query, args := saved(name, r)
	_, err := tx.Exec(query, args...)
	return err
}

// Same says whether two records are kept as one and the same, but for the credential,
// which the warden makes anew where the one it was given is not the one in its file.
func Same(a, b extform.Record) bool {
	bare := func(r extform.Record) []any {
		if r.Messages != nil {
			m := *r.Messages
			m.Credential = ""
			r.Messages = &m
		}
		_, args := saved("", extform.Row{Record: r})
		return args
	}
	return slices.Equal(bare(a), bare(b))
}

func saved(name string, r extform.Row) (query string, args []any) {
	credential := r.Credential
	if r.Messages != nil && r.Messages.Credential != "" {
		credential = r.Messages.Credential
	}
	chosen, _ := json.Marshal(choicesOf(r.Record))
	says := ""
	if r.Says != (extform.Says{}) {
		b, _ := json.Marshal(r.Says)
		says = string(b)
	}
	fetched := ""
	if r.Fetched != (extform.Fetched{}) {
		b, _ := json.Marshal(r.Fetched)
		fetched = string(b)
	}
	return `INSERT OR REPLACE INTO extensions_installed (name, revision, built_from, source_kind, source, version, previous_version, environment,
		previous_environment, added_at, manifest, credential, choices, failure, unread, unsettled, moving, says, fetched) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		[]any{name, r.Revision, r.BuiltFrom, r.Source.Kind, r.Source.Address, r.Version, r.Previous, r.Environment, r.PreviousEnvironment, ms(r.Added), r.Manifest,
			credential, string(chosen), r.Failure, r.Unread, r.Unsettled, r.Moving, says, fetched}
}

// Remove takes the row of the extension name away, with the targets it registered.
func Remove(tx *store.Tx, name string) error {
	_, err := tx.Exec(`DELETE FROM extensions_installed WHERE name = ?`, name)
	_, terr := tx.Exec(`DELETE FROM extensions_targets WHERE extension = ?`, name)
	return errors.Join(err, terr, ForgetFound(tx, name))
}

// Found says whether a run of the extension name that was not taken had its message id written.
func Found(tx *store.Tx, name, id string) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM extensions_found WHERE extension = ? AND id = ?`, name, id).Scan(&n)
	return n > 0, err
}

// NoteFound notes that these messages are written, and ForgetFound forgets all of them.
func NoteFound(tx *store.Tx, name string, ids []string) error {
	for _, id := range ids {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO extensions_found (extension, id) VALUES (?, ?)`, name, id); err != nil {
			return err
		}
	}
	return nil
}

func ForgetFound(tx *store.Tx, name string) error {
	_, err := tx.Exec(`DELETE FROM extensions_found WHERE extension = ?`, name)
	return err
}

// SetTargets puts the targets of the scheme that the extension name registers in place
// of its earlier ones.
func SetTargets(tx *store.Tx, name, scheme string, targets []extform.Target) error {
	all, err := Targets(tx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM extensions_targets WHERE extension = ?`, name); err != nil {
		return err
	}
	keep := slices.DeleteFunc(slices.Clone(all[name]), func(t extform.Target) bool { return t.Scheme == scheme })
	for i, t := range append(keep, targets...) {
		folders := ""
		if len(t.Folders) > 0 {
			b, _ := json.Marshal(t.Folders)
			folders = string(b)
		}
		if _, err := tx.Exec(`INSERT INTO extensions_targets (extension, pos, scheme, name, title, folders) VALUES (?, ?, ?, ?, ?, ?)`,
			name, i, t.Scheme, t.Name, t.Title, folders); err != nil {
			return err
		}
	}
	return nil
}

// Targets are the targets of each extension, by its name, in the order it gave them.
func Targets(tx *store.Tx) (map[string][]extform.Target, error) {
	q, err := tx.Query(`SELECT extension, scheme, name, title, folders FROM extensions_targets ORDER BY extension, pos`)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	out := map[string][]extform.Target{}
	for q.Next() {
		var ext, folders string
		var t extform.Target
		if err := q.Scan(&ext, &t.Scheme, &t.Name, &t.Title, &folders); err != nil {
			return nil, err
		}
		if folders != "" {
			_ = json.Unmarshal([]byte(folders), &t.Folders)
		}
		out[ext] = append(out[ext], t)
	}
	return out, q.Err()
}

// There says whether the database keeps the installed extensions; one of an earlier form
// does not.
func There(tx *sql.Tx) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'extensions_installed'`).Scan(&n)
	return n > 0, err
}

// InUse are the versions of the installed extensions by their names, read from the
// database as it stands, for a program that works on it without a warden; none where it
// is of a form without these rows, and none for one that runs in a folder of the user's.
func InUse(tx *sql.Tx) (map[string]string, error) {
	if there, err := There(tx); err != nil || !there {
		return nil, err
	}
	rows, err := tx.Query(`SELECT name, version FROM extensions_installed WHERE version != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, version string
		if err := rows.Scan(&name, &version); err != nil {
			return nil, err
		}
		out[name] = version
	}
	return out, rows.Err()
}
