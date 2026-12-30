package extensions

import (
	"context"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/installed"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/programs"
	"nestbox/internal/extform"
)

// health runs the health checks of the extensions: when somebody looks at them, or at the
// interval that the user chose. One check of an extension runs at a time, whoever asks.
type health struct {
	c     core.Core
	book  *book
	runs  map[string]*check
	timer map[string]*core.Timer // the next check by the interval
	// tried is when a check was begun that gave no answer, since it could not run.
	tried map[string]time.Time
}

// lookWait is how long a look waits for the checks that it had begun, or that run: one that
// takes longer goes on, and the next look has its answer.
//
//nestbox:fixed health_look_wait
const lookWait = 5 * time.Second

// check is a health check that runs.
type check struct {
	revision int64 // of the row that it was started for
	stop     context.CancelFunc
	then     []func() // who waits for its answer
}

func newHealth(c core.Core, b *book) *health {
	h := &health{c: c, book: b, runs: map[string]*check{}, timer: map[string]*core.Timer{}, tried: map[string]time.Time{}}
	c.On(core.OnNotify(installed.NotifyChanged, core.Act, func(v any) {
		name, _ := v.(string)
		delete(h.tried, name)
		h.plan(name)
	}))
	all := func() {
		for _, x := range b.list {
			h.plan(x.Name)
		}
	}
	c.On(core.OnFact(facts.FactEnviron, core.Act, func(ch facts.Change) {
		if ch.Old == nil {
			all() // the first environment to run a program in
		}
	}))
	all()
	return h
}

// checks says whether the check of the extension name runs.
func (h *health) checks(name string) bool { return h.runs[name] != nil }

// last is what the check of the extension name said last; nil for nothing.
func (h *health) last(name string) *extform.Health {
	if r, _ := h.book.row(name); r.Says.Run == 0 && r.Says.Revision == r.Revision {
		return r.Says.Health
	}
	return nil
}

// age is how long ago that was; a time to come, as after the clock was put back, is long ago.
func (h *health) age(at time.Time) time.Duration {
	d := clock.Calendar(h.c.Now()).Sub(at)
	if d < 0 {
		return 1<<63 - 1
	}
	return d
}

// look calls then once the checks that run when the extension name, or every one for "",
// is looked at have ended; at the latest after lookWait:
// then what was said before is shown, with its time.
func (h *health) look(name string, then func()) {
	waits := 1
	var late *core.Timer
	one := func() {
		if waits--; waits == 0 {
			late.Stop()
			then()
		}
	}
	for _, x := range h.book.list {
		if name != "" && x.Name != name || !programs.HasCheck(x) || x.Record.HealthEvery != 0 {
			continue
		}
		if last := h.last(x.Name); last == nil || h.age(last.At) >= extform.HealthRecheck {
			h.start(x)
		}
		if r := h.runs[x.Name]; r != nil {
			waits++
			r.then = append(r.then, one)
		}
	}
	if waits > 1 {
		late = h.c.At(h.c.Now().Add(lookWait), core.Act, "extensions.health_look", func() { waits = 1; one() })
	}
	one()
}

// Looked has the checks run that run when somebody looks, and then calls then.
func (b *book) Looked(then func()) {
	if b.health == nil {
		then()
		return
	}
	b.health.look("", then)
}

// plan has the check of the extension name run at its interval, counted from its last answer.
// One that could not run is tried again after as long as a look waits between two: its
// author may have corrected the manifest, and tells nobody.
func (h *health) plan(name string) {
	h.timer[name].Stop()
	delete(h.timer, name)
	x := h.book.of(name)
	if x == nil || x.Record.HealthEvery == 0 || h.runs[name] != nil {
		return // while one runs its end plans the next
	}
	wait := time.Duration(0)
	if last := h.last(name); last != nil {
		wait = max(x.Record.HealthEvery-h.age(last.At), 0)
	}
	if at, ok := h.tried[name]; ok {
		wait = max(wait, extform.HealthRecheck-h.c.Now().Sub(at))
	}
	h.timer[name] = h.c.At(h.c.Now().Add(wait), core.Act, "extensions.health", func() {
		delete(h.timer, name)
		h.book.Fresh(name, func() {
			if x := h.book.of(name); x != nil && programs.HasCheck(x) {
				h.start(x)
			}
			if h.runs[name] == nil && h.timer[name] == nil {
				h.tried[name] = h.c.Now()
				h.plan(name)
			}
		})
	})
}

// start runs the check of x, unless it runs.
func (h *health) start(x *extform.Installed) {
	name := x.Name
	env, known := h.c.Facts().Environ()
	if !known || h.runs[name] != nil {
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	r := &check{revision: x.Revision, stop: stop}
	h.runs[name] = r
	type answer struct {
		said extform.Health
		ok   bool
	}
	core.Go(h.c, "extensions.health", 0, h.book.files, func(work context.Context, f files) (answer, error) {
		defer context.AfterFunc(work, stop)() // the warden ends
		said, ok := f.check(ctx, name, env)
		return answer{said, ok}, nil
	}, func(a answer, err error) {
		stop()
		delete(h.runs, name)
		row, there := h.book.row(name)
		switch {
		case !there:
		case row.Revision != r.revision: // it was changed meanwhile: the answer is of what was
			if x := h.book.of(name); x != nil && programs.HasCheck(x) && len(r.then) > 0 {
				h.start(x)
				if again := h.runs[name]; again != nil {
					again.then = r.then
					return
				}
			}
		case !a.ok || err != nil:
			h.tried[name] = h.c.Now()
		default:
			delete(h.tried, name)
			if err := h.book.keep(name, func(r *extform.Row) { r.Says = extform.Says{Health: &a.said, Revision: r.Revision} }); err != nil {
				h.c.Log().WarnErr("extensions.health", err, "what the health check of an extension said could not be kept", "extension", name)
			}
		}
		h.plan(name)
		for _, then := range r.then {
			then()
		}
	})
}

// stop ends the check of the extension name.
func (h *health) stop(name string) {
	if r := h.runs[name]; r != nil {
		r.stop()
	}
}

// check runs the health check of the extension name as its files are now.
func (f files) check(ctx context.Context, name string, env []string) (extform.Health, bool) {
	row, there := f.row(name)
	mine := &run{what: "its health check"}
	if !there || !f.use.begin(name, mine) {
		return extform.Health{}, false
	}
	defer f.use.end(name, func(r *run) bool { return r == mine })
	return programs.Check(ctx, f.lay, disk.Look(f.lay, f.host(env), name, row), f.clk, env)
}
