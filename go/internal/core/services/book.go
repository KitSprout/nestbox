package services

import (
	"database/sql"
	"slices"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// Book holds the record of every service. The warden's loop alone uses it.
type Book struct {
	o       Options
	records map[ipc.Service]Record
	// keeper is the keeper that speaks now; "" when it cannot be told apart.
	keeper string
	// opening: the keeper has said its hello and answered nothing yet, so what it says
	// of the services began before this warden listened. Until it has said what happened
	// while none did (waiting), their states wait in early.
	opening, waiting bool
	early            []ipc.ServiceProc
	began            map[ipc.Service]time.Time // the runs under way, by the warden's clock
	steady           map[ipc.Service]func()    // stops the timer of the run under way
	// gone are the runs of the services that were taken off the list while they ran:
	// one of the same name added again does not take their end for its own.
	gone map[ipc.Service]int
}

// Options are what a Book is given by the core.
type Options struct {
	Now func() time.Time
	// At runs f at t, unless stop is called before.
	At func(t time.Time, f func()) (stop func())
	// Write runs fn in a transaction and then, once it is committed, after.
	Write func(of ipc.Service, fn func(*store.Tx) error, after func())
	// Listed reports whether the service is one of those there are to be.
	Listed func(ipc.Service) bool
	// Ended is told of each run that ended without nestbox asking, once it is in the
	// record.
	Ended func(End)
}

// NewBook is a book with no record yet.
func NewBook(o Options) *Book {
	return &Book{o: o, records: map[ipc.Service]Record{}, began: map[ipc.Service]time.Time{}, steady: map[ipc.Service]func(){},
		gone: map[ipc.Service]int{}}
}

// Load reads the records.
func (b *Book) Load(tx *store.Tx) error {
	rows, err := tx.Query(`SELECT service_kind, service_name, started_at, ended_at, exit_code, signal, asked, restarts, short_ends,
		on_purpose, pid, keeper, keeper_restarts, next_start FROM services`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r Record
		var started, ended int64
		var code sql.NullInt64
		if err := rows.Scan(&r.Service.Kind, &r.Service.Name, &started, &ended, &code, &r.Signal, &r.Asked, &r.Restarts, &r.ShortEnds,
			&r.onPurpose, &r.pid, &r.keeper, &r.total, &r.next); err != nil {
			return err
		}
		r.Started, r.Ended = fromMilli(started), fromMilli(ended)
		if code.Valid {
			c := int(code.Int64)
			r.ExitCode = &c
		}
		b.records[r.Service] = r
	}
	return rows.Err()
}

// Of is the record of a service; false while nothing is known of its runs.
func (b *Book) Of(of ipc.Service) (Record, bool) {
	r, ok := b.records[of]
	return r, ok
}

// Hello says that the keeper named by keeper has said its hello, with the states of
// its services. What happened while no warden listened comes only after the warden's
// own hello. It is older than these states, or newer: to a warden on trial the keeper
// tells nothing between the two.
func (b *Book) Hello(keeper string, states []ipc.ServiceProc) {
	b.keeper, b.opening, b.waiting, b.early = keeper, true, true, states
}

// Away takes what the keeper noted while no warden listened, oldest first.
func (b *Book) Away(records []ipc.Record) {
	for _, rec := range records {
		if rec.Kind != ipc.RecordServiceExited || rec.Proc == nil {
			continue
		}
		end := *rec.Proc
		keeper := b.keeper
		if rec.Earlier {
			keeper = "" // its count goes on from what the record has
		} else {
			b.early = slices.DeleteFunc(slices.Clone(b.early), func(p ipc.ServiceProc) bool {
				return p.Service == end.Service && (p.Since.Before(end.Since) || p.Since.Equal(end.Since) && p.State != ipc.StateRunning)
			})
		}
		if end.PID != 0 {
			run := end
			run.State, run.ExitCode, run.Signal, run.Asked, run.Since = ipc.StateRunning, nil, "", false, end.Start
			b.take(run, keeper)
		}
		end.PID = 0
		b.take(end, keeper)
	}
	b.takeEarly()
}

// Settled says that the keeper has answered a message of this warden, so that nothing
// of before is to come.
func (b *Book) Settled() {
	b.takeEarly()
	b.opening = false
}

func (b *Book) takeEarly() {
	early := b.early
	b.early, b.waiting = nil, false
	for _, p := range early {
		b.take(p, b.keeper)
	}
}

// Hear takes a state of a service from the keeper.
func (b *Book) Hear(p ipc.ServiceProc) {
	if b.waiting {
		b.early = append(b.early, p)
		return
	}
	b.take(p, b.keeper)
}

// HearBeside takes a state of a service that the keeper does not hold, so that where the
// keeper's hello stands says nothing of it, and no other keeper ends its run. before: its
// holder had it so already as this warden began to listen.
func (b *Book) HearBeside(p ipc.ServiceProc, before bool) {
	opening := b.opening
	b.opening = before
	b.take(p, "")
	b.opening = opening
}

func (b *Book) take(p ipc.ServiceProc, keeper string) {
	of := p.Service
	if pid := b.gone[of]; pid != 0 {
		if p.State == ipc.StateStarting || p.State == ipc.StateRunning && p.PID == pid {
			return
		}
		delete(b.gone, of)
		if p.State != ipc.StateRunning {
			return
		}
	}
	was, known := b.records[of]
	r := was
	now := b.o.Now()
	at := report{ServiceProc: p, keeper: keeper, now: clock.Calendar(now), ran: -1, first: !known, taken: b.opening}
	if !known {
		// A service that has not run has no record, and neither has one that is on
		// its way out.
		if !b.o.Listed(of) || p.State != ipc.StateRunning && !at.refused() && !(b.opening && at.ends()) {
			return
		}
		r.Service = of
	}
	if began, ok := b.began[of]; ok {
		at.ran = now.Sub(began)
	}
	if b.opening && !p.Since.IsZero() && !was.Started.IsZero() {
		at.ran = p.Since.Sub(was.Started) // it ended while nobody looked
	}
	r.hear(at)
	if r.pid != was.pid || r.pid != 0 && b.began[of].IsZero() {
		b.run(r, now, at.now)
	}
	b.save(was, r)
	if end, ok := was.unasked(at); ok {
		b.o.Ended(end)
	}
}

// run follows the run under way of r: once it is no short one, those before it in a
// row no longer count.
func (b *Book) run(r Record, now, today time.Time) {
	of := r.Service
	if stop := b.steady[of]; stop != nil {
		stop()
	}
	delete(b.steady, of)
	delete(b.began, of)
	if r.pid == 0 {
		return
	}
	began := now
	if b.opening {
		began = now.Add(-max(today.Sub(r.Started), 0))
	}
	b.began[of] = began
	if r.ShortEnds == 0 {
		return
	}
	pid := r.pid
	b.steady[of] = b.o.At(began.Add(Stable), func() {
		delete(b.steady, of)
		if was, ok := b.records[of]; ok && was.pid == pid {
			r := was
			r.ShortEnds = 0
			b.save(was, r)
		}
	})
}

// OnPurpose says that the user has the service start: it was added, set, updated,
// turned on or restarted. The record begins anew with that start.
func (b *Book) OnPurpose(of ipc.Service) {
	if was, ok := b.records[of]; ok {
		r := was
		r.purpose()
		b.save(was, r)
	}
}

// Keep drops the records of the services that are not in list.
func (b *Book) Keep(list []ipc.Service) {
	for of, r := range b.records {
		if slices.Contains(list, of) {
			continue
		}
		b.o.Write(of, func(tx *store.Tx) error {
			_, err := tx.Exec(`DELETE FROM services WHERE service_kind = ? AND service_name = ?`, of.Kind, of.Name)
			return err
		}, func() {
			delete(b.records, of)
			b.run(Record{Service: of}, time.Time{}, time.Time{})
			if r.pid != 0 {
				b.gone[of] = r.pid
			}
		})
	}
}

func (b *Book) save(was, r Record) {
	if r.same(was) {
		return
	}
	of := r.Service
	b.o.Write(of, func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT OR REPLACE INTO services (service_kind, service_name, started_at, ended_at, exit_code, signal, asked, restarts,
			short_ends, on_purpose, pid, keeper, keeper_restarts, next_start) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			of.Kind, of.Name, toMilli(r.Started), toMilli(r.Ended), r.ExitCode, r.Signal, r.Asked, r.Restarts,
			r.ShortEnds, r.onPurpose, r.pid, r.keeper, r.total, string(r.next))
		return err
	}, func() { b.records[of] = r })
}

// The table holds a time that is not known as 0.
func toMilli(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMilli(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
