// Package handover hands the inbox's messages for extensions to them: to a program that is
// run for each, over the channel of a background service, or to a program that asks for
// them. Which is handed over now is the inbox's plan: in order, one at a time to an
// extension's program and as many as it may have at once over its channel, a few programs at the same time for all
// extensions, again later when the extension says so. The package knows the inbox only
// through the Side the inbox gives it.
package handover

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/logx"
	"nestbox/internal/manifest/ack"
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
func after(p Progress, o extform.Outcome, now time.Time) (Progress, bool) {
	t, over := ack.Tries{Count: p.Tries, Failed: p.Faults}.Item(o.Said(), now)
	return Progress{Tries: t.Count, Faults: t.Failed, Last: now, Next: t.Next, Result: t.Reason}, over
}

// Side is what the inbox gives: its messages for extensions.
type Side interface {
	// Task is an item as it is handed over, with its state; false when there is none.
	Task(tx *store.Tx, id string) (Task, bool, error)
	// Taking is how the extension takes its items now; false while a program is run for
	// each, or nothing can be said of it.
	Taking(name string) (installed.Taking, bool)
	// Carry hands an item over the channel of its extension's background service; false
	// where that does not take it.
	Carry(t Task, done func(extform.Outcome)) bool
	// Fresh reads the extensions anew, and calls then.
	Fresh(then func())
	// HandedOver and GivenUp end an item: read, or failed with the reason. Declined ends
	// one that the extension takes no more, unless it waits for the user, who has not
	// agreed to that yet. One that ended or was handed over to somebody
	// else meanwhile stays as it is.
	HandedOver(tx *store.Tx, t Task) error
	GivenUp(tx *store.Tx, t Task, reason string) error
	Declined(tx *store.Tx, t Task, reason string) (waits bool, err error)
	// Waits tells that the item goes on waiting after a try. The inbox deletes one that
	// is of no use any more.
	Waits(tx *store.Tx, t Task) error
	// Environ is the environment that services inherit; false while it is not
	// known.
	Environ() ([]string, bool)
	// Look plans anew, since an item came further.
	Look()
	// AcknowledgedBy has take get what an extension says by a request of what it was
	// handed; known is false for what is not with it, and the error
	// says that its word could not be kept.
	AcknowledgedBy(take func(name, id string, said ack.Said) (known bool, err error))
}

// Service hands the items over.
type Service struct {
	c    core.Core
	side Side
	run  Runner
	able Check
	// with are the items that the extensions have now.
	with map[plan.Item]given
	// desk has the same items, which wait for their word.
	desk *ack.Desk[extform.Outcome]
	// unrecorded are the items that ended, which could not be recorded.
	unrecorded map[plan.Item]bool
	// soon says that a plan is about to be made.
	soon bool
	// polls are the programs that ask for items, the first one first, and count counts them
	// and what they are given; unplanned says that the last plan could not be made.
	polls     []*poll
	count     int
	unplanned bool
	// rests are the extensions that could not be run for what waits for them, by their
	// names, and at a start every one that something waits for; checking says that a worker
	// looks at them, and check is when it does next.
	rests    map[string]bool
	checking bool
	check    *core.Timer
}

// given is how an item went to its extension.
type given struct {
	way plan.Way
	// at is when, and count the number of that, for an item that was asked for.
	at    time.Time
	count int
}

// New is the service over the inbox's side; it does nothing until Hand.
func New(c core.Core, side Side, run Runner, able Check) *Service {
	s := &Service{c: c, side: side, run: run, able: able, with: map[plan.Item]given{}, desk: ack.NewDesk[extform.Outcome](),
		unrecorded: map[plan.Item]bool{}, rests: map[string]bool{}}
	side.AcknowledgedBy(func(name, id string, said ack.Said) (bool, error) {
		o := extform.OutcomeOf(said)
		known, judged, err := false, false, error(nil)
		if !s.desk.Has(name, id) {
			known, judged, err = s.unheard(name, id, o)
		}
		if !judged {
			known, err = s.desk.Said(name, id, o)
		}
		if known {
			s.lookSoon()
		}
		return known, err
	})
	return s
}

// Begin has what waited when the last warden ended tried at once, once: how its extension
// stands can have changed since, as by another version of nestbox.
func (s *Service) Begin() {
	err := s.c.Tx(func(tx *store.Tx) error {
		waiting, err := s.waiting(tx)
		for _, t := range waiting {
			s.rests[t.Extension] = true
		}
		return err
	})
	if err != nil {
		s.c.Log().WarnErr("inbox.handover", logx.Code(err, "db_read"), "the messages that wait for extensions could not be read; each is tried at its time")
	}
	s.Check()
}

// restLook is how often it is looked whether an extension can be run again, while
// something waits for one that could not.
const restLook = 30 * time.Second

// Check looks which of the extensions that could not be run can be now, and has what waits
// for them tried at once. One that cannot is not tried, and looked at again after a while.
func (s *Service) Check() {
	s.check.Stop()
	s.check = nil
	if _, ok := s.side.Environ(); len(s.rests) == 0 || s.checking || !ok {
		return // with the environment it is called again
	}
	s.checking = true
	s.side.Fresh(func() { // by which way it takes them can have changed too
		s.checking = false
		s.checkNow()
	})
}

func (s *Service) checkNow() {
	env, ok := s.side.Environ()
	if !ok {
		return
	}
	var tasks []Task
	err := s.c.Tx(func(tx *store.Tx) (err error) { tasks, err = s.waiting(tx); return })
	if err != nil {
		s.c.Log().WarnErr("inbox.handover", logx.Code(err, "db_read"), "the messages that wait for extensions could not be read")
		s.checkLater()
		return
	}
	tasks = slices.DeleteFunc(tasks, func(t Task) bool { return !s.rests[t.Extension] })
	for name := range s.rests {
		if !s.has(name) && !slices.ContainsFunc(tasks, func(t Task) bool { return t.Extension == name }) {
			delete(s.rests, name) // nothing waits for it any more
		}
	}
	if len(tasks) == 0 {
		return
	}
	type look struct {
		tasks []Task
		env   []string
		able  Check
	}
	s.checking = true
	core.Go(s.c, "handover.check", 0, look{tasks, env, s.able}, func(_ context.Context, l look) (names []string, err error) {
		for _, t := range l.tasks {
			if l.able(t, l.env) {
				names = append(names, t.Extension)
			}
		}
		return names, nil
	}, func(names []string, err error) {
		s.checking = false
		if err != nil {
			s.c.Log().WarnErr("inbox.handover", logx.Code(err, "check_failed"), "whether the extensions can be run could not be looked at")
		}
		// What ended meanwhile has said itself how the extension stands.
		names = slices.DeleteFunc(names, func(name string) bool { return !s.rests[name] || s.has(name) })
		if len(names) > 0 {
			if err := s.c.Tx(func(tx *store.Tx) error {
				for _, name := range names {
					if err := s.Again(tx, name); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				s.c.Log().WarnErr("inbox.handover", logx.Code(err, "db_write"), "what waits for an extension that can be run again could not be tried at once")
			} else {
				for _, name := range names {
					delete(s.rests, name)
				}
				s.side.Look()
			}
		}
		s.checkLater()
	})
}

func (s *Service) checkLater() {
	if len(s.rests) > 0 && s.check == nil && !s.checking {
		s.check = s.c.At(s.c.Now().Add(restLook), core.Act, "handover.check", s.Check)
	}
}

// waiting is of each extension the first item that waits for its next try.
func (s *Service) waiting(tx *store.Tx) ([]Task, error) {
	ids, err := triedIDs(tx)
	if err != nil {
		return nil, err
	}
	var out []Task
	for _, id := range ids {
		t, ok, err := s.waits(tx, id)
		if err != nil {
			return nil, err
		}
		if ok && !slices.ContainsFunc(out, func(o Task) bool { return o.Extension == t.Extension }) {
			out = append(out, t)
		}
	}
	return out, nil
}

// waits is an item that waits for its extension; false for one that ended.
func (s *Service) waits(tx *store.Tx, id string) (Task, bool, error) {
	t, there, err := s.side.Task(tx, id)
	return t, there && t.State == form.StateUnread, err
}

// has says whether nestbox handed the extension something that it still has.
func (s *Service) has(name string) bool {
	for i, g := range s.with {
		if i.Extension == name && g.way != plan.WhenAsked {
			return true
		}
	}
	return false
}

// With says whether the extension has the item now, by whatever way it was given.
func (s *Service) With(extension, id string) bool {
	_, has := s.with[plan.Item{Extension: extension, Message: id}]
	return has
}

// Settled frees the place of an item that the extension itself has ended by a request, such as
// by claiming it: it says nothing more of that one, and the next can go. One that a program
// is run for ends with its program.
func (s *Service) Settled(extension, id string) {
	i := plan.Item{Extension: extension, Message: id}
	if g, has := s.with[i]; !has || g.way == plan.ByProgram {
		return
	}
	still := false
	if err := s.c.Tx(func(tx *store.Tx) error {
		t, ok, err := s.waits(tx, id)
		still = ok && t.Extension == extension
		return err
	}); err != nil || still {
		return // it keeps its place until the extension's word, or until its time is over
	}
	delete(s.with, i)
	s.desk.Drop(extension, id)
}

// Hand hands the items over, by the messages' ids, and gives those of asked, by their
// extensions, to the programs that ask for them; asked is nil where no plan could be
// made. Without the environment of a service no program is run: what is for one is due
// still once there is one.
func (s *Service) Hand(ids []string, asked map[string][]string) {
	s.serve(asked)
	env, known := s.side.Environ()
	if len(ids) == 0 {
		return
	}
	var tasks []Task
	err := s.c.Tx(func(tx *store.Tx) error {
		for _, id := range ids {
			t, ok, err := s.waits(tx, id)
			if err != nil {
				return err
			}
			if g, has := s.with[t.at()]; ok && (!has || g.way == plan.WhenAsked) {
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
		if x, _ := s.side.Taking(t.Extension); x.Channel {
			s.carry(t, x)
		} else if known {
			s.start(t, env)
		}
	}
}

type job struct {
	task Task
	env  []string
}

// start hands an item over by running the extension's program for it. What the extension
// says of it by a request counts at once; the next one goes once the program has ended.
func (s *Service) start(t Task, env []string) {
	s.give(t, given{way: plan.ByProgram})
	run := s.run
	core.Go(s.c, "handover", 0, job{t, env},
		func(ctx context.Context, j job) (extform.Outcome, error) { return run(ctx, j.task, j.env), nil },
		func(o extform.Outcome, err error) {
			if err != nil {
				o = extform.Outcome{End: extform.Fault, Reason: err.Error()}
			}
			s.desk.End(t.Extension, t.ID, o)
			s.over(t, s.side.Look)
		})
}

// give notes that the extension has the item, and waits for its word.
func (s *Service) give(t Task, how given) {
	s.with[t.at()] = how
	s.desk.Give(t.Extension, t.ID, func(o extform.Outcome) error { return s.finish(t, o) })
}

// over goes on with what follows an item once the extension has it no more.
func (s *Service) over(t Task, look func()) {
	next := func() {
		delete(s.with, t.at())
		look()
	}
	if s.unrecorded[t.at()] { // without its record the item would be tried again at once
		delete(s.unrecorded, t.at())
		s.c.At(s.c.Now().Add(ack.Wait(1)), core.Act, "handover.unrecorded", next)
		return
	}
	next()
}

// lookSoon has a plan made after the current message: many items can come further at once.
func (s *Service) lookSoon() {
	if s.soon {
		return
	}
	s.soon = true
	s.c.At(s.c.Now(), core.Act, "handover.look", func() {
		s.soon = false
		s.side.Look()
	})
}

// finish takes the end of a try.
func (s *Service) finish(t Task, o extform.Outcome) error {
	if delete(s.rests, t.Extension); o.Unready {
		s.rests[t.Extension] = true
		s.checkLater()
	}
	now := s.c.Now()
	failed := false
	err := s.c.Tx(func(tx *store.Tx) error {
		switch o.End {
		case extform.Done:
			return s.side.HandedOver(tx, t)
		case extform.Refused:
			waits, err := s.side.Declined(tx, t, o.Reason)
			if !waits {
				return err
			}
			o = extform.Outcome{End: extform.Later, Reason: changedByHand}
		}
		if is, there, err := s.waits(tx, t.ID); err != nil || !there || !t.same(is) {
			return err // it ended, or is somebody else's by now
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
		if err := saveProgress(tx, t.ID, extform.Address(t.Extension), p); err != nil {
			return err
		}
		return s.side.Waits(tx, t)
	})
	log := s.c.Log()
	delete(s.unrecorded, t.at())
	switch {
	case err != nil:
		log.WarnErr("inbox.handover", logx.Code(err, "db_write"), "the end of a handover could not be recorded", "id", t.ID)
		s.unrecorded[t.at()] = true
	case o.End == extform.Done:
		log.Info("inbox.handover", "a message was handed to its extension", "id", t.ID, "extension", t.Extension)
	default:
		log.Info("inbox.handover", "a message was not handed to its extension", "id", t.ID, "extension", t.Extension,
			"reason", o.Reason, "given_up", failed || o.End == extform.Refused)
	}
	return err
}

// changedByHand is why an item waits that an entry took which the user agreed to and which
// the manifest has no more.
const changedByHand = "its manifest has no entry for this any more, and that was not taken up yet"

// same says whether the item is still for whom it was handed over.
func (t Task) same(is Task) bool {
	return is.Extension == t.Extension && is.Item.To == t.Item.To
}

// Opened has what waits for the extension tried at once: the channel of its background
// service is open.
func (s *Service) Opened(name string) {
	if err := s.c.Tx(func(tx *store.Tx) error { return s.Again(tx, name) }); err != nil {
		s.c.Log().WarnErr("inbox.handover", logx.Code(err, "db_write"), "what waits for an extension whose channel is open could not be tried at once", "extension", name)
	}
	s.side.Look()
}

// Again has what waits for the extension tried at once, however long its
// wait was to be.
func (s *Service) Again(tx *store.Tx, name string) error {
	_, err := tx.Exec(`UPDATE inbox_progress SET next_at = 0 WHERE kind = ? AND receiver = ?`, kindItem, extform.Address(name))
	return err
}

// markedUnread is why an item waits that its extension had and gives back.
const markedUnread = "the extension marked it as unread"

// Later has an item that its extension had, and marked unread, handed over again after the
// next of the waits, as where it had acknowledged later: a program that does so each time goes
// round no faster.
func Later(tx *store.Tx, id, extension string, now time.Time) error {
	all, err := readProgress(tx)
	if err != nil {
		return err
	}
	if err := Forget(tx, id); err != nil {
		return err
	}
	was := all[id]
	was.Faults = 0 // it is given anew, and may fail once more before that ends it
	p, _ := after(was, extform.Outcome{End: extform.Later, Reason: markedUnread}, now)
	return saveProgress(tx, id, extform.Address(extension), p)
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

// triedIDs are the items that were tried and not taken, the oldest first.
func triedIDs(tx *store.Tx) (ids []string, err error) {
	rows, err := tx.Query(`SELECT p.msg_id FROM inbox_progress p JOIN inbox_messages m ON m.id = p.msg_id WHERE p.kind = ? AND p.next_at > 0
		ORDER BY m.created_at, m.rowid`, kindItem)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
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
