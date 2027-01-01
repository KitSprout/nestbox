package online

import (
	"errors"
	"slices"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// The state record keeps when each folder's state changed, beside the daily
// record and under its settings: one row where a state begins, which holds
// until the folder's next row. A time nobody watched is a state of its own.

const (
	// OpStates is the query of the state record.
	OpStates = "folders_states"
	// statesSchema is the version of the query's reply.
	statesSchema = 1
)

// The states of the record beside the online verdict's own.
const (
	// stateDisabled: the folder is listed and disabled.
	stateDisabled = "disabled"
	// stateRemoved: the folder was taken off the list.
	stateRemoved = "removed"
	// stateUnobserved: the host or nestbox was not running, or the record
	// was off.
	stateUnobserved = "unobserved"
	// stateMissing: the folder's path does not exist, as status shows it.
	stateMissing = "missing"
)

// StatesArgs select rows, as HistoryArgs do; a stretch is in when it
// overlaps the range.
type StatesArgs struct {
	Folder string `json:"folder,omitempty"`
	Since  string `json:"since,omitempty"`
	Until  string `json:"until,omitempty"`
	Limit  *int   `json:"limit,omitempty"`
}

// StatesReply is the state record, the newest stretch first.
type StatesReply struct {
	Schema    int        `json:"schema" doc:"the version of this answer's form"`
	Host      string     `json:"host" doc:"this host's name"`
	Truncated bool       `json:"truncated" doc:"whether rows were left out at the limit"`
	Total     int        `json:"total" doc:"how many rows match, those left out included"`
	Recording Recording  `json:"recording" doc:"the settings of this record"`
	States    []StateRow `json:"states" as:"rows" doc:"the stretches, the latest first"`
}

// StateRow is a stretch of one folder in one state.
type StateRow struct {
	Folder string     `json:"folder" doc:"the folder's short name"`
	State  string     `json:"state" doc:"as in nestbox status, or removed once off the list, or unobserved while the host or nestbox was not running or the record was off"`
	Reason *string    `json:"reason" doc:"why, as a code such as unreachable or login_invalid, or as exit 1"`
	From   time.Time  `json:"from" as:"since" doc:"when the state began"`
	Until  *time.Time `json:"until" doc:"when it ended, which is the next stretch's since; null for the state now"`
}

// stateKept is a state and its reason code.
type stateKept struct{ State, Reason string }

// stateNow is the folder's state as the record keeps it; the zero value
// while it is not known yet, as just after a warden's start.
func (m *Module) stateNow(folder string, t *dayTrack) stateKept {
	en, known := m.c.Facts().Enabled(folder)
	v := m.c.Facts().Online(ipc.Folder(folder))
	switch {
	case !known && t.kept.State == "", !known && !t.open:
		return stateKept{}
	case !known:
		return stateKept{State: stateRemoved}
	case !en:
		return stateKept{State: stateDisabled}
	case !m.c.Facts().PathPresent(folder):
		return stateKept{State: stateMissing}
	case v.State == StateOnline, v.State == StateStarting, v.State == StateDown, v.State == StateNeedsAction:
		return stateKept{v.State, v.Reason}
	}
	return stateKept{}
}

// stateRows are the rows to add now: the time not watched since from, when
// it was long enough to count, or the state now when it is another one than
// the last row's. After a time not watched the state known is the one from
// before it, so the state now waits for the next look.
func stateRows(kept, now stateKept, from, at time.Time) []stateChange {
	var out []stateChange
	if !from.IsZero() && kept.State != "" && kept.State != stateUnobserved && at.Sub(from) > unseenAfter {
		return []stateChange{{from, stateKept{State: stateUnobserved}}}
	}
	if now.State != "" && now != kept {
		out = append(out, stateChange{at, now})
	}
	return out
}

type stateChange struct {
	at time.Time
	stateKept
}

// writeStates adds rows to the folder's record. None begins before the one
// before it, as it would after the host's clock was set back.
func writeStates(tx *store.Tx, folder string, rows []stateChange) error {
	for _, r := range rows {
		if _, err := tx.Exec(`INSERT INTO online_states (folder, at, state, reason)
			SELECT ?1, MAX(?2, COALESCE((SELECT MAX(at) FROM online_states WHERE folder = ?1), 0)), ?3, ?4`,
			folder, r.at.UnixMilli(), r.State, r.Reason); err != nil {
			return err
		}
	}
	return nil
}

// loadStates reads each folder's last row.
func (m *Module) loadStates(tx *store.Tx) error {
	rows, err := tx.Query(`SELECT folder, state, reason FROM online_states
		WHERE id IN (SELECT MAX(id) FROM online_states GROUP BY folder)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var folder string
		var s stateKept
		if err := rows.Scan(&folder, &s.State, &s.Reason); err != nil {
			return err
		}
		if s.State != stateRemoved {
			m.track(folder).kept = s
		}
	}
	return rows.Err()
}

// stretch is a part of a folder's state record: the state from one time until
// another, in milliseconds.
type stretch struct {
	state       string
	from, until int64
}

// stretchesSQL reads the rows between two times and the one that holds at the
// first of them, by the index on the time.
const stretchesSQL = `SELECT state, at FROM online_states WHERE folder = ?1 AND at < ?3
	AND at >= COALESCE((SELECT MAX(at) FROM online_states WHERE folder = ?1 AND at <= ?2), ?2) ORDER BY at, id`

// stretches is what a folder's state record says of from..to, oldest first.
// The first begins where its row says, so before from when the record does;
// the last ends at to at the latest.
func stretches(tx *store.Tx, folder string, from, to int64) ([]stretch, error) {
	rows, err := tx.Query(stretchesSQL, folder, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stretch
	for rows.Next() {
		s := stretch{until: to}
		if err := rows.Scan(&s.state, &s.from); err != nil {
			return nil, err
		}
		if n := len(out); n > 0 {
			out[n-1].until = s.from
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// sweepStatesSQL deletes a folder's rows that began before the time but for the
// last of them, which held on after it; a removed folder's goes too. It looks
// for that one row once and not again for every row.
const sweepStatesSQL = `DELETE FROM online_states WHERE folder = ?1 AND at < ?2 AND
	(state = ?3 OR id < (SELECT MAX(id) FROM online_states WHERE folder = ?1 AND at < ?2))`

// sweepStates deletes the stretches that ended before the time, in
// milliseconds, and a removed folder's last row with them. The day's rows are
// swept before: for the oldest day a folder still has, the stretches back to
// its start stay, since the day's times are worked out from them.
func sweepStates(tx *store.Tx, before int64) error {
	rows, err := tx.Query(`SELECT folder, (SELECT MIN(day_start) FROM online_daily WHERE online_daily.folder = s.folder)
		FROM (SELECT DISTINCT folder FROM online_states) s`)
	if err != nil {
		return err
	}
	defer rows.Close()
	from := map[string]int64{}
	for rows.Next() {
		var folder string
		var oldest *int64
		if err := rows.Scan(&folder, &oldest); err != nil {
			return err
		}
		from[folder] = before
		if oldest != nil {
			from[folder] = min(before, *oldest)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for folder, at := range from {
		if _, err := tx.Exec(sweepStatesSQL, folder, at, stateRemoved); err != nil {
			return err
		}
	}
	return nil
}

// statesOp answers the state record.
func (m *Module) statesOp(call *core.Call) {
	var a StatesArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	now, loc := m.c.Now(), m.location()
	where, args := []string{"1 = 1"}, []any{}
	if a.Folder != "" {
		where, args = append(where, "folder = ?"), append(args, a.Folder)
	}
	if a.Since != "" {
		t, err := textfmt.ReadTime(a.Since, now, loc)
		if err != nil {
			badArgs(call, "since: %v", err)
			return
		}
		where, args = append(where, "(until IS NULL OR until > ?)"), append(args, t.UnixMilli())
	}
	if a.Until != "" {
		t, err := textfmt.ReadTime(a.Until, now, loc)
		if err != nil {
			badArgs(call, "until: %v", err)
			return
		}
		where, args = append(where, "at <= ?"), append(args, t.UnixMilli())
	}
	limit := 0 // no cap
	if a.Limit != nil {
		if limit = *a.Limit; limit < 0 {
			badArgs(call, "limit: must be 0 or more")
			return
		}
	}
	m.settleAll()
	rep := StatesReply{Schema: statesSchema, Host: m.c.Host(), States: []StateRow{}, Recording: m.recordingState()}
	from := ` FROM (SELECT id, folder, state, reason, at, LEAD(at) OVER (PARTITION BY folder ORDER BY id) AS until
		FROM online_states) WHERE ` + strings.Join(where, " AND ")
	err := m.c.Tx(func(tx *store.Tx) error {
		if err := tx.QueryRow(`SELECT count(*)`+from, args...).Scan(&rep.Total); err != nil {
			return err
		}
		q, qargs := `SELECT folder, state, reason, at, until`+from+` ORDER BY at DESC, id DESC`, args
		if limit > 0 {
			q, qargs = q+` LIMIT ?`, append(slices.Clone(args), limit)
		}
		rows, err := tx.Query(q, qargs...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r StateRow
			var reason string
			var at int64
			var until *int64
			if err := rows.Scan(&r.Folder, &r.State, &reason, &at, &until); err != nil {
				return err
			}
			if r.From = time.UnixMilli(at).UTC(); reason != "" {
				r.Reason = &reason
			}
			if until != nil {
				t := time.UnixMilli(*until).UTC()
				r.Until = &t
			}
			rep.States = append(rep.States, r)
		}
		return rows.Err()
	})
	if err != nil {
		call.FailErr(err)
		return
	}
	rep.Truncated = limit > 0 && rep.Total > len(rep.States)
	call.Reply(rep)
}
