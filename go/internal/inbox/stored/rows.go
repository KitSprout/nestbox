package stored

import (
	"database/sql"
	"encoding/json"
	"errors"

	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/store"
)

// The types of the sources that are told how their messages stand.
const (
	sourceExtension = "extension"
	sourcePerson    = "person"
)

// Insert stores a new message with its status.
func Insert(tx *store.Tx, r Record) error {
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
		via, sender, group_name, organization, title, target_via)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Schema, r.Kind, r.Source.Type, r.Source.ID, r.Source.Address, r.Source.Folder,
		r.Target.Type, r.Target.Address, r.Target.Folder, r.Target.Session, r.Body, tables.MS(r.CreatedAt), r.ReplyTo,
		tables.JSONText(r.Event), tables.JSONText(r.Labels), exp, r.SourceMsgID, ended, r.Handling, r.Via, person, r.Group, r.Organization, r.Title, r.Target.Via)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO inbox_history (msg_id, state, state_changed_at, unread_since, request) VALUES (?, ?, ?, ?, ?)`,
		r.ID, r.State, tables.MS(r.StateChangedAt), tables.MS(r.UnreadSince), r.Request)
	if err != nil {
		return err
	}
	return StoreStatus(tx, r)
}

// StoreStatus writes a message's status, its target and its account (a hand-over
// changes them) and its end of validity (an item handed over anew gets another). What an
// extension was told of a message of its own is kept apart (tables.SetToldState); of any
// other message nobody is told, which is noted with each state.
func StoreStatus(tx *store.Tx, r Record) error {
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
		steps = ?, remote = ?, told = CASE WHEN ? THEN told ELSE ? END WHERE msg_id = ?`,
		r.State, tables.MS(r.StateChangedAt), tables.MS(r.UnreadSince), tables.MS(r.EndedAt), r.Session,
		why.Reason, why.Session, tables.MS(why.Since), tables.JSONText(r.Looked), r.Answered, tables.JSONText(r.Notices), removed,
		tables.JSONText(r.Steps), remote, r.Source.Type == sourceExtension || r.Source.Type == sourcePerson, r.State, r.ID)
	if err != nil {
		return err
	}
	var exp any
	if r.ExpiresAt != nil {
		exp = tables.MS(*r.ExpiresAt)
	}
	_, err = tx.Exec(`UPDATE inbox_messages SET target_type = ?, target_address = ?, target_folder = ?, target_session = ?,
		target_via = ?, expires_at = ?, organization = ? WHERE id = ?`, r.Target.Type, r.Target.Address, r.Target.Folder, r.Target.Session, r.Target.Via, exp,
		r.Organization, r.ID)
	return err
}

const selectRecord = `SELECT m.id, m.schema, m.kind, m.source_type, m.source_id, m.source_address, m.source_folder,
	m.target_type, m.target_address, m.target_folder, m.target_session, m.body, m.created_at, m.reply_to, m.event,
	m.labels, m.expires_at, m.source_msg_id, m.ended, m.handling, m.via, m.sender, m.group_name, m.organization, m.title, m.target_via, h.state, h.state_changed_at,
	h.unread_since, h.ended_at, h.session, h.unclaimed, h.unclaimed_session, h.unclaimed_since, h.looked, h.answered, h.notices,
	h.target_removed, h.steps, h.remote, h.told
	FROM inbox_messages m JOIN inbox_history h ON h.msg_id = m.id`

func scanRecord(s interface{ Scan(...any) error }) (Record, error) {
	var r Record
	var created, changed, since, over, why int64
	var u form.Unclaimed
	var exp sql.NullInt64
	var event, labels, ended, looked, notices, steps, person, remote string
	var removed int
	err := s.Scan(&r.ID, &r.Schema, &r.Kind, &r.Source.Type, &r.Source.ID, &r.Source.Address, &r.Source.Folder,
		&r.Target.Type, &r.Target.Address, &r.Target.Folder, &r.Target.Session, &r.Body, &created, &r.ReplyTo, &event,
		&labels, &exp, &r.SourceMsgID, &ended, &r.Handling, &r.Via, &person, &r.Group, &r.Organization, &r.Title, &r.Target.Via, &r.State, &changed,
		&since, &over, &r.Session, &u.Reason, &u.Session, &why, &looked, &r.Answered, &notices, &removed, &steps, &remote, &r.Told)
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
	if r.Source.Type != sourcePerson { // else it is the one that brought it in
		r.Via = r.Target.Via
	}
	return r, nil
}

// Written is a message that an extension wrote, by what its request said.
type Written struct{ ID, Request, OwnID, ReplyTo, Body string }

// byExtension selects the messages that an extension sent or brought in.
const byExtension = `SELECT m.id, h.request, m.source_msg_id, m.reply_to, m.body FROM inbox_messages m JOIN inbox_history h ON h.msg_id = m.id
	WHERE (m.source_type = '` + sourceExtension + `' AND m.source_id = ? OR m.source_type = '` + sourcePerson + `' AND m.via = ?) AND `

// ByOwnID is the last message of the extension with its own id of it, ByRequest the last one
// that the request of the id wrote; false for none.
func ByOwnID(tx *store.Tx, extension, id string) (Written, bool, error) {
	return written(tx, `m.source_msg_id != '' AND m.source_msg_id = ?`, extension, id)
}

func ByRequest(tx *store.Tx, extension, id string) (Written, bool, error) {
	return written(tx, `h.request != '' AND h.request = ?`, extension, id)
}

func written(tx *store.Tx, where, extension, id string) (w Written, ok bool, err error) {
	err = tx.QueryRow(byExtension+where+` ORDER BY m.created_at DESC, m.rowid DESC LIMIT 1`, extension, extension, id).
		Scan(&w.ID, &w.Request, &w.OwnID, &w.ReplyTo, &w.Body)
	if errors.Is(err, sql.ErrNoRows) {
		return w, false, nil
	}
	return w, err == nil, err
}

// ErrNoMessage: no message has the id.
var ErrNoMessage = errors.New("no such message")

// Get reads one message.
func Get(tx *store.Tx, id string) (Record, error) {
	r, err := scanRecord(tx.QueryRow(selectRecord+` WHERE m.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNoMessage
	}
	return r, err
}

// Query reads the messages a where clause selects, oldest first.
func Query(tx *store.Tx, where string, args ...any) ([]Record, error) {
	q := selectRecord
	if where != "" {
		q += " WHERE " + where
	}
	rows, err := tx.Query(q+" ORDER BY m.created_at, m.rowid", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
