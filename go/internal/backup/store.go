package backup

import (
	"database/sql"
	"errors"
	"time"

	"nestbox/internal/core/records"
	"nestbox/internal/store"
)

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMs(v int64) time.Time { return time.UnixMilli(v).UTC() }

// runRecord is one row of backup_runs.
type runRecord struct {
	At             time.Time `json:"at" doc:"when it ran"`
	Trigger        string    `json:"trigger" doc:"schedule or request"`
	Destination    string    `json:"destination" doc:"where it went"`
	RunDir         string    `json:"run_dir,omitempty" doc:"the folder of this run"`
	Files          int       `json:"files" doc:"how many files it holds"`
	Copied         int       `json:"copied" doc:"how many of them were copied anew"`
	Bytes          int64     `json:"bytes" as:"copied_bytes" doc:"the bytes copied"`
	ManifestSHA256 string    `json:"manifest_sha256,omitempty" doc:"the SHA-256 of the run's list of files"`
	Result         string    `json:"result" doc:"ok, unusable (the destination cannot be used) or failed"`
	Message        string    `json:"message,omitempty" as:"what" doc:"why it did not go well"`
}

func insertRun(tx *store.Tx, r runRecord) error {
	_, err := tx.Exec(`INSERT INTO backup_runs (at, trigger_kind, destination, run_dir, files, copied, bytes,
		manifest_sha256, result, message) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, ms(r.At), r.Trigger, r.Destination,
		r.RunDir, r.Files, r.Copied, r.Bytes, r.ManifestSHA256, r.Result, r.Message)
	return err
}

// hadOKRun says whether a run into dest was recorded as done.
func hadOKRun(tx *store.Tx, dest string) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT COUNT(*) FROM backup_runs WHERE destination = ? AND result = ?`, dest, resultOK).Scan(&n)
	return n > 0, err
}

// lastRun is the run recorded last, or false: after a clock set back an earlier
// one may bear a later time.
func lastRun(tx *store.Tx) (runRecord, bool, error) {
	var r runRecord
	var at int64
	err := tx.QueryRow(`SELECT at, trigger_kind, destination, run_dir, files, copied, bytes, manifest_sha256, result,
		message FROM backup_runs ORDER BY id DESC LIMIT 1`).Scan(&at, &r.Trigger, &r.Destination, &r.RunDir,
		&r.Files, &r.Copied, &r.Bytes, &r.ManifestSHA256, &r.Result, &r.Message)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	r.At = fromMs(at)
	return r, err == nil, err
}

// target is where the daily backups go and when, as the settings say it; the zero
// value is no destination.
type target struct{ destination, schedule string }

// readTarget is the target stored and when it was set; the zero value for none.
func readTarget(tx *store.Tx) (t target, since time.Time, err error) {
	var at int64
	err = tx.QueryRow(`SELECT destination, schedule, set_at FROM backup_state WHERE id = 1`).Scan(&t.destination, &t.schedule, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return t, since, nil
	}
	return t, fromMs(at), err
}

// writeTarget stores the target and when it was set.
func writeTarget(tx *store.Tx, t target, since time.Time) error {
	if t == (target{}) {
		_, err := tx.Exec(`DELETE FROM backup_state`)
		return err
	}
	_, err := tx.Exec(`INSERT INTO backup_state (id, destination, schedule, set_at) VALUES (1, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET destination = excluded.destination, schedule = excluded.schedule, set_at = excluded.set_at`,
		t.destination, t.schedule, ms(since))
	return err
}

// deleteRunsBefore removes the run records older than the time, never the
// newest, which the schedule judges by, nor each destination's newest done
// run, which tells that its host folder must be there.
func deleteRunsBefore(tx *store.Tx, before time.Time) error {
	_, err := tx.Exec(`DELETE FROM backup_runs WHERE at < ?
		AND id <> (SELECT MAX(id) FROM backup_runs)
		AND id NOT IN (SELECT MAX(id) FROM backup_runs WHERE result = ? GROUP BY destination)`,
		ms(before), resultOK)
	return err
}

// sessionRow is a session as its record holds it.
type sessionRow = records.SessionRecord

// readSessions reads the sessions' records through the reader the
// module that keeps them contributes.
func (m *Module) readSessions(tx *store.Tx) ([]sessionRow, error) { return records.Sessions(m.c, tx) }
