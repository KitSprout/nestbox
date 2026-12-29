package inbox

import (
	"database/sql"
	"encoding/json"
	"errors"

	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/store"
)

// insert stores a new message with its status.
func insert(tx *store.Tx, r record) error {
	var exp any
	if r.ExpiresAt != nil {
		exp = tables.MS(*r.ExpiresAt)
	}
	ended := ""
	if r.Ended != nil {
		ended = tables.JSONText(r.Ended)
	}
	person := ""
	if r.Person != nil {
		person = tables.JSONText(r.Person)
	}
	_, err := tx.Exec(`INSERT INTO inbox_messages (id, schema, kind, source_type, source_id, source_address, source_folder,
		target_type, target_address, target_folder, target_session, body, created_at, reply_to, event, labels, expires_at, source_msg_id, ended, handling,
		via, sender, organization)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Schema, r.Kind, r.Source.Type, r.Source.ID, r.Source.Address, r.Source.Folder,
		r.Target.Type, r.Target.Address, r.Target.Folder, r.Target.Session, r.Body, tables.MS(r.CreatedAt), r.ReplyTo,
		tables.JSONText(r.Event), tables.JSONText(r.Labels), exp, r.SourceMsgID, ended, r.Handling, r.Via, person, r.Organization)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO inbox_history (msg_id, state, state_changed_at, unread_since) VALUES (?, ?, ?, ?)`,
		r.ID, r.State, tables.MS(r.StateChangedAt), tables.MS(r.UnreadSince))
	if err != nil {
		return err
	}
	return storeStatus(tx, r)
}

// storeStatus writes a message's status, its target and its account (a hand-over
// changes them) and its end of validity (an item handed over anew gets another).
func storeStatus(tx *store.Tx, r record) error {
	removed := 0
	if r.TargetRemoved {
		removed = 1
	}
	remote := ""
	if r.Remote != nil {
		remote = tables.JSONText(r.Remote)
	}
	var why form.Unclaimed
	if r.Unclaimed != nil {
		why = *r.Unclaimed
	}
	_, err := tx.Exec(`UPDATE inbox_history SET state = ?, state_changed_at = ?, unread_since = ?, ended_at = ?, session = ?,
		unclaimed = ?, unclaimed_session = ?, unclaimed_since = ?, looked = ?, answered = ?, notices = ?, target_removed = ?,
		steps = ?, remote = ? WHERE msg_id = ?`,
		r.State, tables.MS(r.StateChangedAt), tables.MS(r.UnreadSince), tables.MS(r.EndedAt), r.Session,
		why.Reason, why.Session, tables.MS(why.Since), tables.JSONText(r.Looked), r.Answered, tables.JSONText(r.Notices), removed,
		tables.JSONText(r.Steps), remote, r.ID)
	if err != nil {
		return err
	}
	var exp any
	if r.ExpiresAt != nil {
		exp = tables.MS(*r.ExpiresAt)
	}
	_, err = tx.Exec(`UPDATE inbox_messages SET target_type = ?, target_address = ?, target_folder = ?, target_session = ?,
		expires_at = ?, organization = ? WHERE id = ?`, r.Target.Type, r.Target.Address, r.Target.Folder, r.Target.Session, exp,
		r.Organization, r.ID)
	return err
}

const selectRecord = `SELECT m.id, m.schema, m.kind, m.source_type, m.source_id, m.source_address, m.source_folder,
	m.target_type, m.target_address, m.target_folder, m.target_session, m.body, m.created_at, m.reply_to, m.event,
	m.labels, m.expires_at, m.source_msg_id, m.ended, m.handling, m.via, m.sender, m.organization, h.state, h.state_changed_at,
	h.unread_since, h.ended_at, h.session, h.unclaimed, h.unclaimed_session, h.unclaimed_since, h.looked, h.answered, h.notices,
	h.target_removed, h.steps, h.remote
	FROM inbox_messages m JOIN inbox_history h ON h.msg_id = m.id`

func scanRecord(s interface{ Scan(...any) error }) (record, error) {
	var r record
	var created, changed, since, over, why int64
	var u form.Unclaimed
	var exp sql.NullInt64
	var event, labels, ended, looked, notices, steps, person, remote string
	var removed int
	err := s.Scan(&r.ID, &r.Schema, &r.Kind, &r.Source.Type, &r.Source.ID, &r.Source.Address, &r.Source.Folder,
		&r.Target.Type, &r.Target.Address, &r.Target.Folder, &r.Target.Session, &r.Body, &created, &r.ReplyTo, &event,
		&labels, &exp, &r.SourceMsgID, &ended, &r.Handling, &r.Via, &person, &r.Organization, &r.State, &changed,
		&since, &over, &r.Session, &u.Reason, &u.Session, &why, &looked, &r.Answered, &notices, &removed, &steps, &remote)
	if err != nil {
		return r, err
	}
	r.CreatedAt, r.StateChangedAt, r.UnreadSince, r.EndedAt = tables.FromMS(created), tables.FromMS(changed), tables.FromMS(since), tables.FromMS(over)
	if u.Reason != "" {
		u.Since = tables.FromMS(why)
		r.Unclaimed = &u
	}
	if exp.Valid {
		t := tables.FromMS(exp.Int64)
		r.ExpiresAt = &t
	}
	if event != "" {
		r.Event = json.RawMessage(event)
	}
	tables.FromJSON(labels, &r.Labels)
	tables.FromJSON(ended, &r.Ended)
	tables.FromJSON(looked, &r.Looked)
	tables.FromJSON(notices, &r.Notices)
	tables.FromJSON(steps, &r.Steps)
	tables.FromJSON(person, &r.Person)
	tables.FromJSON(remote, &r.Remote)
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

// bringable are the messages that may come into a session by themselves: unread,
// not unclaimed, valid, and of the account in use.
func (m *Module) bringable(tx *store.Tx) ([]record, error) {
	list, err := query(tx, "h.state = ? AND h.unclaimed = '' AND (m.expires_at IS NULL OR m.expires_at > ?)", StateUnread, tables.MS(m.c.Now()))
	return m.ofAccount(list), err
}
