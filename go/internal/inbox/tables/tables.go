// Package tables is the inbox's tables in the database: their migrations,
// how values are kept in them, and the questions to them that need no
// message's record.
package tables

import (
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/store"
)

// Declare declares the inbox's tables and their migrations.
func Declare(d *decl.Decl) {
	d.Table("inbox_messages", "inbox_history", "inbox_subscriptions", "inbox_progress", "inbox_items", "inbox_told", "extension_people")
	d.Migration(Migrations...)
}

// Migrations make and change the inbox's tables, in order.
var Migrations = []decl.Migration{
	{Version: 1, SQL: `
CREATE TABLE inbox_messages (
	id TEXT PRIMARY KEY,
	schema INTEGER NOT NULL,
	kind TEXT NOT NULL,
	source_type TEXT NOT NULL,
	source_id TEXT NOT NULL DEFAULT '',
	source_address TEXT NOT NULL DEFAULT '',
	source_folder TEXT NOT NULL DEFAULT '',
	target_type TEXT NOT NULL,
	target_address TEXT NOT NULL DEFAULT '',
	target_folder TEXT NOT NULL DEFAULT '',
	target_session TEXT NOT NULL DEFAULT '',
	body TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	reply_to TEXT NOT NULL DEFAULT '',
	event TEXT NOT NULL DEFAULT '',
	labels TEXT NOT NULL DEFAULT '',
	expires_at INTEGER,
	source_msg_id TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX inbox_messages_dedup ON inbox_messages (source_type, source_id, source_msg_id) WHERE source_msg_id != '';
CREATE INDEX inbox_messages_created ON inbox_messages (created_at);
CREATE TABLE inbox_history (
	msg_id TEXT PRIMARY KEY REFERENCES inbox_messages (id) ON DELETE CASCADE,
	state TEXT NOT NULL,
	state_changed_at INTEGER NOT NULL,
	unread_since INTEGER NOT NULL,
	claimed_by TEXT NOT NULL DEFAULT '',
	claimed_at INTEGER NOT NULL DEFAULT 0,
	read_by TEXT NOT NULL DEFAULT '',
	notices TEXT NOT NULL DEFAULT '',
	target_removed INTEGER NOT NULL DEFAULT 0,
	steps TEXT NOT NULL DEFAULT ''
);
CREATE INDEX inbox_history_state ON inbox_history (state);
CREATE TABLE inbox_subscriptions (
	session TEXT NOT NULL,
	pos INTEGER NOT NULL,
	item TEXT NOT NULL,
	PRIMARY KEY (session, pos)
);`},
	// What extensions take: how far each handover is, and how an extension's
	// own message ended, in a message of the kind status.
	{Version: 2, SQL: `
CREATE TABLE inbox_progress (
	msg_id TEXT NOT NULL REFERENCES inbox_messages (id) ON DELETE CASCADE,
	receiver TEXT NOT NULL,
	kind TEXT NOT NULL,
	tries INTEGER NOT NULL DEFAULT 0,
	faults INTEGER NOT NULL DEFAULT 0,
	last_at INTEGER NOT NULL DEFAULT 0,
	next_at INTEGER NOT NULL DEFAULT 0,
	result TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (msg_id, receiver)
);
ALTER TABLE inbox_messages ADD COLUMN ended TEXT NOT NULL DEFAULT '';`},
	// What a message is beside its text: lowered to information only by its
	// sender (handling), brought in or carried by an inbox extension (via, with
	// sender, who wrote it, and group_name, the group it was sent to), and the
	// account it belongs to. Of its status: the session that has it, since when
	// its retention counts, why no session gets it by itself, who looked at it,
	// whether it was answered. The people each inbox extension registered; since
	// when an item stands in a delivery list; what a session or the host was told.
	{Version: 3, SQL: `
ALTER TABLE inbox_messages ADD COLUMN handling TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox_messages ADD COLUMN via TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox_messages ADD COLUMN sender TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox_messages ADD COLUMN group_name TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox_messages ADD COLUMN organization TEXT NOT NULL DEFAULT '';
DROP INDEX inbox_messages_dedup;
CREATE UNIQUE INDEX inbox_messages_dedup ON inbox_messages (source_type, source_id, via, source_msg_id) WHERE source_msg_id != '';
ALTER TABLE inbox_history ADD COLUMN session TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox_history ADD COLUMN ended_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE inbox_history ADD COLUMN unclaimed TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox_history ADD COLUMN unclaimed_session TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox_history ADD COLUMN unclaimed_since INTEGER NOT NULL DEFAULT 0;
ALTER TABLE inbox_history ADD COLUMN looked TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox_history ADD COLUMN answered INTEGER NOT NULL DEFAULT 0;
ALTER TABLE inbox_history ADD COLUMN remote TEXT NOT NULL DEFAULT '';
CREATE TABLE extension_people (
	extension TEXT NOT NULL,
	pos INTEGER NOT NULL,
	name TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	folders TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (extension, pos)
);
CREATE INDEX extension_people_name ON extension_people (name);
CREATE TABLE inbox_items (
	list TEXT NOT NULL,
	item TEXT NOT NULL,
	since INTEGER NOT NULL,
	PRIMARY KEY (list, item)
);
CREATE TABLE inbox_told (
	what TEXT NOT NULL,
	way TEXT NOT NULL DEFAULT '',
	receiver TEXT NOT NULL DEFAULT '',
	at INTEGER NOT NULL DEFAULT 0,
	times INTEGER NOT NULL DEFAULT 0,
	since INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (what, way, receiver)
);`},
	// What the columns above took the place of goes. A question, a delivery and
	// a notice of one message for one session each have a row of progress, a
	// notice also without a message; opened says that its line opened the
	// session, one_line that one line was given and not the message.
	{Version: 4, MinReader: 2, SQL: `
ALTER TABLE inbox_history DROP COLUMN claimed_by;
ALTER TABLE inbox_history DROP COLUMN claimed_at;
ALTER TABLE inbox_history DROP COLUMN read_by;
CREATE TABLE inbox_progress_next (
	msg_id TEXT NOT NULL DEFAULT '',
	receiver TEXT NOT NULL,
	kind TEXT NOT NULL,
	tries INTEGER NOT NULL DEFAULT 0,
	faults INTEGER NOT NULL DEFAULT 0,
	last_at INTEGER NOT NULL DEFAULT 0,
	next_at INTEGER NOT NULL DEFAULT 0,
	result TEXT NOT NULL DEFAULT '',
	opened INTEGER NOT NULL DEFAULT 0,
	one_line INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (msg_id, receiver, kind)
);
INSERT INTO inbox_progress_next (msg_id, receiver, kind, tries, faults, last_at, next_at, result)
	SELECT msg_id, receiver, kind, tries, faults, last_at, next_at, result FROM inbox_progress ORDER BY rowid;
DROP TABLE inbox_progress;
ALTER TABLE inbox_progress_next RENAME TO inbox_progress;
CREATE TRIGGER inbox_progress_gone AFTER DELETE ON inbox_messages BEGIN DELETE FROM inbox_progress WHERE msg_id = old.id; END;`},
}

// MS is a time as the tables keep it, in milliseconds; 0 for none.
func MS(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// FromMS reads a time MS wrote.
func FromMS(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v).UTC()
}

// JSONText is v as a column keeps it: "" for an empty list.
func JSONText(v any) string {
	if x, ok := v.(json.RawMessage); ok {
		return string(x)
	}
	if r := reflect.ValueOf(v); r.Kind() == reflect.Slice && r.Len() == 0 {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// FromJSON reads what JSONText wrote into v.
func FromJSON(s string, v any) {
	if s != "" {
		_ = json.Unmarshal([]byte(s), v)
	}
}

// InStates is the where clause of messages in one of the states.
func InStates(states ...string) (string, []any) {
	args := make([]any, len(states))
	for i, s := range states {
		args[i] = s
	}
	return "h.state IN (" + strings.TrimSuffix(strings.Repeat("?, ", len(states)), ", ") + ")", args
}

// BySourceMsg finds a message by its source, the inbox extension that
// brought it in, and the sender's own id.
func BySourceMsg(tx *store.Tx, srcType, srcID, via, msgID string) (string, bool, error) {
	var id string
	err := tx.QueryRow(`SELECT id FROM inbox_messages WHERE source_type = ? AND source_id = ? AND via = ? AND source_msg_id = ?`,
		srcType, srcID, via, msgID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

// The rows of progress of the kind delivery: a session was given a message, in
// a turn that has not ended.
const (
	kindDelivery = string(plan.KindDelivery)
	stageGiven   = string(plan.Given)
)

// Give records that the session was given a message at a time of its turn.
func Give(tx *store.Tx, id, session string, at time.Time) error {
	_, err := tx.Exec(`INSERT OR REPLACE INTO inbox_progress (msg_id, receiver, kind, last_at, result) VALUES (?, ?, ?, ?, ?)`,
		id, session, kindDelivery, MS(at), stageGiven)
	return err
}

// Settle ends what the session was given up to a time, since its turn ended by
// then; with ids these messages alone.
func Settle(tx *store.Tx, session string, until time.Time, ids ...string) error {
	q := `DELETE FROM inbox_progress WHERE kind = ? AND receiver = ? AND last_at <= ?`
	args := []any{kindDelivery, session, MS(until)}
	if len(ids) > 0 {
		q += ` AND msg_id IN (` + strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ") + `)`
		for _, id := range ids {
			args = append(args, id)
		}
	}
	_, err := tx.Exec(q, args...)
	return err
}

// SettleMessage ends that a message was given, whoever has it.
func SettleMessage(tx *store.Tx, id string) error {
	_, err := tx.Exec(`DELETE FROM inbox_progress WHERE kind = ? AND msg_id = ?`, kindDelivery, id)
	return err
}

// Given is a message that a session was given in a turn that has not ended.
type Given struct {
	ID, Session  string
	At           time.Time
	Organization string // the account of the message
}

// InTurn are the messages given in turns that have not ended.
func InTurn(tx *store.Tx) ([]Given, error) {
	rows, err := tx.Query(`SELECT p.msg_id, p.receiver, p.last_at, m.organization FROM inbox_progress p
		JOIN inbox_messages m ON m.id = p.msg_id WHERE p.kind = ? ORDER BY p.rowid`, kindDelivery)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Given
	for rows.Next() {
		var g Given
		var at int64
		if err := rows.Scan(&g.ID, &g.Session, &at, &g.Organization); err != nil {
			return nil, err
		}
		g.At = FromMS(at)
		out = append(out, g)
	}
	return out, rows.Err()
}

// Count is the number of messages held.
func Count(tx *store.Tx) (int, error) {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM inbox_messages`).Scan(&n)
	return n, err
}

// CountIn is the number of messages in a state.
func CountIn(tx *store.Tx, state string) (int, error) {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM inbox_history WHERE state = ?`, state).Scan(&n)
	return n, err
}

// Accounts is how many messages belong to each account.
func Accounts(tx *store.Tx) (map[string]int, error) {
	rows, err := tx.Query(`SELECT organization, count(*) FROM inbox_messages GROUP BY organization`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var organization string
		var n int
		if err := rows.Scan(&organization, &n); err != nil {
			return nil, err
		}
		out[organization] = n
	}
	return out, rows.Err()
}

// DeleteEnded deletes up to n messages in the states ended, those first whose
// retention began first; n < 0 deletes those whose retention began before cutoff. One
// that a session was given in a turn that has not ended stays.
func DeleteEnded(tx *store.Tx, n int, cutoff time.Time, ended ...string) (int, error) {
	w, args := InStates(ended...)
	w = strings.ReplaceAll(w, "h.", "")
	q := `DELETE FROM inbox_messages WHERE id IN (SELECT msg_id FROM inbox_history WHERE ` + w +
		` AND msg_id NOT IN (SELECT msg_id FROM inbox_progress WHERE kind = '` + kindDelivery + `')`
	if n < 0 {
		q += ` AND ended_at < ?)`
		args = append(args, MS(cutoff))
	} else {
		q += ` ORDER BY ended_at, msg_id LIMIT ?)`
		args = append(args, n)
	}
	res, err := tx.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	d, err := res.RowsAffected()
	return int(d), err
}

// Remove deletes one message.
func Remove(tx *store.Tx, id string) error {
	_, err := tx.Exec(`DELETE FROM inbox_messages WHERE id = ?`, id)
	return err
}

// NextExpiry is the earliest end of validity of a message in a state.
func NextExpiry(tx *store.Tx, state string) (time.Time, bool, error) {
	var v sql.NullInt64
	err := tx.QueryRow(`SELECT min(m.expires_at) FROM inbox_messages m JOIN inbox_history h ON h.msg_id = m.id
		WHERE m.expires_at IS NOT NULL AND h.state = ?`, state).Scan(&v)
	if err != nil || !v.Valid {
		return time.Time{}, false, err
	}
	return FromMS(v.Int64), true, nil
}

// OwnItems are a session's own subscription items, in order.
func OwnItems(tx *store.Tx, session string) ([]any, error) {
	rows, err := tx.Query(`SELECT item FROM inbox_subscriptions WHERE session = ? ORDER BY pos`, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []any
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		var it any
		if json.Unmarshal([]byte(s), &it) == nil {
			out = append(out, it)
		}
	}
	return out, rows.Err()
}

// SetOwnItems replaces a session's own items.
func SetOwnItems(tx *store.Tx, session string, items []any) error {
	if _, err := tx.Exec(`DELETE FROM inbox_subscriptions WHERE session = ?`, session); err != nil {
		return err
	}
	for i, it := range items {
		b, err := json.Marshal(it)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO inbox_subscriptions (session, pos, item) VALUES (?, ?, ?)`, session, i, string(b)); err != nil {
			return err
		}
	}
	return nil
}

// Subscribers are the sessions that keep items of their own.
func Subscribers(tx *store.Tx) ([]string, error) {
	rows, err := tx.Query(`SELECT DISTINCT session FROM inbox_subscriptions ORDER BY session`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
