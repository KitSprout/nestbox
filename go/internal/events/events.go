// Package events records what the user has to handle, and what is only kept
// for the record. Each module defines its event codes once, with Define, and
// produces events only through a Store. An action event needs the user: the
// store keeps one open event per matter (code, host, folder and content
// key), updating it when the matter occurs again, closing it when its cause
// clears or when someone marks it handled (an acknowledged one then holds its
// matter, so it does not open again until its cause clears). A record event
// never opens, its state is record; every occurrence is a row of its own, seen
// only on query. The store deletes closed events after the log retention, and
// lists events for status and the events commands and tools. Every change of
// an event is also one record of the operational log, and each new action
// event is handed to the outputs added with AddOutput. Beside each action event
// stands whether its opening and its end were handed out (Due, HandedOut): the
// store says that something is due, and who is given it is not known here.
package events

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// Module is the name the package's table and migrations are declared under.
const Module = "events"

var migrations = []decl.Migration{
	{Version: 1, SQL: `CREATE TABLE events (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		code        TEXT NOT NULL,
		kind        TEXT NOT NULL,
		host     TEXT NOT NULL,
		folder      TEXT NOT NULL DEFAULT '',
		what        TEXT NOT NULL,
		todo        TEXT NOT NULL DEFAULT '',
		state       TEXT NOT NULL,
		dedupe_key  TEXT NOT NULL,
		content_key TEXT NOT NULL DEFAULT '',
		fields      TEXT NOT NULL DEFAULT '',
		started_at  INTEGER NOT NULL,
		updated_at  INTEGER NOT NULL,
		ended_at    INTEGER NOT NULL DEFAULT 0,
		marked_by   TEXT NOT NULL DEFAULT '',
		shown       INTEGER NOT NULL DEFAULT 0,
		held        INTEGER NOT NULL DEFAULT 0
	);
	CREATE UNIQUE INDEX events_matter ON events (dedupe_key) WHERE state = 'open' OR held = 1;
	CREATE INDEX events_ended ON events (ended_at) WHERE state != 'open'`},
	// The former information kind is gone: what it held is kept as records,
	// which never open.
	{Version: 2, SQL: `UPDATE events SET kind = 'record', state = 'resolved', held = 0,
		ended_at = CASE WHEN ended_at = 0 THEN updated_at ELSE ended_at END WHERE kind = 'info'`},
	// Two codes became records that open nothing: a refused release, and a
	// service settings file a command changed and nestbox put back (formerly a
	// kind of unconfirmed change, told apart by its key). Whatever the previous
	// build stored of them, open or acknowledged, is closed and kept as a record.
	{Version: 3, SQL: `UPDATE events SET code = 'service_settings_restored'
		WHERE code = 'unconfirmed_change_detected' AND content_key LIKE 'service_settings:%';
	UPDATE events SET kind = 'record', state = 'resolved', held = 0,
		ended_at = CASE WHEN ended_at = 0 THEN updated_at ELSE ended_at END
		WHERE code IN ('nestbox_update_refused', 'service_settings_restored') AND kind = 'action'`},
	// Whether the opening and the end of each event were handed out to the
	// extensions that ask for events.
	{Version: 4, SQL: `ALTER TABLE events ADD COLUMN opening_handed_out INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE events ADD COLUMN end_handed_out INTEGER NOT NULL DEFAULT 0;`},
	// The state is stored in the word that is shown. What opened and what ended
	// before there were marks counts as handed out; the end of an acknowledged
	// event whose cause lasts is still to come. Nothing read "shown".
	{Version: 5, MinReader: 2, SQL: `UPDATE events SET state = 'record' WHERE kind = 'record';
	UPDATE events SET state = 'closed' WHERE state = 'resolved';
	UPDATE events SET opening_handed_out = 1, end_handed_out = CASE WHEN state = 'open' OR held = 1 THEN 0 ELSE 1 END;
	ALTER TABLE events DROP COLUMN shown;`},
	// What is still to be handed out is looked for after each change of an event.
	{Version: 6, SQL: `CREATE INDEX events_due ON events (id) WHERE ` + due},
}

// due is what of an event is still to be handed out: its opening, or its end, which is there
// once it is neither open nor held by an acknowledgement.
const due = `opening_handed_out = 0 OR end_handed_out = 0 AND state != 'open' AND held = 0`

// convertStates counts the events, whose states and marks the table's own
// migration writes.
var convertStates = decl.Converter{Format: store.FormatName, From: 1, Converts: []string{"events.state", "events.shown"},
	Run: func(c decl.Conversion) error {
		var n int
		if err := c.Tx().QueryRow(`SELECT count(*) FROM events`).Scan(&n); err != nil {
			return fmt.Errorf("events: %w", err)
		}
		c.Count("events", n)
		return nil
	}}

// Declare adds the package's table and migrations to its declarations, with
// the shared codes. Every other code is defined by the module that emits it.
func Declare(d *decl.Decl) {
	d.Table("events")
	d.Migration(migrations...)
	d.Converter(convertStates)
	for _, c := range sharedCodes {
		d.Code(c)
	}
}

// State is an event's state, as it is stored, logged and shown.
type State string

const (
	Open         State = "open"
	Closed       State = "closed"       // its cause cleared
	Acknowledged State = "acknowledged" // someone marked it handled
	Recorded     State = "record"       // a record event, which never opens
)

var (
	// ErrUndeclared: the code is not among those the store was given.
	ErrUndeclared = errors.New("the event code is not declared")
	// ErrNotOpen: no open event has that id (it ended, is a record, or does
	// not exist).
	ErrNotOpen = errors.New("no open event with that id")
)

// Occurrence is one occurrence of a matter, as a module emits it.
type Occurrence struct {
	Folder string // the folder's short name; "" for the whole host
	// Form names the wording of the code's text, filled from Fields, when
	// What is not given; "" is the code's first form.
	Form string
	What string // what happened, in plain English
	ToDo string // what the user can do; "" when nothing
	// Key tells this matter from the others of its code, host and
	// folder, such as the release a refused update is about; "" when the
	// code and the folder are enough.
	Key    string
	Fields map[string]string // details for programs
}

// Event is one stored event.
type Event struct {
	ID     int64
	Code   string
	Kind   decl.EventKind // as stored; 0 for a kind this version does not know
	Known  bool           // the code is one this program declares
	Host   string
	Folder string
	What   string
	ToDo   string
	// Brief is the event's state in a few words, from its code's template
	// and its fields.
	Brief   string
	Key     string
	Fields  map[string]string
	State   State
	Started time.Time
	Updated time.Time // the last occurrence
	Ended   time.Time // zero while open
	// MarkedBy is who marked it handled: a session's address or the
	// terminal.
	MarkedBy string
	// Held: an acknowledged action event whose cause has not cleared yet;
	// while held, the same matter opens no new event.
	Held bool
}

// NeedsUser reports whether the user must act on the event now: one that
// ended or was acknowledged waits for nobody.
func (e Event) NeedsUser() bool { return e.Kind == Action && e.State == Open }

// Output receives each new action event once it is stored. Its
// error is logged, not returned to the module that emitted the event.
type Output interface {
	Deliver(ctx context.Context, e Event) error
}

// Options are what a store is opened with.
type Options struct {
	// Host is the host name events are recorded under; a store
	// without it only lists.
	Host string
	// Codes are every code the program declares.
	Codes []decl.Code
	Clock clock.Clock  // nil: the real clock
	Log   *logx.Logger // nil: no records
	// Tx runs the transaction of each simple form (Emit, Resolve, Ack and
	// the others without a *store.Tx); nil: a transaction of its own. The
	// warden gives one that joins the transaction its loop has open, so a
	// simple form called inside it does not wait for that transaction.
	Tx func(ctx context.Context, fn func(*store.Tx) error) error
	// Home is the home folder a path in a text is written under as ~;
	// "": paths are written in full.
	Home string
	// Changed is called once an event that opened or ended is stored: there is something to
	// hand out (Due). nil: nobody hands anything out.
	Changed func()
	// Hosts gives the names that the host has and had, which an address in a text is
	// written without; nil: Host alone.
	Hosts func(tx *store.Tx) []string
}

// Store records the events of one host in its database.
type Store struct {
	tx    func(ctx context.Context, fn func(*store.Tx) error) error
	clk   clock.Clock
	log   *logx.Logger
	codes map[string]decl.Code

	mu      sync.Mutex // guards host and outputs; the database serialises the changes
	host    string
	outputs []Output
	home    string
	hosts   func(tx *store.Tx) []string
	changed func()
}

// New returns the store over db, which holds the migrated events table.
func New(db *store.DB, o Options) (*Store, error) {
	if o.Clock == nil {
		o.Clock = clock.Real()
	}
	if o.Tx == nil {
		o.Tx = db.Tx
	}
	s := &Store{tx: o.Tx, clk: o.Clock, log: o.Log.WithComp("events"), codes: map[string]decl.Code{},
		host: o.Host, home: o.Home, hosts: o.Hosts, changed: o.Changed}
	if s.changed == nil {
		s.changed = func() {}
	}
	if s.hosts == nil {
		s.hosts = func(*store.Tx) []string { return []string{o.Host} }
	}
	for _, c := range o.Codes {
		if _, dup := s.codes[c.Name()]; dup {
			return nil, fmt.Errorf("event code %q is declared twice", c.Name())
		}
		s.codes[c.Name()] = c
	}
	return s, nil
}

// AddOutput adds an output for the action events opened from now on.
func (s *Store) AddOutput(o Output) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outputs = append(s.outputs, o)
}

func (s *Store) declared(c *Code) error {
	if c == nil || s.codes[c.Name()] != decl.Code(c) {
		name := "<nil>"
		if c != nil {
			name = c.Name()
		}
		return fmt.Errorf("%w: %q", ErrUndeclared, name)
	}
	return nil
}

// dedupeKey is the matter's four parts as one JSON array, so no content key
// can make two matters look alike.
func dedupeKey(code, host, folder, key string) string {
	b, _ := json.Marshal([]string{code, host, folder, key}) // strings always encode
	return string(b)
}

func millis(t time.Time) int64 { return t.UnixMilli() }

func fromMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

// Emit records an occurrence of code in a transaction of its own, or the one
// Options.Tx gives; see EmitTx. Code that runs inside a transaction of the
// database calls EmitTx with it instead, unless Options.Tx joins it: the
// database has one connection, so a transaction opened here would wait for
// the caller's.
func (s *Store) Emit(ctx context.Context, c *Code, o Occurrence) (int64, error) {
	var id int64
	err := s.inTx(ctx, func(tx *store.Tx) error {
		var err error
		id, err = s.EmitTx(ctx, tx, c, o)
		return err
	})
	return id, err
}

// EmitTx records an occurrence of code in the caller's transaction. While
// an event of the same matter is open, the occurrence updates it (what
// happened, what to do, the details and the time of the last occurrence) and
// its id is returned. While the matter is acknowledged and its cause has not
// cleared, the occurrence changes nothing and the acknowledged event's id is
// returned. Otherwise a new event opens. A record event is stored
// closed, every occurrence a row of its own. The operational record is
// written, and a new event handed to every output, once the transaction has
// committed: a rolled-back event is never seen.
func (s *Store) EmitTx(ctx context.Context, tx *store.Tx, c *Code, o Occurrence) (int64, error) {
	if err := s.declared(c); err != nil {
		return 0, err
	}
	if o.What == "" && len(c.forms) > 0 {
		// A command the text quotes may name the event's folder.
		parts := maps.Clone(o.Fields)
		if _, ok := parts["folder"]; !ok && o.Folder != "" {
			if parts == nil {
				parts = map[string]string{}
			}
			parts["folder"] = o.Folder
		}
		what, todo, err := c.Compose(o.Form, parts, s.home, s.hosts(tx)...)
		if err != nil {
			return 0, err
		}
		o.What, o.ToDo = what, todo
	}
	if o.What == "" {
		return 0, fmt.Errorf("event %s: what happened is required", c.Name())
	}
	fields := ""
	if len(o.Fields) > 0 {
		b, err := json.Marshal(o.Fields)
		if err != nil {
			return 0, err
		}
		fields = string(b)
	}
	host, outputs := s.current()
	if host == "" {
		return 0, fmt.Errorf("event %s: the store has no host name", c.Name())
	}
	now := s.clk.Now()
	ev := Event{Code: c.Name(), Kind: c.Kind(), Known: true, Host: host, Folder: o.Folder, What: o.What,
		ToDo: o.ToDo, Key: o.Key, Fields: o.Fields, State: Open, Started: now, Updated: now}
	if c.Kind() == Record {
		ev.State, ev.Ended = Recorded, now
	}
	key := dedupeKey(ev.Code, ev.Host, ev.Folder, ev.Key)
	op, err := s.emit(ctx, tx, &ev, key, fields)
	if err != nil {
		return 0, fmt.Errorf("event %s: %w", c.Name(), err)
	}
	if op == "" {
		return ev.ID, nil
	}
	tx.AfterCommit(func() {
		s.record(op, ev)
		if op != "events.open" {
			return
		}
		s.changed()
		for _, out := range outputs {
			if derr := out.Deliver(ctx, ev); derr != nil {
				s.log.WithFolder(ev.Folder).WarnErr("events.deliver", logx.Code(derr, "event_output_failed"),
					"An event could not be handed to an output.", "event", ev.ID, "code", ev.Code)
			}
		}
	})
	return ev.ID, nil
}

// emit stores ev, updating the open event of its matter if there is one,
// and returns the operation of its record: "" when the matter is held and
// nothing changed.
func (s *Store) emit(ctx context.Context, tx *store.Tx, ev *Event, key, fields string) (string, error) {
	now := millis(ev.Updated)
	if ev.State == Open {
		var id int64
		var state string
		err := tx.QueryRowContext(ctx, `SELECT id, state FROM events
			WHERE dedupe_key = ? AND (state = 'open' OR held = 1)`, key).Scan(&id, &state)
		if err == nil && state != string(Open) {
			ev.ID = id
			return "", nil
		}
		if err == nil {
			ev.ID = id // the stored start stays; only the record is written from ev
			_, err = tx.ExecContext(ctx, `UPDATE events SET what = ?, todo = ?, fields = ?, updated_at = ? WHERE id = ?`,
				ev.What, ev.ToDo, fields, now, id)
			return "events.update", err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	record := ev.State != Open // which nobody is given
	res, err := tx.ExecContext(ctx, `INSERT INTO events (code, kind, host, folder, what, todo, state, dedupe_key,
		content_key, fields, started_at, updated_at, ended_at, opening_handed_out, end_handed_out)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.Code, ev.Kind.String(), ev.Host, ev.Folder, ev.What, ev.ToDo, string(ev.State), key, ev.Key, fields,
		now, now, millis(ev.Ended), record, record)
	if err != nil {
		return "", err
	}
	ev.ID, err = res.LastInsertId()
	if record {
		return "events.record", err
	}
	return "events.open", err
}

// current returns the host name and the outputs as they are now.
func (s *Store) current() (string, []Output) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.host, slices.Clone(s.outputs)
}

// record writes the operational record of one change of an event.
func (s *Store) record(op string, ev Event, extra ...any) {
	s.log.WithFolder(ev.Folder).Info(op, "An event changed.",
		append([]any{"event", ev.ID, "code", ev.Code, "state", string(ev.State)}, extra...)...)
}

// inTx runs fn in a transaction of its own (or Options.Tx's), for the simple
// forms of the methods that also take the caller's.
func (s *Store) inTx(ctx context.Context, fn func(*store.Tx) error) error { return s.tx(ctx, fn) }

// Resolve closes the open event of code, folder and content key because its
// cause cleared, in a transaction of its own; see ResolveTx.
func (s *Store) Resolve(ctx context.Context, c *Code, folder, key string) (n int, err error) {
	err = s.inTx(ctx, func(tx *store.Tx) error { n, err = s.ResolveTx(ctx, tx, c, folder, key); return err })
	return n, err
}

// ResolveTx closes the open event of code, folder and content key because
// its cause cleared, or ends the hold of its acknowledged one, in the
// caller's transaction, and returns how many matters ended (0 or 1).
func (s *Store) ResolveTx(ctx context.Context, tx *store.Tx, c *Code, folder, key string) (int, error) {
	if err := s.declared(c); err != nil {
		return 0, err
	}
	return s.resolve(ctx, tx, `code = ? AND folder = ? AND content_key = ?`, c.Name(), folder, key)
}

// ResolveAll closes every open event of code and folder, whatever its content
// key, such as every login reminder at renewal, in a transaction of its own;
// see ResolveAllTx.
func (s *Store) ResolveAll(ctx context.Context, c *Code, folder string) (n int, err error) {
	err = s.inTx(ctx, func(tx *store.Tx) error { n, err = s.ResolveAllTx(ctx, tx, c, folder); return err })
	return n, err
}

// ResolveAllTx closes every open event of code and folder, whatever its
// content key, in the caller's transaction.
func (s *Store) ResolveAllTx(ctx context.Context, tx *store.Tx, c *Code, folder string) (int, error) {
	if err := s.declared(c); err != nil {
		return 0, err
	}
	return s.resolve(ctx, tx, `code = ? AND folder = ?`, c.Name(), folder)
}

// ResolveFolder closes every open event of a folder, whatever its code and
// content key, and ends the holds of its acknowledged ones, because the
// folder itself is gone; in a transaction of its own; see ResolveFolderTx.
func (s *Store) ResolveFolder(ctx context.Context, folder string) (n int, err error) {
	err = s.inTx(ctx, func(tx *store.Tx) error { n, err = s.ResolveFolderTx(ctx, tx, folder); return err })
	return n, err
}

// ResolveFolderTx is ResolveFolder in the caller's transaction. The host's
// own events, which have no folder, are never closed this way.
func (s *Store) ResolveFolderTx(ctx context.Context, tx *store.Tx, folder string) (int, error) {
	if folder == "" {
		return 0, errors.New("closing a folder's events: no folder given")
	}
	return s.resolve(ctx, tx, `folder = ?`, folder)
}

func (s *Store) resolve(ctx context.Context, tx *store.Tx, where string, args ...any) (int, error) {
	host, _ := s.current()
	if host == "" {
		return 0, errors.New("closing events: the store has no host name")
	}
	now := s.clk.Now()
	closed, err := query(ctx, tx, `WHERE (state = 'open' OR held = 1) AND host = ? AND `+where,
		append([]any{host}, args...)...)
	if err != nil {
		return 0, err
	}
	for i, ev := range closed {
		if ev.Held {
			// An acknowledged event stays acknowledged; only its hold ends.
			closed[i].Held = false
			err = endHold(ctx, tx, ev.ID)
		} else {
			closed[i].State = Closed
			err = closeOne(ctx, tx, ev.ID, millis(now))
		}
		if err != nil {
			return 0, err
		}
	}
	tx.AfterCommit(func() {
		for _, ev := range closed {
			s.record("events.resolve", ev)
		}
		if len(closed) > 0 {
			s.changed()
		}
	})
	return len(closed), nil
}

// closeOne stores that the open event id ended at the time at.
func closeOne(ctx context.Context, tx *store.Tx, id, at int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE events SET state = ?, ended_at = ? WHERE id = ?`,
		string(Closed), at, id)
	return err
}

// endHold stores that the cause of the acknowledged event id cleared, which is
// its end for an extension.
func endHold(ctx context.Context, tx *store.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE events SET held = 0 WHERE id = ?`, id)
	return err
}

// Ack marks the open event id handled, in a transaction of its own; see
// AckTx.
func (s *Store) Ack(ctx context.Context, id int64, by string) error {
	return s.inTx(ctx, func(tx *store.Tx) error { return s.AckTx(ctx, tx, id, by) })
}

// AckTx marks the open event id handled, in the caller's transaction; by,
// who marked it, is required and recorded. An action event then holds its
// matter until its cause clears (Resolve): occurrences meanwhile open
// nothing. An event that is not open gives ErrNotOpen.
func (s *Store) AckTx(ctx context.Context, tx *store.Tx, id int64, by string) error {
	if by == "" {
		return errors.New("acknowledging an event needs who marks it")
	}
	evs, err := query(ctx, tx, `WHERE id = ? AND state = 'open'`, id)
	if err != nil {
		return err
	}
	if len(evs) == 0 {
		return fmt.Errorf("%w: %d", ErrNotOpen, id)
	}
	ev := evs[0]
	ev.Held = ev.Kind == Action
	if _, err := tx.ExecContext(ctx, `UPDATE events SET state = 'acknowledged', ended_at = ?, marked_by = ?, held = ?
		WHERE id = ?`, millis(s.clk.Now()), by, ev.Held, id); err != nil {
		return err
	}
	ev.State = Acknowledged
	tx.AfterCommit(func() { s.record("events.ack", ev, "by", by) })
	return nil
}

// Open returns the open events, oldest first: what status counts and what
// the start of each new session shows. Record events never open.
func (s *Store) Open(ctx context.Context) ([]Event, error) {
	return s.List(ctx, false)
}

// List returns the open events, or with all every event, closed ones and
// records included, oldest first, in a transaction of its own; see ListTx.
func (s *Store) List(ctx context.Context, all bool) (evs []Event, err error) {
	err = s.inTx(ctx, func(tx *store.Tx) error { evs, err = s.ListTx(ctx, tx, all); return err })
	return evs, err
}

// ListTx lists as List does, in the caller's transaction.
func (s *Store) ListTx(ctx context.Context, tx *store.Tx, all bool) ([]Event, error) {
	where := `WHERE state = 'open'`
	if all {
		where = ``
	}
	evs, err := query(ctx, tx, where)
	s.known(evs)
	return evs, err
}

// known marks the events whose code this program declares and fills their
// short phrase.
func (s *Store) known(evs []Event) {
	for i := range evs {
		c, ok := s.codes[evs[i].Code]
		evs[i].Known = ok
		tmpl := ""
		if ok {
			tmpl = c.Brief()
		}
		evs[i].Brief = BriefOf(tmpl, evs[i].Code, evs[i].Fields)
	}
}

// PruneClosed deletes the closed events past retention, in a transaction of
// its own; see PruneClosedTx.
func (s *Store) PruneClosed(ctx context.Context, retention time.Duration) (n int, err error) {
	err = s.inTx(ctx, func(tx *store.Tx) error { n, err = s.PruneClosedTx(ctx, tx, retention); return err })
	return n, err
}

// PruneClosedTx deletes, in the caller's transaction, the closed events that
// ended longer than retention ago and returns how many; open events are
// never deleted, nor acknowledged ones whose cause has not cleared, which
// keep their matter from opening again. The sweep calls it with the log retention, and not at all
// when that is off.
func (s *Store) PruneClosedTx(ctx context.Context, tx *store.Tx, retention time.Duration) (int, error) {
	if retention <= 0 {
		return 0, fmt.Errorf("event retention %v: must be positive", retention)
	}
	cutoff := millis(s.clk.Now().Add(-retention))
	res, err := tx.ExecContext(ctx, `DELETE FROM events WHERE state != 'open' AND held = 0 AND ended_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n > 0 {
		tx.AfterCommit(func() {
			s.log.Info("events.prune", "Closed events past the retention were deleted.", "count", n)
		})
	}
	return int(n), nil
}

// SetHost records events under name from now on, in a transaction of its
// own; see SetHostTx.
func (s *Store) SetHost(ctx context.Context, name string) error {
	return s.inTx(ctx, func(tx *store.Tx) error { return s.SetHostTx(ctx, tx, name) })
}

// SetHostTx records events under name once the caller's transaction has
// committed, after a rename of the host. The open events, and the
// acknowledged ones whose cause has not cleared, move to it, so a matter
// keeps its one event and its cause clearing still finds it; other closed
// events keep the name they were recorded under. An event whose matter
// already has one under the new name closes, or ends its hold, instead. Events emitted
// later in the same transaction are still recorded under the old name.
func (s *Store) SetHostTx(ctx context.Context, tx *store.Tx, name string) error {
	if name == "" {
		return errors.New("the host name is empty")
	}
	now := millis(s.clk.Now())
	var moved []Event
	evs, err := query(ctx, tx, `WHERE (state = 'open' OR held = 1) AND host != ?`, name)
	if err != nil {
		return fmt.Errorf("moving the open events to host %s: %w", name, err)
	}
	for _, ev := range evs {
		content := ev.Key
		if content == ev.Host { // the matter is the host itself
			content = name
		}
		key := dedupeKey(ev.Code, name, ev.Folder, content)
		var other int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM events WHERE dedupe_key = ? AND (state = 'open' OR held = 1)`,
			key).Scan(&other)
		switch {
		case err == nil && ev.Held:
			err = endHold(ctx, tx, ev.ID)
		case err == nil:
			err = closeOne(ctx, tx, ev.ID, now)
		case errors.Is(err, sql.ErrNoRows):
			_, err = tx.ExecContext(ctx, `UPDATE events SET host = ?, content_key = ?, dedupe_key = ? WHERE id = ?`, name, content, key, ev.ID)
		}
		if err != nil {
			return fmt.Errorf("moving the open events to host %s: %w", name, err)
		}
		moved = append(moved, ev)
	}
	tx.AfterCommit(func() {
		s.mu.Lock()
		s.host = name
		s.mu.Unlock()
		for _, ev := range moved {
			s.record("events.move", ev, "host", name)
		}
		if len(moved) > 0 {
			s.changed()
		}
	})
	return nil
}

const columns = `id, code, kind, host, folder, what, todo, state, content_key, fields, started_at, updated_at,
	ended_at, marked_by, held`

func query(ctx context.Context, tx *store.Tx, where string, args ...any) ([]Event, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+columns+` FROM events `+where+` ORDER BY started_at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var ev Event
		var kind, state, fields string
		var started, updated, ended int64
		var held int
		if err := rows.Scan(&ev.ID, &ev.Code, &kind, &ev.Host, &ev.Folder, &ev.What, &ev.ToDo, &state, &ev.Key,
			&fields, &started, &updated, &ended, &ev.MarkedBy, &held); err != nil {
			return nil, err
		}
		ev.Kind, ev.State, ev.Held = parseKind(kind), State(state), held != 0
		ev.Started, ev.Updated, ev.Ended = fromMillis(started), fromMillis(updated), fromMillis(ended)
		if fields != "" {
			// Details that do not decode are left out; the event is still listed.
			_ = json.Unmarshal([]byte(fields), &ev.Fields)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func parseKind(s string) decl.EventKind {
	for _, k := range []decl.EventKind{Action, Record} {
		if k.String() == s {
			return k
		}
	}
	return 0
}
