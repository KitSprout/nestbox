package usage

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/store"
)

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMs(v int64) time.Time { return time.UnixMilli(v).UTC() }

// insertReading stores one reading with its quotas and returns its id.
func insertReading(tx *store.Tx, trigger string, r reading) (int64, error) {
	var cached int64
	if r.Cached != nil {
		cached = ms(*r.Cached)
	}
	ok := 0
	if r.OK {
		ok = 1
	}
	res, err := tx.Exec(`INSERT INTO usage_reads (read_at, trigger_kind, ok, reason, source, login, cached_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, ms(r.ReadAt), trigger, ok, r.Reason, r.Source, strings.ToLower(r.Account), cached)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	for i, q := range r.Quotas {
		var reset any
		if q.ResetsAt != nil {
			reset = ms(*q.ResetsAt)
		}
		if _, err := tx.Exec(`INSERT INTO usage_quotas (read_id, pos, kind, scope, percent, resets_at, severity, raw)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, i, q.Kind, q.Scope, q.Percent, reset, q.Severity, string(q.Raw)); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// historyQuery selects recorded readings.
type historyQuery struct {
	Since, Until time.Time // zero: no bound
	Kind, Login  string
	Trigger      string
	Limit        int
}

type storedRead struct {
	ID      int64
	Trigger string
	reading
}

// queryReads returns the readings matching q, newest first, at most Limit of
// them (Limit 0: all), and how many match in all. A Kind keeps only the
// quotas of that kind and the readings that have one.
func queryReads(tx *store.Tx, q historyQuery) (out []storedRead, total int, err error) {
	where := []string{"1 = 1"}
	var args []any
	if !q.Since.IsZero() {
		where = append(where, "r.read_at >= ?")
		args = append(args, ms(q.Since))
	}
	if !q.Until.IsZero() {
		where = append(where, "r.read_at <= ?")
		args = append(args, ms(q.Until))
	}
	if q.Login != "" {
		where = append(where, "substr(r.login, 1, ?) = ?")
		args = append(args, len(q.Login), strings.ToLower(q.Login))
	}
	if q.Trigger != "" {
		where = append(where, "r.trigger_kind = ?")
		args = append(args, q.Trigger)
	}
	if q.Kind != "" {
		where = append(where, "EXISTS (SELECT 1 FROM usage_quotas k WHERE k.read_id = r.id AND k.kind = ?)")
		args = append(args, q.Kind)
	}
	cond := strings.Join(where, " AND ")
	if err := tx.QueryRow(`SELECT count(*) FROM usage_reads r WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	sqlText := `SELECT r.id, r.read_at, r.trigger_kind, r.ok, r.reason, r.source, r.login, r.cached_at FROM usage_reads r
		WHERE ` + cond + ` ORDER BY r.read_at DESC, r.id DESC`
	if q.Limit > 0 {
		sqlText += ` LIMIT ?`
		args = append(args, q.Limit)
	}
	rows, err := tx.Query(sqlText, args...)
	if err != nil {
		return nil, 0, err
	}
	for rows.Next() {
		var s storedRead
		var at, cached int64
		var ok int
		if err := rows.Scan(&s.ID, &at, &s.Trigger, &ok, &s.Reason, &s.Source, &s.Account, &cached); err != nil {
			rows.Close()
			return nil, 0, err
		}
		s.ReadAt, s.OK = fromMs(at), ok != 0
		if cached > 0 {
			c := fromMs(cached)
			s.Cached = &c
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()
	for i := range out {
		qs, err := quotasOf(tx, out[i].ID, q.Kind)
		if err != nil {
			return nil, 0, err
		}
		out[i].Quotas = qs
	}
	return out, total, nil
}

func quotasOf(tx *store.Tx, id int64, kind string) ([]claudecli.Quota, error) {
	sqlText := `SELECT kind, scope, percent, resets_at, severity, raw FROM usage_quotas WHERE read_id = ?`
	args := []any{id}
	if kind != "" {
		sqlText += ` AND kind = ?`
		args = append(args, kind)
	}
	rows, err := tx.Query(sqlText+` ORDER BY pos`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []claudecli.Quota
	for rows.Next() {
		var q claudecli.Quota
		var pct sql.NullFloat64
		var reset sql.NullInt64
		var raw string
		if err := rows.Scan(&q.Kind, &q.Scope, &pct, &reset, &q.Severity, &raw); err != nil {
			return nil, err
		}
		if pct.Valid {
			p := pct.Float64
			q.Percent = &p
		}
		if reset.Valid {
			t := fromMs(reset.Int64)
			q.ResetsAt = &t
		}
		if raw != "" && json.Valid([]byte(raw)) {
			q.Raw = json.RawMessage(raw)
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// deleteReadsBefore removes the readings made before the time; their quotas
// go with them.
func deleteReadsBefore(tx *store.Tx, before time.Time) error {
	_, err := tx.Exec(`DELETE FROM usage_reads WHERE read_at < ?`, ms(before))
	return err
}

// renameAccount gives the readings stored under one account's name another.
func renameAccount(tx *store.Tx, from, to string) error {
	_, err := tx.Exec(`UPDATE usage_reads SET login = ? WHERE login = ?`, strings.ToLower(to), strings.ToLower(from))
	return err
}

// newestRecorded is the newest read recorded by the interval, or false.
func newestRecorded(tx *store.Tx) (reading, bool, error) {
	got, _, err := queryReads(tx, historyQuery{Trigger: triggerRecord, Limit: 1})
	if err != nil || len(got) == 0 {
		return reading{}, false, err
	}
	return got[0].reading, true, nil
}

// newestRead is the newest recorded reading of any trigger, or false.
func newestRead(tx *store.Tx) (reading, bool, error) {
	got, _, err := queryReads(tx, historyQuery{Limit: 1})
	if err != nil || len(got) == 0 {
		return reading{}, false, err
	}
	return got[0].reading, true, nil
}
