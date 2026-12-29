// Package handover hands the inbox's messages for extensions to their
// programs. Which is handed over now is the inbox's plan: one at a time for an
// extension and in order, a few at the same time for all of them, again later when the
// program says so. The package knows the inbox only through the Side the inbox gives it.
package handover

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// Parallel is how many items are handed over at the same time, for all
// extensions together.
//
//nestbox:fixed ext_items_parallel
const Parallel = 4

// kindItem is an item for an extension, among the kinds of row that the
// table inbox_progress keeps.
const kindItem = string(plan.KindItem)

// Progress is how far an item is.
type Progress struct {
	Tries  int // the runs so far, those that could not start included
	Faults int // the runs that failed for good, of which the second ends it
	Last   time.Time
	Next   time.Time // when it is tried again; zero: at once
	Result string    // why the last try did not hand it over
}

// after is the progress of an item whose try ended Later or in a Fault, and
// whether it is given up.
func after(p Progress, o extension.Outcome, now time.Time) (Progress, bool) {
	p.Tries++
	p.Last, p.Result = now, o.Reason
	if o.End == extension.Fault {
		p.Faults++
		p.Next = now.Add(extension.WaitAfter(1))
		return p, p.Faults > 1
	}
	p.Next = now.Add(extension.WaitAfter(p.Tries))
	return p, false
}

// Side is what the inbox gives: its messages for extensions.
type Side interface {
	// Task is an item as it is handed over; false when it has ended.
	Task(tx *store.Tx, id string) (Task, bool, error)
	// HandedOver, GivenUp and Declined end an item: read, or failed with the
	// reason. One that ended or was handed over to somebody
	// else meanwhile stays as it is.
	HandedOver(tx *store.Tx, t Task) error
	GivenUp(tx *store.Tx, t Task, reason string) error
	Declined(tx *store.Tx, t Task, reason string) error
	// Environ is the environment that services inherit; false while it is not
	// known.
	Environ() ([]string, bool)
	// Look plans anew, since an item came further.
	Look()
}

// Service hands the items over.
type Service struct {
	c    core.Core
	side Side
	run  Runner
	// running is the item each extension is being given, by its name.
	running map[string]string
}

// New is the service over the inbox's side; it does nothing until Hand.
func New(c core.Core, side Side, run Runner) *Service {
	return &Service{c: c, side: side, run: run, running: map[string]string{}}
}

// Running is the item that each extension is being given, by its name.
func (s *Service) Running() map[string]string { return s.running }

// Hand hands the items over, by the messages' ids. Without the environment of a service
// nothing is run: they are due still once there is one.
func (s *Service) Hand(ids []string) {
	env, ok := s.side.Environ()
	if len(ids) == 0 || !ok {
		return
	}
	var tasks []Task
	err := s.c.Tx(func(tx *store.Tx) error {
		for _, id := range ids {
			t, ok, err := s.side.Task(tx, id)
			if err != nil {
				return err
			}
			if ok && s.running[t.Extension] == "" {
				tasks = append(tasks, t)
			}
		}
		return nil
	})
	if err != nil {
		s.c.Log().WarnErr("inbox.handover", logx.Code(err, "db_read"), "the messages for extensions could not be read")
		return
	}
	for _, t := range tasks {
		s.start(t, env)
	}
}

type job struct {
	task Task
	env  []string
}

func (s *Service) start(t Task, env []string) {
	s.running[t.Extension] = t.ID
	run := s.run
	core.Go(s.c, "handover", 0, job{t, env},
		func(ctx context.Context, j job) (extension.Outcome, error) { return run(ctx, j.task, j.env), nil },
		func(o extension.Outcome, err error) {
			if err != nil {
				o = extension.Outcome{End: extension.Fault, Reason: err.Error()}
			}
			s.finish(t, o)
		})
}

// finish takes the end of a try.
func (s *Service) finish(t Task, o extension.Outcome) {
	delete(s.running, t.Extension)
	now := s.c.Now()
	failed := false
	err := s.c.Tx(func(tx *store.Tx) error {
		switch o.End {
		case extension.Done:
			return s.side.HandedOver(tx, t)
		case extension.Refused:
			return s.side.Declined(tx, t, o.Reason)
		}
		all, err := readProgress(tx)
		if err != nil {
			return err
		}
		var p Progress
		p, failed = after(all[t.ID], o, now)
		if failed {
			return s.side.GivenUp(tx, t, o.Reason)
		}
		return saveProgress(tx, t.ID, extension.Address(t.Extension), p)
	})
	log := s.c.Log()
	switch {
	case err != nil:
		log.WarnErr("inbox.handover", logx.Code(err, "db_write"), "the end of a handover could not be recorded", "id", t.ID)
		// Without its record the item would be tried again at once.
		s.running[t.Extension] = t.ID
		s.c.At(now.Add(extension.WaitAfter(1)), core.Act, "handover.unrecorded", func() {
			delete(s.running, t.Extension)
			s.side.Look()
		})
		return
	case o.End == extension.Done:
		log.Info("inbox.handover", "a message was handed to its extension", "id", t.ID, "extension", t.Extension)
	default:
		log.Info("inbox.handover", "a message was not handed to its extension", "id", t.ID, "extension", t.Extension,
			"reason", o.Reason, "given_up", failed || o.End == extension.Refused)
	}
	s.side.Look()
}

// Again has what waits for the extension tried at once, however long its
// wait was to be.
func (s *Service) Again(tx *store.Tx, name string) error {
	_, err := tx.Exec(`UPDATE inbox_progress SET next_at = 0 WHERE kind = ? AND receiver = ?`, kindItem, extension.Address(name))
	return err
}

// Forget drops the progress of an item, so it starts anew.
func Forget(tx *store.Tx, id string) error {
	_, err := tx.Exec(`DELETE FROM inbox_progress WHERE msg_id = ?`, id)
	return err
}

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMs(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v)
}

func readProgress(tx *store.Tx) (out map[string]Progress, err error) {
	rows, err := tx.Query(`SELECT msg_id, tries, faults, last_at, next_at, result FROM inbox_progress WHERE kind = ?`, kindItem)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	out = map[string]Progress{}
	for rows.Next() {
		var id string
		var p Progress
		var last, next int64
		if err := rows.Scan(&id, &p.Tries, &p.Faults, &last, &next, &p.Result); err != nil {
			return nil, err
		}
		p.Last, p.Next = fromMs(last), fromMs(next)
		out[id] = p
	}
	return out, rows.Err()
}

// saveProgress keeps an item's progress; one that was deleted meanwhile has
// none.
func saveProgress(tx *store.Tx, id, receiver string, p Progress) error {
	var there int
	switch err := tx.QueryRow(`SELECT 1 FROM inbox_messages WHERE id = ?`, id).Scan(&there); {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	_, err := tx.Exec(`INSERT OR REPLACE INTO inbox_progress (msg_id, receiver, kind, tries, faults, last_at, next_at, result)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, receiver, kindItem, p.Tries, p.Faults, ms(p.Last), ms(p.Next), p.Result)
	return err
}
