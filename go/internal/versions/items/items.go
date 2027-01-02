// Package items keeps the rows of whatever has versions on the host: for each
// version what is known of it, and for each kind how its checks and its switches
// stand. The parts of the updates decide; what they decided is read and written
// here, in one form for every kind.
package items

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/logx"
	"nestbox/internal/releases/choice"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// Module is the module whose tables these are, which the holds and the waiting
// actions of the parts name too.
const Module = "versions"

// The kinds that have rows. Of each there is one on the host, which has the
// kind's own word for its name.
const (
	Claude  = "claude"
	Nestbox = "nestbox"
)

// Extension is the kind of the installed extensions, whose own module keeps their rows.
const Extension = "extension"

// What the texts and the documents say of these kinds.
var (
	OfClaude = decl.VersionKind{Name: Claude, Program: "Claude Code", Trial: "canary", Scheduled: true, Back: "the last usable version",
		Doc: "The versions of Claude Code, from the channel that its own setting names, verified by the signature, the size and the SHA-256 of the release."}
	OfNestbox = decl.VersionKind{Name: Nestbox, Program: "nestbox", Trial: "trial", Scheduled: true, Back: "the version before",
		Doc: "The versions of nestbox itself, from its published releases, verified by the signature and the signed SHA-256."}
	OfExtension = decl.VersionKind{Name: Extension, Program: "extension", Back: "the version before, by `nestbox extensions update <name> --back`",
		Doc: "The versions of an installed extension, from the repository that it was added from, held against its manifest and prepared."}
)

// The states of a version.
const (
	Available   = "available"   // found, and not fetched
	Downloading = "downloading" // being fetched and verified
	Verified    = "verified"    // on the host, its content the published one
	Trial       = "trial"       // in use somewhere, to be judged there
	InUse       = "in_use"
	Refused     = choice.Refused // its content failed the verification
	Bad         = choice.Bad     // it did not run here
	Held        = choice.Held    // it runs, but something stands against its use
)

// Why a new Claude Code is bad, for either part.
const (
	DidNotRun = "did_not_run"
	NotOnline = "not_online"
)

// SetAside says that a version stands aside, with the reason.
func (it *Item) SetAside() bool {
	return it != nil && (it.State == Refused || it.State == Bad || it.State == Held)
}

// Item is what is kept of one version.
type Item struct {
	State, Reason string
	// SHA is the SHA-256 of its executable; of a refused version, the mark of what
	// the site had for it, by which another state of that is known.
	SHA string
	// PlacedAt is when its files came to their place, VerifiedAt when they were
	// found to be the published ones; a kind that does both at once has one.
	PlacedAt, VerifiedAt time.Time
	RanHere              bool // a service ran it on this host
	// HeldBy is the version of nestbox that holds or refused it, which another one
	// tries once more.
	HeldBy string
	// Asked is the update that asked for it, while that goes on; nil when none
	// did.
	Asked *Asked
}

// Asked is an update that somebody asked for: by whom, and with which options.
type Asked struct {
	Now bool             `json:"now,omitempty"` // without waiting for idle folders
	By  *switchlog.Asker `json:"by,omitempty"`
}

// Checks is how the checks and the switches of a kind stand.
type Checks struct {
	Channel, InUse, Previous string
	InUseSince               time.Time
	LastCheck, LastSuccess   time.Time
	FailingSince             time.Time
	// Outcome is what the last check came to, a word of coredecl's, Reason the code
	// that goes with it and Found the version that it found.
	Outcome, Reason, Found string
	// WaitingSince is since when the switch waits for idle folders.
	WaitingSince time.Time
	Waits        *Waiting
	Rollout      json.RawMessage // the switch under way, as the kind's part writes it
	LastSwitch   *Switch
}

// Waiting is a release that waits for the user.
type Waiting struct {
	Version string `json:"version"`
	Minimum string `json:"minimum,omitempty"` // the lowest version of a running part that comes to it by itself, or of Claude Code
	First   string `json:"first,omitempty"`   // the version to go to before it
	Reason  string `json:"reason"`
	// Of are what is concerned: the extensions that do not run on it, or, of a conversion,
	// the folders whose services alone make it one. Names are those extensions' names alone,
	// and Named says that a command of it has the name of each.
	Of    []string `json:"of,omitempty"`
	Names []string `json:"names,omitempty"`
	Named bool     `json:"named,omitempty"`
}

// Switch is the last switch of a kind, once it has ended.
type Switch struct {
	// ID is that of the last journal whose end was taken note of; an update without a
	// journal keeps it, so that the end is not told once more.
	ID      string           `json:"id,omitempty"`
	From    string           `json:"from,omitempty"`
	To      string           `json:"to"`
	Outcome string           `json:"outcome"` // as a journal's result has it
	Stage   string           `json:"stage,omitempty"`
	Code    string           `json:"code,omitempty"`
	Detail  string           `json:"detail,omitempty"`
	At      time.Time        `json:"at"`
	By      *switchlog.Asker `json:"by,omitempty"` // nil: it came by itself
	// Told: the session that asked for it was told how it ended.
	Told bool `json:"told,omitempty"`
	// ExtensionsTold: also what became of the extensions that rested after it.
	ExtensionsTold bool `json:"extensions_told,omitempty"`
}

// Declare adds the tables of the rows to the module's declarations.
func Declare(d *decl.Decl) {
	d.VersionKind(OfClaude, OfNestbox, OfExtension)
	d.Table("versions_items", "versions_checks", "versions_online")
	d.Migration(migrations...)
}

// migrations make the tables. The second takes the former ones away, after the
// converter has carried their rows over; the third holds the services that were online
// when a switch of nestbox began (package versions/nestbox).
var migrations = []decl.Migration{{Version: 1, SQL: `
CREATE TABLE versions_items (
	kind TEXT NOT NULL,
	name TEXT NOT NULL,
	version TEXT NOT NULL,
	state TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	sha256 TEXT NOT NULL DEFAULT '',
	placed_at INTEGER NOT NULL DEFAULT 0,
	verified_at INTEGER NOT NULL DEFAULT 0,
	ran_here INTEGER NOT NULL DEFAULT 0,
	held_by TEXT NOT NULL DEFAULT '',
	asked TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (kind, name, version)
);
CREATE TABLE versions_checks (
	kind TEXT NOT NULL,
	name TEXT NOT NULL,
	channel TEXT NOT NULL DEFAULT '',
	in_use TEXT NOT NULL DEFAULT '',
	in_use_since INTEGER NOT NULL DEFAULT 0,
	previous TEXT NOT NULL DEFAULT '',
	last_check_at INTEGER NOT NULL DEFAULT 0,
	last_outcome TEXT NOT NULL DEFAULT '',
	last_reason TEXT NOT NULL DEFAULT '',
	last_found TEXT NOT NULL DEFAULT '',
	last_success_at INTEGER NOT NULL DEFAULT 0,
	failing_since INTEGER NOT NULL DEFAULT 0,
	waiting_since INTEGER NOT NULL DEFAULT 0,
	waits TEXT NOT NULL DEFAULT '',
	rollout TEXT NOT NULL DEFAULT '',
	last_switch TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (kind, name)
);`},
	{Version: 2, MinReader: 2, SQL: `
DROP TABLE IF EXISTS claudever_versions;
DROP TABLE IF EXISTS claudever_state;
DROP TABLE IF EXISTS selfupdate_versions;
DROP TABLE IF EXISTS selfupdate_state;
DELETE FROM schema WHERE module IN ('claudever', 'selfupdate');`},
	{Version: 3, SQL: `
CREATE TABLE versions_online (
	switch TEXT NOT NULL,
	folder TEXT NOT NULL,
	PRIMARY KEY (switch, folder)
);`}}

// Rows reads and writes the rows of one kind, each call within the
// transaction it is given.
type Rows struct {
	kind string
	log  *logx.Logger
}

// Of are the rows of a kind.
func Of(kind string, log *logx.Logger) *Rows { return &Rows{kind: kind, log: log} }

// Items are the versions of the kind.
func (r *Rows) Items(tx *store.Tx) (map[string]*Item, error) {
	rows, err := tx.Query(`SELECT version, state, reason, sha256, placed_at, verified_at, ran_here, held_by, asked
		FROM versions_items WHERE kind = ?`, r.kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*Item{}
	for rows.Next() {
		var (
			it               Item
			version, asked   string
			placed, verified int64
		)
		if err := rows.Scan(&version, &it.State, &it.Reason, &it.SHA, &placed, &verified, &it.RanHere, &it.HeldBy, &asked); err != nil {
			return nil, fmt.Errorf("a version of %s: %w", r.kind, err)
		}
		it.PlacedAt, it.VerifiedAt = timeOf(placed), timeOf(verified)
		it.Asked = read[Asked](r, "asked", asked)
		out[version] = &it
	}
	return out, rows.Err()
}

// Put writes what is known of a version; nil takes its row away.
func (r *Rows) Put(tx *store.Tx, version string, it *Item) error {
	if it == nil {
		_, err := tx.Exec(`DELETE FROM versions_items WHERE kind = ? AND version = ?`, r.kind, version)
		return err
	}
	_, err := tx.Exec(`INSERT OR REPLACE INTO versions_items (kind, name, version, state, reason, sha256, placed_at, verified_at,
		ran_here, held_by, asked) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.kind, r.kind, version, it.State, it.Reason, it.SHA,
		millis(it.PlacedAt), millis(it.VerifiedAt), it.RanHere, it.HeldBy, text(it.Asked))
	return err
}

// Checks is the row of the kind's checks and switches; false while there is
// none.
func (r *Rows) Checks(tx *store.Tx) (Checks, bool, error) {
	var (
		c                                     Checks
		waits, rollout, last                  string
		since, checked, success, failing, idl int64
	)
	err := tx.QueryRow(`SELECT channel, in_use, in_use_since, previous, last_check_at, last_outcome, last_reason, last_found, last_success_at,
		failing_since, waiting_since, waits, rollout, last_switch FROM versions_checks WHERE kind = ?`, r.kind).
		Scan(&c.Channel, &c.InUse, &since, &c.Previous, &checked, &c.Outcome, &c.Reason, &c.Found, &success, &failing, &idl, &waits, &rollout, &last)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return Checks{}, false, nil
	case err != nil:
		return Checks{}, false, fmt.Errorf("the checks of %s: %w", r.kind, err)
	}
	c.InUseSince, c.LastCheck, c.LastSuccess = timeOf(since), timeOf(checked), timeOf(success)
	c.FailingSince, c.WaitingSince = timeOf(failing), timeOf(idl)
	c.Outcome, c.Reason = outcomeRead(c.Outcome, c.Reason)
	c.Waits, c.LastSwitch = read[Waiting](r, "waits", waits), read[Switch](r, "last_switch", last)
	if rollout != "" {
		c.Rollout = json.RawMessage(rollout)
	}
	return c, true, nil
}

// PutChecks writes that row.
func (r *Rows) PutChecks(tx *store.Tx, c Checks) error {
	_, err := tx.Exec(`INSERT OR REPLACE INTO versions_checks (kind, name, channel, in_use, in_use_since, previous, last_check_at, last_outcome,
		last_reason, last_found, last_success_at, failing_since, waiting_since, waits, rollout, last_switch)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.kind, r.kind, c.Channel, c.InUse, millis(c.InUseSince), c.Previous,
		millis(c.LastCheck), c.Outcome, c.Reason, c.Found, millis(c.LastSuccess), millis(c.FailingSince), millis(c.WaitingSince),
		text(c.Waits), string(c.Rollout), text(c.LastSwitch))
	return err
}

// read is what a column holds as JSON, nil for nothing. What cannot be read is
// dropped: it holds up neither the rest of the row nor the start.
func read[T any](r *Rows, column, text string) *T {
	if text == "" {
		return nil
	}
	v := new(T)
	if err := json.Unmarshal([]byte(text), v); err != nil {
		r.log.WarnErr("versions.rows", err, "a stored value of the versions is unreadable and is dropped", "kind", r.kind, "column", column)
		return nil
	}
	return v
}

func text[T any](v *T) string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v) // texts, marks and times always encode
	return string(b)
}

// millis and timeOf are a time as it is stored; 0 stands for none.
func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func timeOf(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
