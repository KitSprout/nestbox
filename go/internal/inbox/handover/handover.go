package handover

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/extension"
	"nestbox/internal/logx"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/store"
)

// kindItem is an item for an extension, among the kinds of handover the
// table inbox_progress keeps.
const kindItem = "item"

// Side is what the inbox gives: its messages for extensions.
type Side interface {
	// Items are the messages that wait for an extension, oldest first.
	Items(tx *store.Tx) ([]Item, error)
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
}

// Service hands the items over.
type Service struct {
	c    core.Core
	side Side
	run  Runner
	// running is the item each extension is being given, by its name.
	running map[string]string
	timer   *core.Timer
}

// New is the service over the inbox's side; it does nothing until Look.
func New(c core.Core, side Side, run Runner) *Service {
	return &Service{c: c, side: side, run: run, running: map[string]string{}}
}

// Look hands over what is due and sets the time to look again. It is called
// whenever something changed that the plan rests on.
func (s *Service) Look() {
	s.timer.Stop()
	s.timer = nil
	now := s.c.Now()
	var tasks []Task
	var look time.Time
	err := s.c.Tx(func(tx *store.Tx) error {
		items, progress, err := s.waiting(tx)
		if err != nil {
			return err
		}
		var start []Item
		start, look = plan(items, progress, s.running, now)
		for _, it := range start {
			t, ok, err := s.side.Task(tx, it.ID)
			if err != nil {
				return err
			}
			if ok {
				tasks = append(tasks, t)
			}
		}
		return nil
	})
	if err != nil {
		s.c.Log().WarnErr("inbox.handover", logx.Code(err, "db_read"), "the messages for extensions could not be read")
		return
	}
	if len(tasks) > 0 {
		// Without the environment of a service nothing is run; Look is called
		// again once there is one.
		if env, ok := s.side.Environ(); ok {
			for _, t := range tasks {
				s.start(t, env)
			}
		}
	}
	if !look.IsZero() {
		s.timer = s.c.At(look, core.Act, "handover", s.Look)
	}
}

func (s *Service) waiting(tx *store.Tx) ([]Item, map[string]Progress, error) {
	items, err := s.side.Items(tx)
	if err != nil || len(items) == 0 {
		return nil, nil, err
	}
	progress, err := readProgress(tx)
	return items, progress, err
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
		s.timer.Stop()
		s.timer = s.c.At(now.Add(ack.Wait(1)), core.Act, "handover", s.Look)
		return
	case o.End == extension.Done:
		log.Info("inbox.handover", "a message was handed to its extension", "id", t.ID, "extension", t.Extension)
	default:
		log.Info("inbox.handover", "a message was not handed to its extension", "id", t.ID, "extension", t.Extension,
			"reason", o.Reason, "given_up", failed || o.End == extension.Refused)
	}
	s.Look()
}

// Steps says what nestbox does next with each waiting item, by its id.
func (s *Service) Steps(tx *store.Tx) (map[string]extension.Next, error) {
	items, progress, err := s.waiting(tx)
	return steps(items, progress, s.running, s.c.Now()), err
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
