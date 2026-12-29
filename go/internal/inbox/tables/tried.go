package tables

import (
	"strings"
	"time"

	"nestbox/internal/inbox/plan"
	"nestbox/internal/store"
)

// How often in a row something was begun for a message stands in the table of what was told,
// as tried:<kind>:<id>, by the session that it was begun in, "" for a new one (plan.Tried).
const triedStart = "tried:"

func tried(kind plan.Kind, id string) string { return triedStart + string(kind) + ":" + id }

// SetTried records that something is begun for each of the messages.
func SetTried(tx *store.Tx, kind plan.Kind, session string, at time.Time, ids ...string) error {
	for _, id := range ids {
		if err := SetTold(tx, tried(kind, id), session, at); err != nil {
			return err
		}
	}
	return nil
}

// Untry takes one try back for each of the messages.
func Untry(tx *store.Tx, kind plan.Kind, session string, ids ...string) error {
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE inbox_told SET times = times - 1 WHERE what = ? AND way = '' AND receiver = ?`, tried(kind, id), session); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`DELETE FROM inbox_told WHERE way = '' AND times <= 0 AND what LIKE 'tried:%'`)
	return err
}

// ForgetTried has a message begin anew, wherever something was begun for it.
func ForgetTried(tx *store.Tx, id string) error {
	for _, kind := range []plan.Kind{plan.KindDelivery, plan.KindQuestion, plan.KindNotice, plan.KindNew} {
		if _, err := tx.Exec(`DELETE FROM inbox_told WHERE what = ? AND way = ''`, tried(kind, id)); err != nil {
			return err
		}
	}
	return nil
}

// ForgetTold has the notices to a session begin anew.
func ForgetTold(tx *store.Tx, session string) error {
	_, err := tx.Exec(`DELETE FROM inbox_told WHERE way = '' AND receiver = ? AND what LIKE 'tried:notice:%'`, session)
	return err
}

// ForgetAllTried has all begin anew, but for the notices.
func ForgetAllTried(tx *store.Tx) error {
	_, err := tx.Exec(`DELETE FROM inbox_told WHERE way = '' AND what LIKE 'tried:%' AND what NOT LIKE 'tried:notice:%'`)
	return err
}

// Tried is all of it that a plan needs, by the sessions' ids: of a message that was read
// only what is stored counts, should a session mark it unread.
func Tried(tx *store.Tx) ([]plan.Tried, error) {
	return triedOf(tx, ` AND NOT EXISTS (SELECT 1 FROM inbox_history WHERE state != 'unread' AND msg_id = substr(what, 7 + instr(substr(what, 7), ':')))`)
}

func triedOf(tx *store.Tx, where string) ([]plan.Tried, error) {
	rows, err := tx.Query(`SELECT what, receiver, at, times FROM inbox_told WHERE way = '' AND what LIKE 'tried:%'` + where)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []plan.Tried
	for rows.Next() {
		var t plan.Tried
		var what string
		var at int64
		if err := rows.Scan(&what, &t.Session, &at, &t.Times); err != nil {
			return nil, err
		}
		kind, id, _ := strings.Cut(strings.TrimPrefix(what, triedStart), ":")
		t.Kind, t.What, t.At = plan.Kind(kind), id, FromMS(at)
		out = append(out, t)
	}
	return out, rows.Err()
}

// sweepTried deletes what was tried for messages that are gone, and for events that are not
// among the open ones, a JSON list.
func sweepTried(tx *store.Tx, open string) error {
	list, err := triedOf(tx, "")
	if err != nil {
		return err
	}
	var newest time.Time
	for _, t := range list {
		if t.At.After(newest) {
			newest = t.At
		}
	}
	for _, t := range list {
		if strings.Contains(t.What, "@") && newest.Sub(t.At) < 24*time.Hour {
			continue // of a notice's time, which is neither a message nor an event
		}
		if _, err := tx.Exec(`DELETE FROM inbox_told WHERE what = ? AND way = '' AND NOT EXISTS (SELECT 1 FROM inbox_messages WHERE id = ?)
			AND ? NOT IN (SELECT value FROM json_each(?))`, tried(t.Kind, t.What), t.What, t.What, open); err != nil {
			return err
		}
	}
	return nil
}
