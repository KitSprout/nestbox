// Package reports is the feature module of the report of the host. It makes
// the report from what the other modules keep (reportdoc), at an interval, and
// runs the program of each extension whose user turned the report on with it.
// Where it goes is the extension's own.
//
// What an extension is given is computed from how far the last report it took
// went, so a sleep, a restart or a receiver that is away is made up by the
// next one, and nothing is queued.
package reports

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/installed"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/extform"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// Runner runs the program of the extension name with a report on standard input, which
// form gives for the interface the extension is written for. It runs in a worker.
type Runner func(ctx context.Context, name string, form func(number int) ([]byte, error), environ []string) extform.Outcome

// Option tunes a Module.
type Option func(*Module)

// WithRunner sets how a program is run (tests give a stand-in).
func WithRunner(r Runner) Option { return func(m *Module) { m.run = r } }

// Module is the module of the report.
type Module struct {
	c     core.Core
	run   Runner
	id    string // this installation's
	timer *core.Timer
	far   map[string]progress
	// running are the extensions being given a report by the interval; again
	// those that changed meanwhile, whose next try is not to wait.
	running, again map[string]bool
	// read are the extensions with a live report for which the usage was read
	// since their last one was made.
	read map[string]bool
	// every is the interval each extension was last looked at with.
	every map[string]string
	// tried is when the last report was made for each extension.
	tried   map[string]time.Time
	waiters map[string][]*core.Call // queries for how a try ends
	// desk has the reports that are with the extensions.
	desk    *ack.Desk[extform.Outcome]
	onLogin []func()
}

// New makes the module.
func New(opts ...Option) *Module {
	m := &Module{far: map[string]progress{}, running: map[string]bool{}, again: map[string]bool{}, read: map[string]bool{}, every: map[string]string{}, tried: map[string]time.Time{},
		waiters: map[string][]*core.Call{}, desk: ack.NewDesk[extform.Outcome]()}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Name is the module's name.
func (*Module) Name() string { return Name }

// Start reads how far the reports are and looks for the ones due.
func (m *Module) Start(c core.Core) error {
	m.c = c
	if m.run == nil {
		m.run = programs(c)
	}
	err := c.Tx(func(tx *store.Tx) (err error) {
		if m.id, err = installation(tx); err != nil {
			return err
		}
		m.far, err = readProgress(tx)
		return err
	})
	if err != nil {
		return err
	}
	c.Handle(extform.OpReport, m.reportOp)
	c.Handle(extform.OpReportSend, m.sendOp)
	c.Handle(extform.OpReportTried, m.triedOp)
	c.Contribute(core.StatusPart(m.statusPart))
	core.Extensions(c).ReportsStand(m.stands)
	core.Extensions(c).AcknowledgedBy(func(name, id string, said ack.Said) (bool, error) {
		return m.desk.Said(name, id, extform.OutcomeOf(said))
	})
	c.On(core.OnNotify(installed.NotifyChanged, core.Act, m.changed))
	c.On(core.OnNotify(installed.NotifyOpened, core.Act, m.opened))
	c.On(core.OnNotify(core.NotifyLoginRead, core.Act, m.loginRead))
	c.On(core.OnNotify(core.NotifyUsageKept, core.Act, m.usageKept))
	c.On(core.OnFact(facts.FactEnviron, core.Act, func(ch facts.Change) {
		if ch.Old == nil {
			m.look() // the first environment to run a program in
		}
	}))
	// Once every module has started: the parts are theirs.
	m.timer = c.At(c.Now(), core.Act, "reports", m.look)
	return nil
}

// programs is the Runner that starts the extensions' programs.
func programs(c core.Core) Runner {
	x := core.Extensions(c)
	return func(ctx context.Context, name string, form func(number int) ([]byte, error), environ []string) extform.Outcome {
		return x.Hand(ctx, extform.Handing{Extension: name, Form: form, Entry: func(m *manifest.Manifest) ([]string, time.Duration, string) {
			if m.Report == nil {
				return nil, 0, "its manifest asks for no report any more"
			}
			return m.Report.Run, m.Report.Limit(), ""
		}, Log: c.Log()}, environ)
	}
}

// now is the time by the calendar, which the reports go by.
func (m *Module) now() time.Time { return clock.Calendar(m.c.Now()) }

// look gives each extension whose report is due its report and sets the time
// to look again. It is called whenever something changed that this rests on.
func (m *Module) look() {
	m.timer.Stop()
	m.timer = nil
	on, unread := core.Extensions(m.c).Reporters()
	for _, name := range slices.Sorted(maps.Keys(m.far)) {
		if _, still := on[name]; !still && !slices.Contains(unread, name) {
			m.forget(name)
		}
	}
	env, known := m.c.Facts().Environ()
	now := m.now()
	var next time.Time
	for _, name := range slices.Sorted(maps.Keys(on)) {
		choice := on[name]
		p, ok := m.far[name]
		if !ok { // just turned on
			p = begin(now.Add(-manifest.ReportFirstSpan))
			m.keep(name, p)
		}
		if m.running[name] {
			continue
		}
		if r := p.righted(choice.Interval(), now); r != p {
			p = r
			m.keep(name, p)
		}
		if was, known := m.every[name]; known && was != choice.EveryText() {
			p = p.changed(choice, now)
			m.keep(name, p)
		}
		m.every[name] = choice.EveryText()
		at := p.at(choice)
		if m.read[name] {
			// Sessions can ask for the usage again and again.
			if soon := m.tried[name].Add(manifest.ReportFloor); soon.Before(at) {
				at = soon
			}
		}
		if !at.After(now) {
			if known {
				m.give(name, choice, p, env)
			}
			continue
		}
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	if !next.IsZero() {
		if soon := now.Add(lookAgain); soon.Before(next) {
			next = soon
		}
		m.timer = m.c.At(next, core.Act, "reports", m.lookAnew)
	}
}

// lookAnew looks once the extensions were read again: one whose manifest was changed
// by hand is seen.
func (m *Module) lookAnew() { core.Extensions(m.c).Fresh("", m.look) }

// give makes the report that is due for an extension and hands it over.
func (m *Module) give(name string, choice manifest.ReportChoice, p progress, env []string) {
	m.running[name] = true
	delete(m.again, name)
	delete(m.read, name)
	m.tried[name] = m.now()
	w := wanted{period: reportdoc.Period{Since: p.until, Until: m.now().Truncate(time.Second)}, every: choice.EveryText(), live: choice.Live, tokens: p.tokens}
	m.make(w, func(r reportdoc.Report) {
		m.hand(name, r, env, func(o extform.Outcome) { m.ended(name, choice, p, w, r, o) }, func() { m.over(name) })
	})
}

type job struct {
	name string
	form func(number int) ([]byte, error)
	env  []string
}

// hand gives the extension the report over the channel of its background service, or runs
// its program with it. ended gets how that ended, once: by what the extension said, or by
// the program's end; over is called once nothing waits for its word any more.
func (m *Module) hand(name string, r reportdoc.Report, env []string, ended func(extform.Outcome), over func()) {
	id := newID()
	m.desk.Give(name, id, func(o extform.Outcome) error { ended(o); return nil })
	if core.Extensions(m.c).Carry(name, id, func(int) (envelope.Envelope, error) { return envelopeOf(r, id) }, func(of *manifest.Manifest) time.Duration {
		if of.Report == nil { // it runs by the manifest before
			return manifest.ItemTimeout
		}
		return of.Report.Limit()
	}, func(o extform.Outcome) {
		m.desk.End(name, id, o)
		over()
	}) {
		return
	}
	run := m.run
	core.Go(m.c, "reports.hand", 0, job{name, func(number int) ([]byte, error) { return formOf(r, id, number) }, env},
		func(ctx context.Context, j job) (extform.Outcome, error) {
			return run(ctx, j.name, j.form, j.env), nil
		},
		func(o extform.Outcome, err error) {
			if err != nil {
				o = extform.Outcome{End: extform.Fault, Reason: err.Error()}
			}
			m.desk.End(name, id, o)
			over()
		})
}

// over goes on once the program of a try by the interval has ended.
func (m *Module) over(name string) {
	delete(m.running, name)
	if p, ok := m.far[name]; ok && m.again[name] && p.tries > 0 { // it changed meanwhile
		p.next = m.now()
		m.keep(name, p)
	}
	m.look()
	m.answer(name)
}

// ended takes how a try by the interval ended.
func (m *Module) ended(name string, choice manifest.ReportChoice, p progress, w wanted, r reportdoc.Report, o extform.Outcome) {
	now := m.now()
	switch o.End {
	case extform.Refused:
		p = p.refused(now)
		m.c.Log().Info("reports.hand", "an extension asks for no report any more", "extension", name)
	case extform.Done:
		tokens := p.tokens
		if r.Tokens.State != reportdoc.Unavailable { // those turned off are not given later
			if to := endOfTokens(w.period.Until); to.After(tokens) {
				tokens = to
			}
		}
		p = p.took(w.period.Until, tokens, choice, now)
		m.c.Log().Info("reports.hand", "a report was taken by its extension", "extension", name)
	default:
		p = p.failed(o.Said(), now)
		m.c.Log().Info("reports.hand", "a report was not taken by its extension", "extension", name, "reason", o.Reason, "tries", p.tries)
	}
	if cur, ok := m.far[name]; ok && ms(cur.began) == ms(p.began) { // else it was turned off or anew meanwhile
		m.keep(name, p)
	}
}

// keep keeps the progress. One that cannot be written is kept in memory: after
// a restart the extension is given the same again.
func (m *Module) keep(name string, p progress) {
	m.far[name] = p
	if err := m.c.Tx(func(tx *store.Tx) error { return saveProgress(tx, name, p) }); err != nil {
		m.c.Log().WarnErr("reports.save", logx.Code(err, "db_write"), "how far a report is could not be recorded", "extension", name)
	}
}

func (m *Module) forget(name string) {
	delete(m.far, name)
	delete(m.read, name)
	delete(m.every, name)
	delete(m.tried, name)
	if err := m.c.Tx(func(tx *store.Tx) error { return dropProgress(tx, name) }); err != nil {
		m.c.Log().WarnErr("reports.save", logx.Code(err, "db_write"), "how far a report was could not be deleted", "extension", name)
	}
}

// stands is how far the report is with an extension, for the list of extensions.
func (m *Module) stands(name string) extform.ReportNote {
	on, _ := core.Extensions(m.c).Reporters()
	choice, ok := on[name]
	p, known := m.far[name]
	if !ok || !known {
		return extform.ReportNote{}
	}
	n := extform.ReportNote{Reason: p.reason}
	if at := p.at(choice); !at.IsZero() {
		n.NextAt = &at
	}
	if !p.taken.IsZero() {
		n.TakenAt = &p.taken
	}
	return n
}

// changed looks again after an extension was added, set, updated or removed;
// a report it did not take is tried at once.
func (m *Module) changed(data any) {
	name, _ := data.(string)
	if m.running[name] {
		m.again[name] = true
	} else if p, ok := m.far[name]; ok && p.tries > 0 {
		p.next = m.now()
		m.keep(name, p)
	}
	m.look()
}

// opened tries at once what the extension did not take before its channel was open. One that
// is with it now goes on.
func (m *Module) opened(data any) {
	if name, _ := data.(string); !m.running[name] {
		m.changed(data)
	}
}

// usageKept gives every live report: the usage was just read.
func (m *Module) usageKept(any) {
	on, _ := core.Extensions(m.c).Reporters()
	for name, choice := range on {
		if choice.Live {
			m.read[name] = true
		}
	}
	if len(m.read) > 0 {
		m.look()
	}
}

// statusPart names the extensions whose report is overdue. One whose record does not read
// is none of them, as nothing is known of its reports; it is named as a problem.
func (m *Module) statusPart(b *statusdoc.Builder) {
	const field, source = "extensions.late_reports", "the reports"
	on, _ := core.Extensions(m.c).Reporters()
	if !core.Extensions(m.c).Read() {
		b.UnreadHost(field, source, b.Now())
		return
	}
	late := []string{}
	for _, name := range slices.Sorted(maps.Keys(on)) {
		if p, ok := m.far[name]; ok && p.late(on[name], m.now()) {
			late = append(late, name)
		}
	}
	b.Host(field, late, source)
}

// since reads the beginning of a period somebody asks for.
func (m *Module) since(call *core.Call, text string) (time.Time, bool) {
	if text == "" {
		return m.now().Add(-askedSpan), true
	}
	t, err := textfmt.ReadTime(text, m.now(), nil)
	if err == nil && t.After(m.now()) {
		err = fmt.Errorf("%q is not in the past", text)
	}
	if err != nil {
		call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: "since: " + err.Error()})
		return t, false
	}
	return t, true
}

// reportOp answers the report of a period as an extension would be given it.
func (m *Module) reportOp(call *core.Call) {
	var a extform.ReportArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if since, ok := m.since(call, a.Since); ok {
		call.Later()
		m.make(m.asked(since), func(r reportdoc.Report) {
			body, err := enveloped(r)
			if err != nil {
				call.FailErr(err)
				return
			}
			call.Reply(Shown{manifest.Interface, *body})
		})
	}
}

// sendOp gives an extension the report of a period once, beside those by the
// interval, whose progress stays as it is.
func (m *Module) sendOp(call *core.Call) {
	var a extform.ReportSendArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	since, ok := m.since(call, a.Since)
	if !ok {
		return
	}
	call.Later()
	core.Extensions(m.c).Fresh(a.Extension, func() { m.sendTo(call, a, since) })
}

func (m *Module) sendTo(call *core.Call, a extform.ReportSendArgs, since time.Time) {
	on, _ := core.Extensions(m.c).Reporters()
	choice, ok := on[a.Extension]
	if !ok {
		call.Fail(&api.Error{Code: "report_off", Exit: api.ExitError, Message: fmt.Sprintf(
			"%s gets no report of this host; run 'nestbox extensions set %s' in a terminal to turn it on", a.Extension, a.Extension)})
		return
	}
	env, ok := m.c.Facts().Environ()
	if !ok {
		call.Fail(&api.Error{Code: "no_service", Exit: api.ExitError, Message: "The login shell's environment is not read yet; try again in a minute."})
		return
	}
	w := m.asked(since)
	w.every, w.live = choice.EveryText(), choice.Live
	m.make(w, func(r reportdoc.Report) {
		m.hand(a.Extension, r, env, func(o extform.Outcome) {
			call.Reply(extform.ReportTried{Taken: o.End == extform.Done, Reason: o.Reason})
		}, func() {})
	})
}

// triedOp answers how the last try by the interval ended, once none is under
// way.
func (m *Module) triedOp(call *core.Call) {
	var a extform.ReportTriedArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	call.Later()
	m.waiters[a.Extension] = append(m.waiters[a.Extension], call)
	m.answer(a.Extension)
}

func (m *Module) answer(name string) {
	if m.running[name] {
		return
	}
	calls := m.waiters[name]
	delete(m.waiters, name)
	if len(calls) == 0 {
		return
	}
	on, _ := core.Extensions(m.c).Reporters()
	p := m.far[name]
	out := extform.ReportTried{Taken: p.tries == 0 && !p.taken.IsZero(), Reason: p.reason}
	if at := p.at(on[name]); !at.IsZero() {
		out.NextAt = &at
	}
	for _, c := range calls {
		c.Reply(out)
	}
}
