package sessions

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"nestbox/internal/core/opened"
	"nestbox/internal/core/records"
	"nestbox/internal/sessions/activity"
	"nestbox/internal/store"
)

// Kinds and states of a session.
const (
	kindService    = "service"
	kindBackground = opened.Kind // opened by nestbox for a message

	stateActive        = "active"
	stateEnded         = "ended"
	stateArchived      = "archived"
	stateFolderRemoved = "folder_removed"
)

// session is one session as the module keeps it.
type session struct {
	id, localID, address, folder, title, kind, state, transcript string
	// organization is the account it was begun under, as the hash of its organisation;
	// "" while that is not known. Once recorded it stays, whoever goes on with it.
	organization string
	seq          int
	titled       bool
	tr           activity.Track
	created      time.Time
	// endedAt is when the session last left active; zero while active.
	endedAt time.Time
	// copyAt, copyKnown and copyEnded: what the transcript copy said of the
	// newest turn at the last look (not stored; read again after a start).
	copyAt               time.Time
	copyKnown, copyEnded bool
	// ctxRead: the context was read from the transcript since this start
	// (not stored).
	ctxRead bool
	// spoken are the user's prompts of the turn under way; nil outside one
	// (not stored: after a restart their count stands).
	spoken *spoken
}

const sessionColumns = `id, local_id, address, folder, seq, title, titled, kind, state, track, transcript, created, ended, organization`

func scanSession(sc interface{ Scan(...any) error }) (*session, error) {
	var c session
	var tr string
	var titled int
	var created, ended int64
	if err := sc.Scan(&c.id, &c.localID, &c.address, &c.folder, &c.seq, &c.title, &titled, &c.kind, &c.state,
		&tr, &c.transcript, &created, &ended, &c.organization); err != nil {
		return nil, err
	}
	c.titled = titled != 0
	c.created = time.UnixMilli(created)
	if ended > 0 {
		c.endedAt = time.UnixMilli(ended)
	}
	_ = json.Unmarshal([]byte(tr), &c.tr)
	if !activity.Known(c.tr.Activity) || !slices.Contains([]string{kindService, kindBackground, kindHand}, c.kind) {
		if testing.Testing() {
			return nil, fmt.Errorf("session %s of the kind %q does %q: no word that nestbox has", c.id, c.kind, c.tr.Activity)
		}
		// Busy, as one whose end is not known, but no longer than a silent turn.
		if !activity.Known(c.tr.Activity) {
			c.tr.Activity = activity.Working
		}
	}
	if c.tr.Activity == "" {
		c.tr.Activity = activity.Idle
	}
	return &c, nil
}

// loadSession reads one session; nil when it is not recorded.
func loadSession(tx *store.Tx, id string) (*session, error) {
	c, err := scanSession(tx.QueryRow(`SELECT `+sessionColumns+` FROM sessions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

// loadSessions reads the sessions in the given state, or all with "".
func loadSessions(tx *store.Tx, state string) ([]*session, error) {
	q := `SELECT ` + sessionColumns + ` FROM sessions`
	var args []any
	if state != "" {
		q += ` WHERE state = ?`
		args = append(args, state)
	}
	rows, err := tx.Query(q+` ORDER BY folder, seq, created`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*session
	for rows.Next() {
		c, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// nextSeq hands out the folder's next sequence number; numbers only rise
// and are never handed out again.
func nextSeq(tx *store.Tx, short string) (int, error) {
	var n int
	err := tx.QueryRow(`SELECT next FROM sessions_seq WHERE short = ?`, short).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		n, err = 1, nil
	}
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(`INSERT INTO sessions_seq (short, next) VALUES (?, ?)
		ON CONFLICT(short) DO UPDATE SET next = excluded.next`, short, n+1)
	return n, err
}

// saveSession writes a session's row. The end time follows the state: set
// (to its own value, else now) while the session is not active, cleared
// when it is active again. The model column and the last signal's kind and
// time are copies of what the track holds, to be read without opening it.
func saveSession(tx *store.Tx, c *session, now time.Time) error {
	if c.state == stateActive {
		c.endedAt = time.Time{}
	} else if c.endedAt.IsZero() {
		c.endedAt = now
	}
	tr, _ := json.Marshal(c.tr)
	titled := 0
	if c.titled {
		titled = 1
	}
	var ended, signalAt int64
	if !c.endedAt.IsZero() {
		ended = c.endedAt.UnixMilli()
	}
	if !c.tr.LastSignalAt.IsZero() {
		signalAt = c.tr.LastSignalAt.UnixMilli()
	}
	model := ""
	if c.tr.Context != nil {
		model = c.tr.Context.Model
	}
	_, err := tx.Exec(`INSERT INTO sessions (`+sessionColumns+`, activity, model, last_signal, last_signal_at, updated)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET local_id = excluded.local_id, title = excluded.title,
			titled = excluded.titled, state = excluded.state, track = excluded.track,
			transcript = excluded.transcript, ended = excluded.ended, activity = excluded.activity,
			model = excluded.model, last_signal = excluded.last_signal,
			last_signal_at = excluded.last_signal_at, updated = excluded.updated,
			organization = CASE organization WHEN '' THEN excluded.organization ELSE organization END`,
		c.id, c.localID, c.address, c.folder, c.seq, c.title, titled, c.kind, c.state, string(tr), c.transcript,
		c.created.UnixMilli(), ended, c.organization, c.tr.Activity, model, c.tr.LastSignal, signalAt, now.UnixMilli())
	return err
}

// markFolderRemoved marks every session of a removed folder.
func markFolderRemoved(tx *store.Tx, folder string, now time.Time) error {
	_, err := tx.Exec(`UPDATE sessions SET state = ?, updated = ?,
		ended = CASE WHEN ended = 0 THEN ? ELSE ended END WHERE folder = ? AND state <> ?`,
		stateFolderRemoved, now.UnixMilli(), now.UnixMilli(), folder, stateFolderRemoved)
	return err
}

// signalSeen reports whether a signal's id was taken before.
func signalSeen(tx *store.Tx, id string) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT COUNT(*) FROM sessions_signals WHERE id = ?`, id).Scan(&n)
	return n > 0, err
}

// rememberSignal records a taken signal's id.
func rememberSignal(tx *store.Tx, id string, at time.Time) error {
	_, err := tx.Exec(`INSERT OR IGNORE INTO sessions_signals (id, at) VALUES (?, ?)`, id, at.UnixMilli())
	return err
}

// pruneSignals keeps the newest signalIDsKept ids.
func pruneSignals(tx *store.Tx) error {
	_, err := tx.Exec(`DELETE FROM sessions_signals WHERE id NOT IN
		(SELECT id FROM sessions_signals ORDER BY at DESC LIMIT ?)`, signalIDsKept)
	return err
}

// readRecords reads every recorded session for the other modules, as
// the core's session reader.
func (m *Module) readRecords(tx *store.Tx) ([]records.SessionRecord, error) {
	rows, err := tx.Query(`SELECT id, local_id, address, folder, title, kind, state, transcript,
		COALESCE(json_extract(track, '$.HandClaude'), ''), COALESCE(json_extract(track, '$.Mode'), ''), created, updated, ended,
		organization, COALESCE(json_extract(track, '$.Ran'), ''), COALESCE(json_extract(track, '$.AtStop'), 0),
		COALESCE(json_extract(track, '$.BackendGone'), 0) FROM sessions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []records.SessionRecord
	for rows.Next() {
		var r records.SessionRecord
		var c, u, e int64
		var list string
		if err := rows.Scan(&r.ID, &r.LocalID, &r.Address, &r.Folder, &r.Title, &r.Kind, &r.State, &r.Transcript, &r.Claude, &r.Mode, &c, &u, &e,
			&r.Organization, &list, &r.OpenAtStop, &r.BackendGone); err != nil {
			return nil, err
		}
		if list != "" {
			_ = json.Unmarshal([]byte(list), &r.Turns)
		}
		r.OpenAtStop = r.OpenAtStop || r.State == stateActive
		r.BackendGone = r.BackendGone && r.State == stateEnded
		r.Active, r.Gone = r.State == stateActive, r.State == stateArchived || r.State == stateFolderRemoved || r.BackendGone
		if _, runs := m.handPIDs[r.ID]; !runs && !(r.Kind == kindBackground && r.Active) {
			r.Claude = ""
		}
		r.NoProcess = m.noProcess(r.ID)
		r.Created, r.Updated = time.UnixMilli(c).UTC(), time.UnixMilli(u).UTC()
		if e != 0 {
			r.Ended = time.UnixMilli(e).UTC()
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// readTalks reads a folder's sessions as conversations, as the core's reader
// of them.
func readTalks(tx *store.Tx, folder string) ([]records.Talk, error) {
	rows, err := tx.Query(`SELECT `+sessionColumns+` FROM sessions WHERE folder = ? AND state <> ?`, folder, stateFolderRemoved)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []records.Talk
	for rows.Next() {
		cv, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		t := records.Talk{ID: cv.id, LocalID: cv.localID, Open: cv.state == stateActive && cv.kind != kindHand,
			Idle: cv.tr.Activity == activity.Idle, Waits: cv.tr.Activity == activity.Waiting, Said: cv.tr.SaidAt, Prompted: cv.tr.Prompted(), Started: cv.created, Mode: cv.tr.Mode, Turns: cv.tr.Ran,
			Signalled: cv.tr.LastSignalAt, Ended: cv.endedAt, Archived: cv.state == stateArchived || cv.gone()}
		if cv.tr.AnsweredAt.After(t.Said) {
			t.Said = cv.tr.AnsweredAt
		}
		if cv.tr.Context != nil {
			t.Tokens = cv.tr.Context.Used
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
