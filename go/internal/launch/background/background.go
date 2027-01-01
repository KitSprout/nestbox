// Package background keeps the records of the sessions that nestbox opened in Claude
// Code's background, and ends them all where nestbox itself goes.
package background

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/opened"
	"nestbox/internal/proc"
	"nestbox/internal/store"
)

// table is that of the records, which the module that opens the sessions declares. A
// session is known by its address, which is never given again.
const table = "launch_sessions"

// Row is the record of one session, from before it is opened until its process is gone.
type Row struct {
	Folder  string
	Name    opened.Name
	Claude  string // the Claude Code version that opened it
	Nestbox string // and the nestbox version whose plugin it loads
	Began   time.Time
	// Job is the short id that claude --bg printed, "" until then.
	Job string
	// Session is the session's id, and PID, Start and Run name its process; not known
	// before Claude Code's record of it was found.
	Session string
	PID     int
	Start   time.Time
	Run     string
	// Bridged: the record had an id at the backend. Archived: the session was seen
	// archived in the app since. Stop: its process is to end.
	Bridged, Archived, Stop bool
}

// Known reports whether the session's process is known.
func (r Row) Known() bool { return r.PID != 0 }

// Opened is the session as others know it.
func (r Row) Opened() opened.Session {
	return opened.Session{ID: r.Session, Folder: r.Folder, Address: r.Name.Address, Seq: r.Name.Seq, PID: r.PID, Start: r.Start, Run: r.Run, Nestbox: r.Nestbox}
}

// Wait is how long a session may take from the moment it is opened until its process is
// known. Whether its hooks run is not asked here.
const Wait = coredecl.DeliveryAckWait

// Late is how long a session whose record did not come in time is still looked for: it
// is no longer waited for, but it is nestbox's to stop once it is known.
const Late = time.Hour

// Of is the process among found, by now, that is the session's. One that began after the wait
// is not: a person has gone on with the session by hand. While the wait goes on none did,
// whatever its start says: the clock can have been set since. false also where it is not
// clear which of several it is.
func (r Row) Of(found []claudecli.BackgroundSession, now time.Time) (s claudecli.BackgroundSession, ok bool) {
	waits := now.Sub(r.Began) < Wait
	for _, f := range found {
		if !waits && f.Start.After(r.Began.Add(Wait)) {
			continue
		}
		if ok {
			return claudecli.BackgroundSession{}, false
		}
		s, ok = f, true
	}
	return s, ok
}

// Took is the row with the process s.
func (r Row) Took(s claudecli.BackgroundSession) Row {
	r.Session, r.PID, r.Start, r.Run, r.Bridged = s.ID, s.PID, s.Start, s.Run, s.Bridge != ""
	return r
}

// Load reads every record, in the order in which the sessions were opened.
func Load(tx *store.Tx) ([]Row, error) {
	rows, err := tx.Query(`SELECT address, folder, seq, title, claude, nestbox, began, job, session, pid, start, run, bridged, archived, stop
		FROM launch_sessions ORDER BY began, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		var began, start int64
		if err := rows.Scan(&r.Name.Address, &r.Folder, &r.Name.Seq, &r.Name.Title, &r.Claude, &r.Nestbox, &began, &r.Job, &r.Session,
			&r.PID, &start, &r.Run, &r.Bridged, &r.Archived, &r.Stop); err != nil {
			return nil, err
		}
		r.Began = time.UnixMilli(began)
		if start != 0 {
			r.Start = time.UnixMilli(start)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Save writes a record.
func Save(tx *store.Tx, r Row) error {
	var start int64
	if !r.Start.IsZero() {
		start = r.Start.UnixMilli()
	}
	_, err := tx.Exec(`INSERT INTO launch_sessions (address, folder, seq, title, claude, nestbox, began, job, session, pid, start, run, bridged, archived, stop)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (address) DO UPDATE SET job = excluded.job, session = excluded.session, pid = excluded.pid, start = excluded.start,
			run = excluded.run, bridged = excluded.bridged, archived = excluded.archived, stop = excluded.stop`,
		r.Name.Address, r.Folder, r.Name.Seq, r.Name.Title, r.Claude, r.Nestbox, r.Began.UnixMilli(), r.Job, r.Session, r.PID, start, r.Run,
		r.Bridged, r.Archived, r.Stop)
	return err
}

// Delete takes a record out.
func Delete(tx *store.Tx, address string) error {
	_, err := tx.Exec(`DELETE FROM launch_sessions WHERE address = ?`, address)
	return err
}

// read are the records of an installation whose warden may be of a version that kept none.
func read(ctx context.Context, db *store.DB) (rows []Row, err error) {
	err = db.Tx(ctx, func(tx *store.Tx) (err error) {
		var there int
		if err = tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&there); err != nil || there == 0 {
			return err
		}
		rows, err = Load(tx)
		return err
	})
	return rows, err
}

// Running is how many of the sessions on record run, one that is being opened among them.
func Running(ctx context.Context, db *store.DB, p proc.Proc, now time.Time) (n int, err error) {
	rows, err := read(ctx, db)
	for _, r := range rows {
		if !r.Known() && !now.Before(r.Began.Add(Wait)) {
			continue // it did not open, as far as is known
		}
		if r.Known() {
			if i, err := p.Get(r.PID); errors.Is(err, proc.ErrNotFound) || err == nil && (i.Ended || !i.Is(r.Start, r.Run)) {
				continue
			}
		}
		n++
	}
	return n, err
}

// All is what StopAll works with: the records of an installation whose warden has
// ended.
type All struct {
	DB *store.DB
	// Output is the file of what claude --bg printed for a session, and Settings the
	// session's own settings file.
	Output, Settings func(short string, seq int) string
	// Files is the folder of all of these.
	Files string
	// Exe is the executable of a Claude Code version, "" where it is not there, and
	// Newest that of the newest one that is.
	Exe       func(version string) string
	Newest    string
	Env       []string // that of the folders' sessions
	ConfigDir string
	Proc      proc.Proc
	UID       int
	Clock     clock.Clock
}

// StopAll ends every session that nestbox opened and that still runs, archived in the
// app with it, and forgets each that is gone. What a person opened is no record's and
// goes on, and so does Claude Code's supervisor. The error names those that still run.
func StopAll(ctx context.Context, a All) error {
	rows, err := read(ctx, a.DB)
	if err != nil {
		return err
	}
	var errs []error
	env, _ := Environ(a.Env)
	for _, r := range rows {
		for !r.Known() {
			if r.Job = cmp.Or(r.Job, claudecli.OpenedJob(a.Output(r.Folder, r.Name.Seq), r.Name.Title)); r.Job != "" {
				if s, ok := r.Of(claudecli.BackgroundSessions(a.ConfigDir, a.Proc, a.UID, r.Job), a.Clock.Now()); ok {
					r = r.Took(s)
				}
			}
			// One that is just being opened gets its time.
			if r.Known() || !a.Clock.Now().Before(r.Began.Add(Wait)) {
				break
			}
			if err := clock.Sleep(ctx, a.Clock, time.Second/2); err != nil {
				return errors.Join(append(errs, err)...)
			}
		}
		if !r.Known() && r.Job != "" && a.Clock.Now().Before(r.Began.Add(Late)) {
			errs = append(errs, fmt.Errorf("%s: it was opened a short while ago and Claude Code keeps no record of it yet, so it may still run", r.Name.Title))
			continue
		}
		if r.Known() {
			err := claudecli.StopBackground(ctx, claudecli.Stopping{Exe: cmp.Or(a.Exe(r.Claude), a.Newest), Env: env, ConfigDir: a.ConfigDir,
				Job: r.Job, PID: r.PID, UID: a.UID, Start: r.Start, Run: r.Run, Proc: a.Proc, Clock: a.Clock})
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", r.Name.Title, err))
				continue
			}
		}
		_ = os.Remove(a.Settings(r.Folder, r.Name.Seq))
		_ = os.Remove(a.Output(r.Folder, r.Name.Seq))
		// A record that stays, of a database that is only read, is of a process that is gone.
		_ = a.DB.Tx(ctx, func(tx *store.Tx) error { return Delete(tx, r.Name.Address) })
	}
	if len(errs) == 0 { // what a warden left that was killed while it wrote one
		_ = os.RemoveAll(a.Files)
	}
	return errors.Join(errs...)
}
