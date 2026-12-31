// Package fetching runs, at set times, the programs of the extensions that look for messages
// somewhere outside, and has what they found written into the inbox.
//
// How far the runs of an extension are stands in its row. A run is noted there before its
// program starts and once more when each message was written, or refused for good: only then
// the next one looks from its start on. Whatever ends nestbox in between, the next run finds
// the same again, and the inbox knows each message by the id that the extension gave it.
package fetching

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/installed"
	"nestbox/internal/extensions/programs"
	"nestbox/internal/extform"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/schedule"
)

const (
	// looksMax is how many of the programs run at the same time, as for the items of all
	// extensions together: an interval begins at the same moment for all of them.
	looksMax = 4
	// again is how long after a run that could not take place it is tried again; a change of
	// the extension has it tried at once.
	again = 5 * time.Minute
	// atOnce is how many messages are written in one go: the loop has others to answer, and
	// one can take 20 milliseconds where the inbox is full.
	atOnce = 3
	// clockSlack is how far a time may lie ahead before the clock counts as having been
	// wrong.
	clockSlack = time.Minute
)

// Side is what the module of the extensions gives.
type Side interface {
	// Names are the installed extensions. Of is one as it was read last, nil for none, and
	// Row what is kept of it.
	Names() []string
	Of(name string) *extform.Installed
	Row(name string) (extform.Row, bool)
	// Keep writes the row as change makes it.
	Keep(name string, change func(*extform.Row)) error
	// Written says whether a run that was not taken had the message with this id of the
	// extension's own written. NoteWritten notes it of some, and ForgetWritten of all no more.
	Written(name, id string) (bool, error)
	NoteWritten(name string, ids []string) error
	ForgetWritten(name string) error
	// Fresh reads the extension again and then calls then.
	Fresh(name string, then func())
	// Runnable says whether programs of the extension may run now: not while it is changed.
	Runnable(name string) bool
	// Messages are the inbox; nil without one.
	Messages() installed.Messages
	// Looker is what runs the program of the extension name, in a worker.
	Looker() Looker
}

// Looker runs the program of the extension name that looks for messages.
type Looker func(ctx context.Context, name string, environ []string, since time.Time, log *logx.Logger) programs.Looked

// Service has the programs run.
type Service struct {
	c     core.Core
	side  Side
	runs  map[string]*run
	timer map[string]*core.Timer // the next look at an extension
	// looked is, of each extension, when its last run that was taken began.
	looked map[string]looked
	// busy are the programs that run now, and held the extensions that wait for one to end.
	busy int
	held map[string]bool
}

// looked is a time as the clock that counts while the host is awake has it too, and what was
// kept for it.
type looked struct{ at, since time.Time }

// run is one run, until each message that it found was dealt with.
type run struct {
	start, due time.Time // when it began, and the occurrence that it is of
	before     time.Time // the one done before
	began      time.Time // start, with the reading of the clock that nobody sets
	stop       context.CancelFunc
	// writes says that the program has ended and what it found is being written. dropped
	// says that nobody wants it any more: the extension was removed, or the runs turned off.
	writes, dropped bool
	// changed says that something changed meanwhile that the plan rests on.
	changed bool
	left    []programs.Found
	timer   *core.Timer
	refused string // the first message that was refused for good
	more    int    // how many more were
}

// New is the service over the module's side. A run that the last warden had begun was not
// taken.
func New(c core.Core, side Side) *Service {
	s := &Service{c: c, side: side, runs: map[string]*run{}, timer: map[string]*core.Timer{}, looked: map[string]looked{}, held: map[string]bool{}}
	for _, name := range side.Names() {
		if r, _ := side.Row(name); !r.Fetched.Began.IsZero() {
			s.keep(name, func(f *extform.Fetched) {
				f.Began, f.Reason, f.Refused = time.Time{}, "nestbox ended before it was done", ""
			})
		}
	}
	c.On(core.OnNotify(installed.NotifyChanged, core.Act, func(v any) {
		if name, _ := v.(string); name != "" {
			s.plan(name)
		}
	}))
	c.On(core.OnFact(facts.FactEnviron, core.Act, func(ch facts.Change) {
		if ch.Old == nil {
			s.all() // the first environment to run a program in
		}
	}))
	// Once every module has started: the messages are the inbox's.
	c.At(c.Now(), core.Act, "extensions.fetch", s.all)
	return s
}

func (s *Service) all() {
	for _, name := range s.side.Names() {
		s.plan(name)
	}
}

// now is the time by the calendar, which the runs go by.
func (s *Service) now() time.Time { return clock.Calendar(s.c.Now()) }

// keep changes how far the runs of an extension are; false where that could not be written.
func (s *Service) keep(name string, change func(*extform.Fetched)) bool {
	err := s.side.Keep(name, func(r *extform.Row) { change(&r.Fetched) })
	if err != nil {
		s.c.Log().WarnErr("extensions.fetch", err, "how far an extension is with looking for messages could not be kept", "extension", name)
	}
	return err == nil
}

// chosen is what the user chose; false while the extension looks for no messages.
func chosen(x *extform.Installed) (manifest.FetchChoice, bool) {
	if x == nil || x.Record.Fetch == nil || !x.Record.Fetch.On {
		return manifest.FetchChoice{}, false
	}
	return *x.Record.Fetch, true
}

// at is the schedule of the extension's runs.
func at(x *extform.Installed, c manifest.FetchChoice) schedule.Schedule {
	if x.Manifest != nil && x.Manifest.Fetch != nil {
		return x.Manifest.Fetch.At(c.Every)
	}
	return manifest.Fetch{}.At(c.Every)
}

// past is when t was by the clock as it is set now: earlier than t says where the clock was put
// back since.
func (s *Service) past(t time.Time) time.Time {
	now := s.c.Now()
	then := clock.Calendar(now).Add(-now.Sub(t))
	if at := clock.Calendar(t); then.After(at) { // the host slept, or the clock was put forward
		then = at
	}
	return then.Truncate(time.Second)
}

// righted is f once the clock ran ahead and was put right: what came since then would never
// be looked for. It begins a while back; what comes twice is known by its id.
func righted(f extform.Fetched, now time.Time) extform.Fetched {
	ahead := now.Add(clockSlack)
	if f.Due.After(ahead) {
		f.Due = now
	}
	if f.Since.After(ahead) {
		f.Since = now.Add(-manifest.ReportFirstSpan).Truncate(time.Second)
	}
	if f.Taken.After(ahead) {
		f.Taken = time.Time{}
	}
	return f
}

// plan begins the run of the extension name that is due, or looks again when the next one is.
// It is called whenever something changed that this rests on.
func (s *Service) plan(name string) {
	s.timer[name].Stop()
	delete(s.timer, name)
	delete(s.held, name)
	x := s.side.Of(name)
	row, there := s.side.Row(name)
	if x != nil && x.Unread {
		return // nothing is known of it now
	}
	c, on := chosen(x)
	if !there || !on {
		s.drop(name)
		if there && row.Fetched.Every != "" {
			s.keep(name, func(f *extform.Fetched) { f.Every, f.Due = "", time.Time{} })
		}
		return
	}
	now := s.now()
	f := row.Fetched
	if l, ok := s.looked[name]; ok && f.Since.Equal(l.since) {
		f.Since = s.past(l.at)
		s.looked[name] = looked{l.at, f.Since}
	}
	f = righted(f, now)
	if every := c.EveryText(); f.Every != every {
		if f.Every = every; !f.Due.IsZero() { // it counts from now on
			f.Due = now
		}
	}
	if f != row.Fetched && !s.keep(name, func(to *extform.Fetched) { *to = f }) {
		s.lookAt(name, now.Add(again))
		return
	}
	if r := s.runs[name]; r != nil {
		r.changed = true
		return // its end plans the next
	}
	if f.Due.IsZero() { // none since they were turned on: the first comes at once
		s.begin(name, x, f, now, now)
		return
	}
	due, next := at(x, c).Due(time.Time{}, f.Due, now, time.Local)
	if !due.IsZero() {
		s.begin(name, x, f, due, now)
		return
	}
	s.lookAt(name, next)
}

// lookAt looks again at the time given, the extension read anew: one whose manifest was
// changed by hand is seen.
func (s *Service) lookAt(name string, t time.Time) {
	s.timer[name] = s.c.At(t, core.Act, "extensions.fetch", func() {
		delete(s.timer, name)
		s.side.Fresh(name, func() { s.plan(name) })
	})
}

// begin runs the program of the extension x for the occurrence due, unless it cannot be run
// now: then the occurrence stays due.
func (s *Service) begin(name string, x *extform.Installed, f extform.Fetched, due, now time.Time) {
	env, known := s.c.Facts().Environ()
	switch {
	case !known || s.side.Messages() == nil:
		return // with the environment it is planned again
	case s.busy >= looksMax:
		s.held[name] = true
		return
	case !s.side.Runnable(name) || x.Problem != "" || x.Manifest == nil || x.Manifest.Fetch == nil:
		s.lookAt(name, now.Add(again))
		return
	}
	r := &run{start: now, due: due, before: f.Due, began: s.c.Now()}
	if !s.keep(name, func(f *extform.Fetched) { f.Due, f.Began = due, now }) {
		s.lookAt(name, now.Add(again))
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	r.stop = stop
	s.runs[name] = r
	s.busy++
	type job struct {
		look  Looker
		name  string
		env   []string
		since time.Time
		log   *logx.Logger
	}
	core.Go(s.c, "extensions.fetch", 0, job{s.side.Looker(), name, env, f.Since, s.c.Log()}, func(work context.Context, j job) (programs.Looked, error) {
		defer context.AfterFunc(work, stop)() // the warden ends
		return j.look(ctx, j.name, j.env, j.since, j.log), nil
	}, func(l programs.Looked, err error) {
		stop()
		s.busy--
		if err != nil {
			l = programs.Looked{Reason: err.Error()}
		}
		s.ended(name, r, l)
		for _, waits := range slices.Sorted(maps.Keys(s.held)) {
			s.plan(waits)
		}
	})
}

// ended goes on once the program of a run has ended.
func (s *Service) ended(name string, r *run, l programs.Looked) {
	switch {
	case r.dropped:
		s.over(name, r, nil)
	case l.Unready || l.Stopped: // it counts as none
		s.c.Log().Info("extensions.fetch", "a run that looks for messages did not take place", "extension", name, "stopped", l.Stopped)
		s.settle(name, r, func(f *extform.Fetched) {
			if f.Due.Equal(r.due) {
				f.Due = r.before
			}
		})
		if r.changed {
			s.plan(name)
			return
		}
		s.lookAt(name, s.now().Add(again))
	case l.Reason != "":
		s.failed(name, r, l.Reason)
	default:
		r.writes, r.left, r.refused, r.more = true, l.Found, l.Refused, l.More
		s.write(name, r)
	}
}

// write has what was found written, as many as the rate of the extension's messages allows now.
func (s *Service) write(name string, r *run) {
	x := s.side.Of(name)
	if x == nil { // it was removed, and that is about to be told
		s.over(name, r, nil)
		return
	}
	var done []string // written, or there before
	for n := 0; len(r.left) > 0; n++ {
		if n == atOnce {
			s.note(name, done)
			r.timer = s.c.At(s.c.Now(), core.Act, "extensions.fetched", func() { s.write(name, r) })
			return
		}
		one := r.left[0]
		// The inbox forgets a message that it clears, as when it is full.
		if had, err := s.side.Written(name, one.Own); err == nil && had {
			r.left = r.left[1:]
			continue
		}
		a, next := s.side.Messages().Found(x, one.Envelope)
		switch {
		case !next.IsZero():
			s.note(name, done)
			r.timer = s.c.At(next, core.Act, "extensions.fetched", func() { s.write(name, r) })
			return
		case a.Error == nil:
			done = append(done, one.Own)
		case a.Error.Retry:
			why := a.Error.Message
			if a.Error.Code == envelope.Full {
				why = "the inbox is full (inbox.capacity)"
			}
			s.note(name, done)
			s.failed(name, r, "not all that it found was written: "+why)
			return
		case r.refused == "":
			r.refused = programs.Refusal(one.Own, a.Error.Message)
		default:
			r.more++
		}
		r.left = r.left[1:]
	}
	refused := r.refused
	if r.more > 0 {
		refused += fmt.Sprintf(" (and %d more)", r.more)
	}
	now, since := s.now(), r.start.Truncate(time.Second)
	s.looked[name] = looked{r.began, since}
	s.c.Log().Info("extensions.fetch", "what an extension found was written", "extension", name, "refused", refused != "")
	s.over(name, r, func(f *extform.Fetched) {
		f.Since, f.Taken, f.Reason, f.Refused = since, now, "", refused
	})
	if err := s.side.ForgetWritten(name); err != nil { // kept for longer they do no harm
		s.c.Log().WarnErr("extensions.fetch", err, "which messages of an extension were written could not be forgotten", "extension", name)
	}
}

// note keeps which messages of a run that is not taken yet are written: the next one finds them
// again.
func (s *Service) note(name string, ids []string) {
	if len(ids) == 0 {
		return
	}
	if err := s.side.NoteWritten(name, ids); err != nil {
		s.c.Log().WarnErr("extensions.fetch", err, "which messages of an extension were written could not be kept", "extension", name)
	}
}

// failed ends a run that was not taken: the next one is that of the next occurrence, and
// looks for the same.
func (s *Service) failed(name string, r *run, why string) {
	s.c.Log().Info("extensions.fetch", "a run that looks for messages was not taken", "extension", name, "reason", why)
	s.over(name, r, func(f *extform.Fetched) { f.Reason, f.Refused = why, "" })
}

// over ends a run, how far the runs are being as change makes it, nil for as before, and
// plans the next.
func (s *Service) over(name string, r *run, change func(*extform.Fetched)) {
	s.settle(name, r, change)
	s.plan(name)
}

// settle forgets a run and keeps in one write what became of it. Where the extension was
// removed meanwhile, or added anew, the row is none of its.
func (s *Service) settle(name string, r *run, change func(*extform.Fetched)) {
	r.timer.Stop()
	delete(s.runs, name)
	if row, there := s.side.Row(name); !there || !row.Fetched.Began.Equal(r.start) {
		return
	}
	s.keep(name, func(f *extform.Fetched) {
		if f.Began = (time.Time{}); change != nil {
			change(f)
		}
	})
}

// drop ends the run of the extension name, which nobody wants any more.
func (s *Service) drop(name string) {
	r := s.runs[name]
	if r == nil || r.dropped {
		return
	}
	r.dropped = true
	if r.writes {
		s.over(name, r, nil)
		return
	}
	r.stop()
}

// Stop ends the program of the extension name, which is about to be changed; the run takes
// place once that is through. What was found already goes on being written.
func (s *Service) Stop(name string) {
	if r := s.runs[name]; r != nil && !r.writes {
		r.stop()
	}
}

// Note is how far the runs of the extension x are.
func (s *Service) Note(x *extform.Installed) extform.FetchNote {
	row, there := s.side.Row(x.Name)
	c, on := chosen(x)
	if !there || !on {
		return extform.FetchNote{}
	}
	f := row.Fetched
	n := extform.FetchNote{Reason: f.Reason, Refused: f.Refused}
	if !f.Taken.IsZero() {
		n.TakenAt = &f.Taken
	}
	if !f.Due.IsZero() {
		_, next := at(x, c).Due(time.Time{}, f.Due, f.Due, time.Local)
		next = next.UTC()
		n.NextAt = &next
	}
	return n
}
