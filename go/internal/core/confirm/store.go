package confirm

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ErrNotFound: no change has that id.
var ErrNotFound = errors.New("no change with that id")

const columns = `id, kind, target, lock, content, what, statement, statement_hash, source, asked_by, needs_confirm,
	state, reason, created_at, expires_at, decided_at, applied_at, confirmed_by, progress, failures, next_try_at,
	old_value, new_value, details, revert_of, folder, diff, asked_session`

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMS(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v).UTC()
}

// upsert writes every column; an existing row keeps its place, so changes
// made at the same moment stay in the order they were made.
var upsert = func() string {
	cols := strings.Fields(strings.ReplaceAll(columns, ",", " "))
	var set []string
	for _, c := range cols[1:] {
		set = append(set, c+" = excluded."+c)
	}
	return `INSERT INTO changes (` + columns + `) VALUES (` + strings.TrimSuffix(strings.Repeat("?, ", len(cols)), ", ") +
		`) ON CONFLICT (id) DO UPDATE SET ` + strings.Join(set, ", ")
}()

// Save inserts or updates the record.
func Save(tx *sql.Tx, r Record) error {
	_, err := tx.Exec(upsert,
		r.ID, r.Kind, r.Target, targetsJSON(r.Targets), r.Content, r.What, r.Statement, r.StatementHash, r.Source, r.AskedBy,
		r.NeedsConfirm, string(r.State), r.Reason, ms(r.Created), ms(r.Expires), ms(r.Decided), ms(r.AppliedAt),
		r.ConfirmedBy, r.Progress, r.Failures, ms(r.NextTry), r.Old, r.New, r.Details,
		r.RevertOf, r.Folder, r.Diff, r.AskedSession)
	return err
}

type scanner interface{ Scan(...any) error }

func scan(s scanner) (Record, error) {
	var r Record
	var state, targets string
	var created, expires, decided, applied, next int64
	err := s.Scan(&r.ID, &r.Kind, &r.Target, &targets, &r.Content, &r.What, &r.Statement, &r.StatementHash, &r.Source,
		&r.AskedBy, &r.NeedsConfirm, &state, &r.Reason, &created, &expires, &decided, &applied, &r.ConfirmedBy,
		&r.Progress, &r.Failures, &next, &r.Old, &r.New, &r.Details, &r.RevertOf, &r.Folder, &r.Diff, &r.AskedSession)
	r.State, r.Targets = State(state), targetsOf(targets)
	r.Created, r.Expires, r.Decided, r.AppliedAt, r.NextTry = fromMS(created), fromMS(expires), fromMS(decided),
		fromMS(applied), fromMS(next)
	return r, err
}

// Get reads one change.
func Get(tx *sql.Tx, id string) (Record, error) {
	r, err := scan(tx.QueryRow(`SELECT `+columns+` FROM changes WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	return r, err
}

// Taken reports whether a change has the id.
func Taken(tx *sql.Tx, id string) bool {
	var n int
	tx.QueryRow(`SELECT count(*) FROM changes WHERE id = ?`, id).Scan(&n)
	return n > 0
}

func query(tx *sql.Tx, where string, args ...any) ([]Record, error) {
	rows, err := tx.Query(`SELECT `+columns+` FROM changes `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// List returns the changes newest first, at most limit of them (0: all).
func List(tx *sql.Tx, limit int) ([]Record, error) {
	if limit > 0 {
		return query(tx, `ORDER BY created_at DESC, rowid DESC LIMIT ?`, limit)
	}
	return query(tx, `ORDER BY created_at DESC, rowid DESC`)
}

// Active returns the pending and applying changes, oldest first.
func Active(tx *sql.Tx) ([]Record, error) {
	return query(tx, `WHERE state IN ('pending', 'applying') ORDER BY created_at, rowid`)
}

// Prune deletes the ended changes decided before cutoff and returns how many.
func Prune(tx *sql.Tx, cutoff time.Time) (int, error) {
	res, err := tx.Exec(`DELETE FROM changes WHERE state NOT IN ('pending', 'applying')
		AND max(decided_at, applied_at, created_at) < ?`, cutoff.UnixMilli())
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}
