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

// numbered is a row with its number, by which rows are read a part at a time.
type numbered struct {
	row
	number int64
}

// rowsAfter returns at most limit rows after the number, in their order: what finds and
// deletes them.
func rowsAfter(tx *store.Tx, after int64, limit int) ([]numbered, error) {
	rows, err := tx.Query(`SELECT rowid, id, file, bytes FROM blocked_entries WHERE rowid > ? ORDER BY rowid LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []numbered
	for rows.Next() {
		var r numbered
		if err := rows.Scan(&r.number, &r.ID, &r.File, &r.Bytes); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// dropOldest deletes the rows of the oldest items other than keep until their files make up
// over bytes, at most limit of them.
func dropOldest(tx *store.Tx, keep string, over, limit int) ([]dropped, error) {
	return deleted(tx.Query(`DELETE FROM blocked_entries WHERE rowid IN (
	SELECT number FROM (SELECT number, sum(bytes) OVER (ORDER BY at, number) - bytes AS before
		FROM (SELECT rowid AS number, at, bytes FROM blocked_entries WHERE id != ? ORDER BY at, rowid LIMIT ?))
	WHERE before < ?) RETURNING file, bytes`, keep, limit, over))
}

// dropBefore deletes the rows of the items from before the time, at most limit of them.
func dropBefore(tx *store.Tx, t time.Time, limit int) ([]dropped, error) {
	return deleted(tx.Query(`DELETE FROM blocked_entries WHERE rowid IN (
	SELECT rowid FROM blocked_entries WHERE at < ? ORDER BY at, rowid LIMIT ?) RETURNING file, bytes`, ms(t), limit))
}

func deleted(rows *sql.Rows, err error) ([]dropped, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dropped
	for rows.Next() {
		var d dropped
		if err := rows.Scan(&d.file, &d.bytes); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// totals is how many items are kept and the bytes of their files.
func totals(tx *store.Tx) (count, bytes int, err error) {
	err = tx.QueryRow(`SELECT count(*), coalesce(sum(bytes), 0) FROM blocked_entries`).Scan(&count, &bytes)
	return count, bytes, err
}

// oldest is when the oldest item was refused; nil without one.
func oldest(tx *store.Tx) (*time.Time, error) {
	var at sql.NullInt64
	if err := tx.QueryRow(`SELECT min(at) FROM blocked_entries`).Scan(&at); err != nil || !at.Valid {
		return nil, err
	}
	t := fromMs(at.Int64)
	return &t, nil
}
