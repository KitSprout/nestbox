package folders

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"nestbox/internal/core/records"
	"nestbox/internal/store"
)

// States of a short name in folders_names.
const (
	nameReserved = "reserved" // held by a pending add
	nameUsed     = "used"     // a listed folder's
	nameRetired  = "retired"  // a removed folder's; never issued again
)

// takenNames lists every short name ever used, reserved or retired.
func takenNames(tx *store.Tx) (map[string]bool, error) {
	rows, err := tx.Query(`SELECT short FROM folders_names`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{entryShort: true, allShort: true}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out[s] = true
	}
	return out, rows.Err()
}

// nameState is the state of a short name; "" when it was never used.
func nameState(tx *store.Tx, short string) (string, error) {
	var st string
	err := tx.QueryRow(`SELECT state FROM folders_names WHERE short = ?`, short).Scan(&st)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return st, err
}

// nameOf reports whether the short name is in use by the folder at path.
func nameOf(tx *store.Tx, short, path string) (bool, error) {
	var of string
	err := tx.QueryRow(`SELECT path FROM folders_names WHERE short = ? AND state = ?`, short, nameUsed).Scan(&of)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && (of == path || sameFolder(of, path)), err
}

// reserveName holds a short name for a pending add.
func reserveName(tx *store.Tx, short, path string, now time.Time) error {
	_, err := tx.Exec(`INSERT INTO folders_names (short, state, path, since) VALUES (?, ?, ?, ?)`,
		short, nameReserved, path, now.UnixMilli())
	return err
}

// releaseName gives back a reserved name that no add used. A name that is
// used or retired is not touched.
func releaseName(tx *store.Tx, short string) error {
	_, err := tx.Exec(`DELETE FROM folders_names WHERE short = ? AND state = ?`, short, nameReserved)
	return err
}

// useName records that a listed folder has the short name.
func useName(tx *store.Tx, short, path string, now time.Time) error {
	_, err := tx.Exec(`INSERT INTO folders_names (short, state, path, since) VALUES (?, ?, ?, ?)
		ON CONFLICT(short) DO UPDATE SET state = ?, path = ?`, short, nameUsed, path, now.UnixMilli(), nameUsed, path)
	return err
}

// retireName records that the folder was removed; its short name is never
// issued again.
func retireName(tx *store.Tx, short string, now time.Time) error {
	_, err := tx.Exec(`INSERT INTO folders_names (short, state, since) VALUES (?, ?, ?)
		ON CONFLICT(short) DO UPDATE SET state = ?`, short, nameRetired, now.UnixMilli(), nameRetired)
	return err
}

// retiredNames lists the short names of removed folders.
func retiredNames(tx *store.Tx) ([]string, error) {
	rows, err := tx.Query(`SELECT short FROM folders_names WHERE state = ?`, nameRetired)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// currentHostName is the host name recorded as current; "" for none.
func currentHostName(tx *store.Tx) (string, error) {
	var n string
	err := tx.QueryRow(`SELECT name FROM folders_host_names WHERE current = 1`).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return n, err
}

// recordHostName makes name the current host name; earlier names stay.
func recordHostName(tx *store.Tx, name string, now time.Time) error {
	if _, err := tx.Exec(`UPDATE folders_host_names SET current = 0 WHERE name <> ?`, name); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO folders_host_names (name, current, since) VALUES (?, 1, ?)
		ON CONFLICT(name) DO UPDATE SET current = 1`, name, now.UnixMilli())
	return err
}

// trustRow is what nestbox keeps of a trust key it handled.
type trustRow struct {
	Key          string
	Predates     bool     // the key was trusted before nestbox's add
	Folders      []string // the listed folders that use it
	CoversHome   bool     // the key is on or above the home directory
	RevokeFailed bool     // a removal could not revoke it; tried again at each start
	Since        time.Time
}

// getTrust reads a key's row; ok is false when nestbox never handled the key.
func getTrust(tx *store.Tx, key string) (row trustRow, ok bool, err error) {
	var folders string
	var predates, home, failed int
	var since int64
	err = tx.QueryRow(`SELECT predates, folders, covers_home, revoke_failed, since FROM folders_trust WHERE key = ?`,
		key).Scan(&predates, &folders, &home, &failed, &since)
	if errors.Is(err, sql.ErrNoRows) {
		return trustRow{}, false, nil
	}
	if err != nil {
		return trustRow{}, false, err
	}
	row = trustRow{Key: key, Predates: predates == 1, CoversHome: home == 1, RevokeFailed: failed == 1,
		Since: time.UnixMilli(since)}
	_ = json.Unmarshal([]byte(folders), &row.Folders)
	return row, true, nil
}

// putTrust writes a key's row.
func putTrust(tx *store.Tx, r trustRow) error {
	folders, _ := json.Marshal(slices.Sorted(slices.Values(r.Folders)))
	_, err := tx.Exec(`INSERT INTO folders_trust (key, predates, folders, covers_home, revoke_failed, since)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET predates = ?, folders = ?, covers_home = ?, revoke_failed = ?`,
		r.Key, b2i(r.Predates), string(folders), b2i(r.CoversHome), b2i(r.RevokeFailed), r.Since.UnixMilli(),
		b2i(r.Predates), string(folders), b2i(r.CoversHome), b2i(r.RevokeFailed))
	return err
}

// dropTrust forgets a key nestbox no longer handles.
func dropTrust(tx *store.Tx, key string) error {
	_, err := tx.Exec(`DELETE FROM folders_trust WHERE key = ?`, key)
	return err
}

// trustOf finds the row of the key a listed folder uses.
func trustOf(tx *store.Tx, folder string) (trustRow, bool, error) {
	rows, err := tx.Query(`SELECT key FROM folders_trust`)
	if err != nil {
		return trustRow{}, false, err
	}
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return trustRow{}, false, err
		}
		keys = append(keys, k)
	}
	rows.Close()
	for _, k := range keys {
		r, ok, err := getTrust(tx, k)
		if err != nil {
			return trustRow{}, false, err
		}
		if ok && slices.Contains(r.Folders, folder) {
			return r, true, nil
		}
	}
	return trustRow{}, false, nil
}

// failedRevokes lists the keys whose revocation is still to be retried.
func failedRevokes(tx *store.Tx) ([]trustRow, error) {
	rows, err := tx.Query(`SELECT key FROM folders_trust WHERE revoke_failed = 1`)
	if err != nil {
		return nil, err
	}
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return nil, err
		}
		keys = append(keys, k)
	}
	rows.Close()
	var out []trustRow
	for _, k := range keys {
		r, ok, err := getTrust(tx, k)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, r)
		}
	}
	return out, nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// readRecords reads every short name with a path and every name the host
// has had, each oldest first, for the other modules, as the core's folder reader.
func readRecords(tx *store.Tx) (records.FolderRecords, error) {
	var out records.FolderRecords
	rows, err := tx.Query(`SELECT short, path, state = ? FROM folders_names WHERE path <> '' AND state <> ? ORDER BY since, rowid`, nameRetired, nameReserved)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k records.KnownFolder
		if err := rows.Scan(&k.Short, &k.Path, &k.Retired); err != nil {
			return out, err
		}
		out.Known = append(out.Known, k)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	names, err := tx.Query(`SELECT name FROM folders_host_names ORDER BY since`)
	if err != nil {
		return out, err
	}
	defer names.Close()
	for names.Next() {
		var n string
		if err := names.Scan(&n); err != nil {
			return out, err
		}
		out.HostNames = append(out.HostNames, n)
	}
	return out, names.Err()
}
