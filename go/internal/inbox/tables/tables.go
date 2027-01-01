// Package tables is the inbox's tables in the database: their migrations,
// how values are kept in them, and the questions to them that need no
// message's record.
package tables

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/store"
)

// Declare declares the inbox's tables and their migrations.
func Declare(d *decl.Decl) {
	d.Table("inbox_messages", "inbox_history", "inbox_progress", "inbox_items", "inbox_told")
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
	// whether it was answered. Since when an item stands in a delivery list; what a
	// session or the host was told.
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
	// What the columns above took the place of goes, and what the sessions had come
	// into them of their own, which stands in the delivery lists now. A question, a delivery and
	// a notice of one message for one session each have a row of progress, a
	// notice also without a message; opened says that its line opened the
	// session, one_line that one line was given and not the message.
	{Version: 4, MinReader: 2, SQL: `
ALTER TABLE inbox_history DROP COLUMN claimed_by;
ALTER TABLE inbox_history DROP COLUMN claimed_at;
ALTER TABLE inbox_history DROP COLUMN read_by;
DROP TABLE inbox_subscriptions;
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
	// What the user knows a message again by, where its sender gave it.
	{Version: 5, SQL: `ALTER TABLE inbox_messages ADD COLUMN title TEXT NOT NULL DEFAULT '';`},
	// The extension that carries a message to a target of its own, apart from the one that
	// brought it in (via): one can be handed over to a target of another. told is the state
	// that the extension which wrote a message was told of last; what is not told yet is
	// looked for each time that something changed. 0.4.1 told of a message that expired or
	// was marked done or skipped, and not of one that a session had read or claimed: that is
	// the end of it now, and still to be told.
	{Version: 6, SQL: `
ALTER TABLE inbox_messages ADD COLUMN target_via TEXT NOT NULL DEFAULT '';
UPDATE inbox_messages SET target_via = via WHERE target_type = 'person';
ALTER TABLE inbox_history ADD COLUMN told TEXT NOT NULL DEFAULT '';
UPDATE inbox_history SET told = state;
UPDATE inbox_history SET told = 'unread' WHERE state = 'read' AND msg_id IN (SELECT id FROM inbox_messages WHERE source_type = 'extension')
	AND CASE WHEN json_valid(steps) THEN (SELECT json_extract(value, '$.state') FROM json_each(steps)
		WHERE json_extract(value, '$.state') IS NOT NULL ORDER BY key DESC LIMIT 1) END IN ('read', 'in_progress');
CREATE INDEX inbox_history_untold ON inbox_history (msg_id) WHERE told != state;`},
	// The request of an extension that wrote a message, by which one that comes again, as
	// its answer was lost, is known. An extension's own id of a message is looked for
	// whomever it was from.
	{Version: 7, SQL: `
ALTER TABLE inbox_history ADD COLUMN request TEXT NOT NULL DEFAULT '';
CREATE INDEX inbox_history_request ON inbox_history (request) WHERE request != '';
CREATE INDEX inbox_messages_own ON inbox_messages (source_msg_id) WHERE source_msg_id != '';`},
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

// Listed leaves out what no list of the inbox has: what nestbox itself tells an extension, of
// an event or of a new state of its own message, but for those that failed.
const Listed = ` AND NOT (m.kind IN ('event', 'state') AND m.target_type = 'extension' AND h.state != 'failed')`

// InStates is the where clause of messages in one of the states.
func InStates(states ...string) (string, []any) {
	args := make([]any, len(states))
	for i, s := range states {
		args[i] = s
	}
	return "h.state IN (" + strings.TrimSuffix(strings.Repeat("?, ", len(states)), ", ") + ")", args
}

// BySourceMsg finds the message of a source that no extension brought in by the sender's own
// id; "" for none.
func BySourceMsg(tx *store.Tx, srcType, srcID, msgID string) (id string, err error) {
	err = tx.QueryRow(`SELECT id FROM inbox_messages WHERE source_type = ? AND source_id = ? AND via = '' AND source_msg_id = ?`, srcType, srcID, msgID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// The rows of progress of the kind delivery: a session was given a message, in
// a turn that has not ended.
const (
	kindDelivery = string(plan.KindDelivery)
	stageGiven   = string(plan.Given)
)

// Row is one row of progress: how far a message is with one receiver, by the ids that
// the tables keep. Stage is one of the plan's; of an item it is why the last try did not
// hand it over.
type Row struct {
	Message, Receiver string
	Kind              plan.Kind
	Stage             string
	At, Next          time.Time
	OneLine           bool
	// New: the line opened the session, by its first prompt. Receiver is its address
	// without the host until its id is known.
	New bool
	// Unseen: the line went a way that the user does not see.
	Unseen bool
	// Shown: the user was shown the message in the session.
	Shown bool
	// PutOff: the extension that an item is for could not take it before.
	PutOff bool
}

// stageWoken is how the stage of a line that went by the hook is kept.
const stageWoken = "woken"

// stageSeen is how the stage of a message that was given and that the user was shown is kept.
const stageSeen = "given_seen"

// Rows are the rows of progress, the earliest begun first.
func Rows(tx *store.Tx) ([]Row, error) {
	rows, err := tx.Query(`SELECT msg_id, receiver, kind, result, last_at, next_at, one_line, opened, tries > faults FROM inbox_progress ORDER BY last_at, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		var at, next int64
		if err := rows.Scan(&r.Message, &r.Receiver, &r.Kind, &r.Stage, &at, &next, &r.OneLine, &r.New, &r.PutOff); err != nil {
			return nil, err
		}
		r.At, r.Next = FromMS(at), FromMS(next)
		if r.Stage == stageWoken {
			r.Stage, r.Unseen = string(plan.Sent), true
		}
		if r.Stage == stageSeen {
			r.Stage, r.Shown = stageGiven, true
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetRow writes a row of progress in place of what stood there.
func SetRow(tx *store.Tx, r Row) error {
	if r.Unseen && r.Stage == string(plan.Sent) {
		r.Stage = stageWoken
	}
	if r.Shown && r.Stage == stageGiven {
		r.Stage = stageSeen
	}
	_, err := tx.Exec(`INSERT OR REPLACE INTO inbox_progress (msg_id, receiver, kind, last_at, next_at, result, one_line, opened) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Message, r.Receiver, r.Kind, MS(r.At), MS(r.Next), r.Stage, r.OneLine, r.New)
	return err
}

// SessionKnown puts the id of a session that a line opened in the place of its address,
// and notes with the message, as long as it waits, that it is for that session.
func SessionKnown(tx *store.Tx, message, address, id string) error {
	if _, err := tx.Exec(`UPDATE inbox_progress SET receiver = ? WHERE msg_id = ? AND receiver = ? AND kind = ?`, id, message, address, kindDelivery); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE inbox_history SET session = ? WHERE msg_id = ? AND state = 'unread'`, id, message)
	return err
}

// DropRows ends the rows of a kind for a receiver: those of the messages given, or with
// none all of them.
func DropRows(tx *store.Tx, kind plan.Kind, receiver string, messages ...string) error {
	q, args := `DELETE FROM inbox_progress WHERE kind = ? AND receiver = ?`, []any{string(kind), receiver}
	if len(messages) > 0 {
		q += ` AND msg_id IN (` + strings.TrimSuffix(strings.Repeat("?, ", len(messages)), ", ") + `)`
		for _, id := range messages {
			args = append(args, id)
		}
	}
	_, err := tx.Exec(q, args...)
	return err
}

// Give records that the session was given a message at a time of its turn.
func Give(tx *store.Tx, id, session string, at time.Time) error {
	return SetRow(tx, Row{Message: id, Receiver: session, Kind: plan.KindDelivery, Stage: stageGiven, At: at})
}

// SettleMessage ends that a message was given, whoever has it. Where the user was not shown it
// yet, its row stays until the turn in which it was given has ended.
func SettleMessage(tx *store.Tx, id string) error {
	if _, err := tx.Exec(`UPDATE inbox_progress SET result = ? WHERE kind = ? AND msg_id = ? AND result IN (?, ?) AND one_line = 0`,
		string(plan.Kept), kindDelivery, id, string(plan.Handed), stageGiven); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM inbox_progress WHERE kind = ? AND msg_id = ? AND result != ?`, kindDelivery, id, string(plan.Kept))
	return err
}

// SetTold records when something was told to a receiver, or not taken by it.
func SetTold(tx *store.Tx, what, receiver string, at time.Time) error {
	_, err := tx.Exec(`INSERT INTO inbox_told (what, receiver, at, times) VALUES (?, ?, ?, 1)
		ON CONFLICT (what, way, receiver) DO UPDATE SET at = excluded.at, times = times + 1`, what, receiver, MS(at))
	return err
}

// DropTold takes back that something was told to a receiver.
func DropTold(tx *store.Tx, what, receiver string) error {
	_, err := tx.Exec(`DELETE FROM inbox_told WHERE what = ? AND way = '' AND receiver = ?`, what, receiver)
	return err
}

// Told is when something was told last, by its receiver.
func Told(tx *store.Tx, what string) (map[string]time.Time, error) {
	rows, err := tx.Query(`SELECT receiver, at FROM inbox_told WHERE what = ? AND way = ''`, what)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var receiver string
		var at int64
		if err := rows.Scan(&receiver, &at); err != nil {
			return nil, err
		}
		out[receiver] = FromMS(at)
	}
	return out, rows.Err()
}

// SetNoticed records that messages or events were told of by a way of the notice: in the
// session, or with "" to the user, wherever that was.
func SetNoticed(tx *store.Tx, way, session string, at time.Time, what ...string) error {
	for _, w := range what {
		if _, err := tx.Exec(`INSERT INTO inbox_told (what, way, receiver, at, times) VALUES (?, ?, ?, ?, 1)
			ON CONFLICT (what, way, receiver) DO UPDATE SET at = excluded.at, times = times + 1`, w, way, session, MS(at)); err != nil {
			return err
		}
	}
	return nil
}

// Noticed is what the sessions were shown by the notices, by the sessions' ids.
func Noticed(tx *store.Tx) ([]plan.Told, error) {
	rows, err := tx.Query(`SELECT what, way, receiver, at FROM inbox_told WHERE way != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []plan.Told
	for rows.Next() {
		var t plan.Told
		var at int64
		if err := rows.Scan(&t.What, &t.Way, &t.Session, &at); err != nil {
			return nil, err
		}
		t.At = FromMS(at)
		out = append(out, t)
	}
	return out, rows.Err()
}

// ForgetNoticed deletes what was shown of messages that are gone and of events that are
// not among the open ones.
func ForgetNoticed(tx *store.Tx, open []string) error {
	_, err := tx.Exec(`DELETE FROM inbox_told WHERE way != '' AND what NOT IN (SELECT id FROM inbox_messages)
		AND what NOT IN (SELECT value FROM json_each(?))`, cmp.Or(JSONText(open), "[]"))
	if err != nil {
		return err
	}
	return sweepTried(tx, cmp.Or(JSONText(open), "[]"))
}

// ItemKey names an item of a delivery list: the folder whose list it is, "" for the
// host's, and the item in one form.
type ItemKey struct{ List, Item string }

// Items is since when each item stands in its list.
func Items(tx *store.Tx) (map[ItemKey]time.Time, error) {
	rows, err := tx.Query(`SELECT list, item, since FROM inbox_items`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[ItemKey]time.Time{}
	for rows.Next() {
		var k ItemKey
		var since int64
		if err := rows.Scan(&k.List, &k.Item, &since); err != nil {
			return nil, err
		}
		out[k] = FromMS(since)
	}
	return out, rows.Err()
}

// KeepItems has the table hold the items that stand in a list now: a new one since now,
// one that stood there before since then.
func KeepItems(tx *store.Tx, now time.Time, keys []ItemKey) error {
	had, err := Items(tx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(keys, func(k ItemKey) bool { _, ok := had[k]; return !ok }) { // by the user
		if err := ForgetAllTried(tx); err != nil {
			return err
		}
	}
	for _, k := range keys {
		if _, ok := had[k]; !ok {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO inbox_items (list, item, since) VALUES (?, ?, ?)`, k.List, k.Item, MS(now)); err != nil {
				return err
			}
		}
		delete(had, k)
	}
	for k := range had {
		if _, err := tx.Exec(`DELETE FROM inbox_items WHERE list = ? AND item = ?`, k.List, k.Item); err != nil {
			return err
		}
	}
	return nil
}

// SetToldState records the state that the extension which wrote a message was told of.
func SetToldState(tx *store.Tx, id, state string) error {
	_, err := tx.Exec(`UPDATE inbox_history SET told = ? WHERE msg_id = ?`, state, id)
	return err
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

// tellings are the messages by which nestbox itself tells an extension of an event or of a
// new state of its own message: they take nobody's room.
const tellings = `kind IN ('event', 'state') AND target_type = 'extension'`

// CountOfTellings is the number of those, of a state or, with "", of all.
func CountOfTellings(tx *store.Tx, state string) (int, error) {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM inbox_messages WHERE `+tellings+` AND (? = '' OR id IN (SELECT msg_id FROM inbox_history WHERE state = ?))`, state, state).Scan(&n)
	return n, err
}

// Accounts is how many messages that take room belong to each account.
func Accounts(tx *store.Tx) (map[string]int, error) {
	rows, err := tx.Query(`SELECT organization, count(*) FROM inbox_messages WHERE NOT (` + tellings + `) GROUP BY organization`)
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
		q += ` AND msg_id NOT IN (SELECT id FROM inbox_messages WHERE ` + tellings + `) ORDER BY ended_at, msg_id LIMIT ?)`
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
