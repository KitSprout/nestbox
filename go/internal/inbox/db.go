package inbox

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"nestbox/internal/store"
)

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMs(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v).UTC()
}

func jsonText(v any) string {
	switch x := v.(type) {
	case []string:
		if len(x) == 0 {
			return ""
		}
	case []Step:
		if len(x) == 0 {
			return ""
		}
	case json.RawMessage:
		return string(x)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func fromJSON(s string, v any) {
	if s != "" {
		_ = json.Unmarshal([]byte(s), v)
	}
}

// insert stores a new message with its status.
func insert(tx *store.Tx, r record) error {
	var exp any
	if r.ExpiresAt != nil {
		exp = ms(*r.ExpiresAt)
	}
	ended := ""
	if r.Ended != nil {
		ended = jsonText(r.Ended)
	}
	person := ""
	if r.Person != nil {
		person = jsonText(r.Person)
	}
	_, err := tx.Exec(`INSERT INTO inbox_messages (id, schema, kind, source_type, source_id, source_address, source_folder,
		target_type, target_address, target_folder, target_session, body, created_at, reply_to, event, labels, expires_at, source_msg_id, ended, handling,
		via, person)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Schema, r.Kind, r.Source.Type, r.Source.ID, r.Source.Address, r.Source.Folder,
		r.Target.Type, r.Target.Address, r.Target.Folder, r.Target.Session, r.Body, ms(r.CreatedAt), r.ReplyTo,
		jsonText(r.Event), jsonText(r.Labels), exp, r.SourceMsgID, ended, r.Handling, r.Via, person)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO inbox_history (msg_id, state, state_changed_at, unread_since) VALUES (?, ?, ?, ?)`,
		r.ID, r.State, ms(r.StateChangedAt), ms(r.UnreadSince))
	if err != nil {
		return err
	}
	return storeStatus(tx, r)
}

// storeStatus writes a message's status, its target (a hand-over changes it)
// and its end of validity (an item handed over anew gets another).
func storeStatus(tx *store.Tx, r record) error {
	removed := 0
	if r.TargetRemoved {
		removed = 1
	}
	remote := ""
	if r.Remote != nil {
		remote = jsonText(r.Remote)
	}
	_, err := tx.Exec(`UPDATE inbox_history SET state = ?, state_changed_at = ?, unread_since = ?, claimed_by = ?,
		claimed_at = ?, read_by = ?, notices = ?, target_removed = ?, steps = ?, remote = ? WHERE msg_id = ?`,
		r.State, ms(r.StateChangedAt), ms(r.UnreadSince), r.ClaimedBy, ms(r.ClaimedAt), jsonText(r.ReadBy),
		jsonText(r.Notices), removed, jsonText(r.Steps), remote, r.ID)
	if err != nil {
		return err
	}
	var exp any
	if r.ExpiresAt != nil {
		exp = ms(*r.ExpiresAt)
	}
	_, err = tx.Exec(`UPDATE inbox_messages SET target_type = ?, target_address = ?, target_folder = ?, target_session = ?,
		expires_at = ? WHERE id = ?`, r.Target.Type, r.Target.Address, r.Target.Folder, r.Target.Session, exp, r.ID)
	return err
}

const selectRecord = `SELECT m.id, m.schema, m.kind, m.source_type, m.source_id, m.source_address, m.source_folder,
	m.target_type, m.target_address, m.target_folder, m.target_session, m.body, m.created_at, m.reply_to, m.event,
	m.labels, m.expires_at, m.source_msg_id, m.ended, m.handling, m.via, m.person, h.state, h.state_changed_at, h.unread_since, h.claimed_by,
	h.claimed_at, h.read_by, h.notices, h.target_removed, h.steps, h.remote
	FROM inbox_messages m JOIN inbox_history h ON h.msg_id = m.id`

func scanRecord(s interface{ Scan(...any) error }) (record, error) {
	var r record
	var created, changed, since, claimed int64
	var exp sql.NullInt64
	var event, labels, ended, readBy, notices, steps, person, remote string
	var removed int
	err := s.Scan(&r.ID, &r.Schema, &r.Kind, &r.Source.Type, &r.Source.ID, &r.Source.Address, &r.Source.Folder,
		&r.Target.Type, &r.Target.Address, &r.Target.Folder, &r.Target.Session, &r.Body, &created, &r.ReplyTo, &event,
		&labels, &exp, &r.SourceMsgID, &ended, &r.Handling, &r.Via, &person, &r.State, &changed, &since, &r.ClaimedBy, &claimed, &readBy, &notices,
		&removed, &steps, &remote)
	if err != nil {
		return r, err
	}
	r.CreatedAt, r.StateChangedAt, r.UnreadSince, r.ClaimedAt = fromMs(created), fromMs(changed), fromMs(since), fromMs(claimed)
	if exp.Valid {
		t := fromMs(exp.Int64)
		r.ExpiresAt = &t
	}
	if event != "" {
		r.Event = json.RawMessage(event)
	}
	fromJSON(labels, &r.Labels)
	fromJSON(ended, &r.Ended)
	fromJSON(readBy, &r.ReadBy)
	fromJSON(notices, &r.Notices)
	fromJSON(steps, &r.Steps)
	fromJSON(person, &r.Person)
	fromJSON(remote, &r.Remote)
	r.TargetRemoved = removed != 0
	return r, nil
}

// errNoMessage: no message has the id.
var errNoMessage = errors.New("no such message")

// get reads one message.
func get(tx *store.Tx, id string) (record, error) {
	r, err := scanRecord(tx.QueryRow(selectRecord+` WHERE m.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, errNoMessage
	}
	return r, err
}

// query reads the messages a where clause selects, oldest first.
func query(tx *store.Tx, where string, args ...any) ([]record, error) {
	q := selectRecord
	if where != "" {
		q += " WHERE " + where
	}
	rows, err := tx.Query(q+" ORDER BY m.created_at, m.rowid", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []record
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// inStates is the where clause of messages in one of the states.
func inStates(states ...string) (string, []any) {
	args := make([]any, len(states))
	for i, s := range states {
		args[i] = s
	}
	return "h.state IN (" + strings.TrimSuffix(strings.Repeat("?, ", len(states)), ", ") + ")", args
}

// unhandledRecords are the messages still to be handled.
func unhandledRecords(tx *store.Tx) ([]record, error) {
	w, args := inStates(unhandled...)
	return query(tx, w, args...)
}

// bySourceMsg finds a message by its source, the inbox extension that
// brought it in, and the sender's own id.
func bySourceMsg(tx *store.Tx, src Source, via, msgID string) (string, bool, error) {
	var id string
	err := tx.QueryRow(`SELECT id FROM inbox_messages WHERE source_type = ? AND source_id = ? AND via = ? AND source_msg_id = ?`,
		src.Type, src.ID, via, msgID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

// count is the number of messages held.
func count(tx *store.Tx) (int, error) {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM inbox_messages`).Scan(&n)
	return n, err
}

// countUnhandled is the number of messages still to be handled: what makes
// the inbox refuse a session's message once the capacity is reached.
func countUnhandled(tx *store.Tx) (int, error) {
	w, args := inStates(unhandled...)
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM inbox_history h WHERE `+w, args...).Scan(&n)
	return n, err
}

// deleteEnded deletes up to n ended messages, oldest first by their last
// change; n < 0 deletes those that ended before cutoff.
func deleteEnded(tx *store.Tx, n int, cutoff time.Time) (int, error) {
	w, args := inStates(StateDone, StateSkipped, StateExpired, StateFailed)
	w = strings.ReplaceAll(w, "h.", "")
	q := `DELETE FROM inbox_messages WHERE id IN (SELECT msg_id FROM inbox_history WHERE ` + w
	if n < 0 {
		q += ` AND state_changed_at < ?)`
		args = append(args, ms(cutoff))
	} else {
		q += ` ORDER BY state_changed_at, msg_id LIMIT ?)`
		args = append(args, n)
	}
	res, err := tx.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	d, err := res.RowsAffected()
	return int(d), err
}

// remove deletes one message.
func remove(tx *store.Tx, id string) error {
	_, err := tx.Exec(`DELETE FROM inbox_messages WHERE id = ?`, id)
	return err
}

// nextExpiry is the earliest end of validity of an unhandled message.
func nextExpiry(tx *store.Tx) (time.Time, bool, error) {
	w, args := inStates(unhandled...)
	var v sql.NullInt64
	err := tx.QueryRow(`SELECT min(m.expires_at) FROM inbox_messages m JOIN inbox_history h ON h.msg_id = m.id
		WHERE m.expires_at IS NOT NULL AND `+w, args...).Scan(&v)
	if err != nil || !v.Valid {
		return time.Time{}, false, err
	}
	return fromMs(v.Int64), true, nil
}

// ownItems are a session's own subscription items, in order.
func ownItems(tx *store.Tx, session string) ([]any, error) {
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

// setOwnItems replaces a session's own items.
func setOwnItems(tx *store.Tx, session string, items []any) error {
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

// subscribers are the sessions that keep items of their own.
func subscribers(tx *store.Tx) ([]string, error) {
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
