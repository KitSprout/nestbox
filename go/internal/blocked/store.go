package blocked

import (
	"database/sql"
	"strings"
	"time"

	"nestbox/internal/store"
)

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMs(v int64) time.Time { return time.UnixMilli(v).UTC() }

// row is one blocked_entries row: what the list shows and where the file is.
// The content is never in it.
type row struct {
	ID, Fact, Kind, Sender, Target, Reason, File string
	At                                           time.Time
	Size                                         int // the original size of the content
	Truncated                                    bool
	Bytes                                        int // the size of the file
}

const rowColumns = `id, fact, kind, sender, target, at, reason, size, truncated, bytes, file`

func scanRow(sc interface{ Scan(...any) error }) (row, error) {
	var r row
	var at int64
	var trunc int
	err := sc.Scan(&r.ID, &r.Fact, &r.Kind, &r.Sender, &r.Target, &at, &r.Reason, &r.Size, &trunc, &r.Bytes, &r.File)
	r.At, r.Truncated = fromMs(at), trunc != 0
	return r, err
}

func insertRow(tx *store.Tx, r row) error {
	trunc := 0
	if r.Truncated {
		trunc = 1
	}
	_, err := tx.Exec(`INSERT INTO blocked_entries (`+rowColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Fact, r.Kind, r.Sender, r.Target, ms(r.At), r.Reason, r.Size, trunc, r.Bytes, r.File)
	return err
}

func findRow(tx *store.Tx, id string) (row, bool, error) {
	r, err := scanRow(tx.QueryRow(`SELECT `+rowColumns+` FROM blocked_entries WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return row{}, false, nil
	}
	return r, err == nil, err
}

func deleteRow(tx *store.Tx, id string) error {
	_, err := tx.Exec(`DELETE FROM blocked_entries WHERE id = ?`, id)
	return err
}

// listQuery selects rows; a zero time is no bound and Limit 0 no cap.
type listQuery struct {
	Since, Until time.Time
	Limit        int
}

// listRowsOf returns the rows matching q, newest first, and how many match.
func listRowsOf(tx *store.Tx, q listQuery) (out []row, total int, err error) {
	where := []string{"1 = 1"}
	var args []any
	if !q.Since.IsZero() {
		where = append(where, "at >= ?")
		args = append(args, ms(q.Since))
	}
	if !q.Until.IsZero() {
		where = append(where, "at <= ?")
		args = append(args, ms(q.Until))
	}
	cond := strings.Join(where, " AND ")
	if err := tx.QueryRow(`SELECT count(*) FROM blocked_entries WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	text := `SELECT ` + rowColumns + ` FROM blocked_entries WHERE ` + cond + ` ORDER BY at DESC, rowid DESC`
	if q.Limit > 0 {
		text += ` LIMIT ?`
		args = append(args, q.Limit)
	}
	rows, err := tx.Query(text, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// allRows returns every row, oldest first.
func allRows(tx *store.Tx) ([]row, error) {
	rows, err := tx.Query(`SELECT ` + rowColumns + ` FROM blocked_entries ORDER BY at, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []row
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// totals is how many items are kept, their file bytes and the oldest time.
func totals(tx *store.Tx) (count, bytes int, oldest *time.Time, err error) {
	var at sql.NullInt64
	err = tx.QueryRow(`SELECT count(*), coalesce(sum(bytes), 0), min(at) FROM blocked_entries`).Scan(&count, &bytes, &at)
	if at.Valid {
		t := fromMs(at.Int64)
		oldest = &t
	}
	return
}
