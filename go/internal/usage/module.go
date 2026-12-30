// Package usage is the feature module that reads the account's usage through
// Claude Code, records it while the user asks for that, and answers the
// queries of usage, recorded usage and host time.
//
// A read is one fresh start of the verified Claude Code that is asked for
// the data behind /usage; it runs in a worker of the core and returns a
// result, which the loop records. One read runs at a time: a query that
// comes meanwhile gets its result. A direct query within thirty seconds of
// a good read reuses it, and while usage.session_reads_per_hour holds a
// number a session at its cap gets the latest reading. A read that turns
// out to have spent usage stops reading until the Claude Code in use
// changes or the event it opens is acknowledged; the event itself is the
// record of that stop, so a warden restart stops the same way.
//
// An interval read that fails for the same reason and account as the newest
// recorded one is neither recorded nor logged again, so a host whose usage
// cannot be read keeps one record of why until the outcome changes. An
// interval read waits for a launch spec rather than recording that none is
// known yet, as at a warden's start before the keeper has said what it holds.
package usage

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// NewClaude makes the Claude Code a read runs: the executable and the
// environment of a service, which the module takes from a folder's launch spec.
type NewClaude func(c core.Core, exe string, env []string) (claudecli.Claude, error)

// Option tunes a Module.
type Option func(*Module)

// WithClaude sets how an executable is run (tests give a fake).
func WithClaude(f NewClaude) Option { return func(m *Module) { m.newClaude = f } }

// Module is the usage module.
type Module struct {
	newClaude NewClaude
	c         core.Core

	// latest is the newest read that ran of each account, for reuse and the cap. It
	// lives in memory only: it is the answer to a query, not a record, and a restarted
	// warden simply reads again. The recorded readings are in the database.
	latest map[string]reading
	flight *flight
	caps   capCounts
	// limits are the usage limits that the newest reading with figures of each account
	// tells of.
	limits map[string]records.UsageLimit
	// account names the account of the newest read (claudecli.Auth.Account).
	account string
	// spentExe is the executable whose read spent usage, kept only for a
	// warden whose events cannot be listed: with the listing working the open
	// event decides.
	spentExe string

	timer        *core.Timer
	base         time.Time // when the last interval read began, by the calendar
	lastRecordAt time.Time // when the newest interval read was recorded
	pending      bool      // an interval read waits for the read under way
	waitSpec     bool      // an interval read waits for a launch spec
	// lastFailure is the reason and account of the newest interval reading when
	// it failed, "" when it read or there is none.
	lastFailure string
	// unloaded says that the readings of earlier wardens could not be read.
	unloaded bool
}

// waiter is a query that waits for the read under way.
type waiter struct {
	call   *core.Call
	capped bool
	asked  time.Time
}

// flight is the read under way.
type flight struct {
	trigger string
	began   time.Time
	waiters []waiter
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{}
	for _, o := range opts {
		o(m)
	}
	if m.newClaude == nil {
		m.newClaude = defaultClaude
	}
	return m
}

// Name is the module's name.
func (*Module) Name() string { return Name }

func defaultClaude(c core.Core, exe string, env []string) (claudecli.Claude, error) {
	return claudecli.New(exe, env, c.Clock(), c.Log())
}

// Start registers the handlers, reads back what was recorded and arms the
// recording.
func (m *Module) Start(c core.Core) error {
	m.c = c
	c.Handle(OpUsage, m.usageOp)
	c.Handle(OpHistory, m.historyOp)
	c.Handle(OpTime, m.timeOp)
	c.Contribute(core.UsageLimitReader(m.limit))
	c.Contribute(core.StatusPart(m.statusPart))
	c.Contribute(core.ReportPart(m.reportPart))
	c.Contribute(core.JobsUnderWay(m.jobs))
	c.On(core.OnNotify(core.NotifySettings, core.Observe, func(any) { m.arm() }))
	c.On(core.OnNotify(core.NotifySweep, core.Act, m.sweep))
	// A new Claude Code ends the stop after a read that spent usage.
	c.On(core.OnService(facts.FactSpec, decl.RunsClaudeCode, core.Judge, func(facts.Change) { m.stopped(); m.specKnown() }))
	c.On(core.OnService(facts.FactClaudeVersion, decl.RunsClaudeCode, core.Judge, func(facts.Change) { m.stopped() }))
	var last reading
	var found bool
	m.limits = nil
	err := c.Tx(func(tx *store.Tx) (err error) {
		if last, found, err = newestRecorded(tx); err != nil {
			return err
		}
		return m.loadLimits(tx)
	})
	if err != nil {
		c.Log().WarnErr("usage.start", logx.Code(err, "db_read"), "the recorded usage could not be read")
		m.unloaded = true
	}
	if found {
		m.lastRecordAt, m.lastFailure = last.ReadAt, failureOf(last)
	}
	m.base = m.lastRecordAt
	m.arm()
	// Once every module has started: the accounts are the login module's.
	c.At(c.Now(), core.Observe, "usage.accounts", m.nameEarlier)
	return nil
}

// sweep deletes the recorded readings older than usage.retention, in the pass
// of the sweep that sent the notification; nothing is deleted while the
// retention is off.
func (m *Module) sweep(data any) {
	s, ok := data.(core.Sweep)
	ret := keyRetention.Get(m.c.Settings())
	if !ok || ret.Off {
		return
	}
	before := s.At.Add(-ret.V)
	err := m.c.Tx(func(tx *store.Tx) error { return deleteReadsBefore(tx, before) })
	if err != nil {
		m.c.Log().WarnErr("usage.sweep", logx.Code(err, "db_write"), "old usage readings could not be deleted")
		return
	}
	// The newest interval reading is gone with the old ones: a failure that
	// repeats it is recorded again, so the history keeps why reading fails.
	if m.lastRecordAt.Before(before) {
		m.lastFailure = ""
	}
}

// target is the executable and the environment a read runs with: the
// host entry's service, else the first folder that has a launch spec.
func (m *Module) target() (exe string, env []string, ok bool) {
	f := m.c.Facts()
	for _, folder := range append([]string{core.EntryFolder}, f.Folders()...) {
		if sp, has := m.c.Servers().Spec(folder); has && sp.Exe != "" {
			return sp.Exe, sp.Env, true
		}
	}
	return "", nil, false
}

// notRead is a reading of a read that could not start.
func (m *Module) notRead(reason string) reading {
	return reading{UsageResult: claudecli.UsageResult{Reason: reason, ReadAt: m.c.Now()}, Login: coredecl.SharedLogin, Account: m.accountKnown()}
}

// beforeReuse says why no read can be made or reused at all: no usable
// Claude Code, or a login known to be invalid.
func (m *Module) beforeReuse() (reading, bool) {
	if _, _, ok := m.target(); !ok {
		return m.notRead(reasonClaudeUnavailable), true
	}
	if valid, known := m.c.Facts().Login(); known && !valid {
		return m.notRead(reasonLoginInvalid), true
	}
	return reading{}, false
}

// beforeStart says why a read must not start now: the stop after a read that
// spent usage, a login renewal under way (a read may rewrite the login file
// the renewal judges), or a network probe that does not reach the backend
// (Claude Code then has no figures to answer with).
func (m *Module) beforeStart() (reading, bool) {
	if m.stopped() {
		return m.notRead(claudecli.ReasonSpentUsage), true
	}
	if m.renewing() {
		return m.notRead(reasonRenewing), true
	}
	if reachable, known := m.c.Facts().Network(); known && !reachable {
		return m.notRead(reasonUnreachable), true
	}
	return reading{}, false
}

// jobs is the read under way. A login renewal waits for it, since it may rewrite the
// login, and so does a switch of versions, which would end it.
func (m *Module) jobs() []jobs.Job {
	if m.flight == nil {
		return nil
	}
	return []jobs.Job{{Name: jobs.UsageRead, Since: m.flight.began}}
}

// renewing reports whether a login renewal is under way, here or in another process, which
// holds the renewal lock then.
func (m *Module) renewing() bool {
	if core.JobRuns(m.c, jobs.LoginRenewal) {
		return true
	}
	release, err := fsx.TryLock(m.c.Layout().RenewLock())
	switch {
	case errors.Is(err, fsx.ErrLocked):
		return true
	case err != nil:
		m.c.Log().WarnErr("usage.renew_lock", logx.Code(err, "lock_unreadable"), "the renewal lock could not be tried")
		return false
	}
	release()
	return false
}

// stopped reports whether reads are stopped: an open usage_read_spent event
// recorded under the Claude Code in use. An open one recorded under another
// executable ends here, as a new version ends the stop.
func (m *Module) stopped() bool {
	open, err := m.c.Events().Open(context.Background())
	exe, _, haveExe := m.target()
	if err != nil {
		m.c.Log().WarnErr("usage.stop", logx.Code(err, "db_read"), "the open events could not be listed")
		return m.spentExe != "" && m.spentExe == exe
	}
	stop := false
	for _, e := range open {
		if e.Code != codeReadSpent.Name() {
			continue
		}
		if haveExe && e.Fields["claude_exe"] != exe {
			m.c.Resolve(codeReadSpent, e.Folder, e.Key)
			m.c.Log().Info("usage.stop", "a new Claude Code is in use; usage reads resume", "event", e.ID)
			continue
		}
		stop = true
	}
	if !stop {
		m.spentExe = ""
	}
	return stop
}

// capOf is the cap bucket of a call and its limit: only the usage tool of a
// session counts, and only while the setting holds a number.
func (m *Module) capOf(call *core.Call) (key string, limit int) {
	if call.Tool == "" {
		return "", 0
	}
	l := keyReadsPerHour.Get(m.c.Settings())
	if l.Off || l.V < 1 {
		return "", 0
	}
	key = call.Caller.Session
	if key == "" {
		key = "unknown"
	}
	return key, l.V
}

// usageOp answers a direct query.
func (m *Module) usageOp(call *core.Call) {
	asked := m.c.Now()
	records.WithLogin(m.c, call, func() { m.answerUsage(call, asked) })
}

// answerUsage answers a direct query that came at asked by the account in use now.
func (m *Module) answerUsage(call *core.Call, asked time.Time) {
	now := m.c.Now()
	if r, no := m.beforeReuse(); no {
		m.answer(call, r, "")
		return
	}
	if l := m.latestShown(); l != nil && reusable(*l, now) {
		m.answer(call, *l, reuseShort)
		return
	}
	key, limit := m.capOf(call)
	atCap := key != "" && m.caps.count(key, now) >= limit
	if f := m.flight; f != nil {
		f.waiters = append(f.waiters, waiter{call: call, capped: atCap, asked: asked})
		return
	}
	if atCap {
		if l := m.newest(); l != nil {
			m.answer(call, *l, reuseCap)
			return
		}
	}
	if r, no := m.beforeStart(); no {
		m.answer(call, r, "")
		return
	}
	if key != "" {
		m.caps.add(key, now)
	}
	m.start(triggerDirect, &waiter{call: call, asked: asked})
}

// newest is the latest reading that is shown: the one in memory, else the newest recorded.
func (m *Module) newest() *reading {
	if l := m.latestShown(); l != nil {
		return l
	}
	var r reading
	var found bool
	err := m.c.Tx(func(tx *store.Tx) error {
		others, err := m.otherAccounts(tx)
		if err == nil {
			r, found, err = newestRead(tx, others)
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("usage.read", logx.Code(err, "db_read"), "the recorded usage could not be read")
		return nil
	}
	if !found {
		return nil
	}
	return &r
}

// readIn is what a read's worker is given; readOut what it returns.
type readIn struct {
	claude claudecli.Claude
	dir    string
}

type readOut struct {
	res        claudecli.UsageResult
	login      *claudecli.Auth // nil when it could not be read
	notStarted bool            // the login turned out invalid: no read ran
}

// runRead is the worker of a read: whose figures they are, then the figures. It
// asks for the account each time, since the user can log in to another one at
// any moment. It touches no module state.
func runRead(ctx context.Context, in readIn) (readOut, error) {
	var out readOut
	if a, err := in.claude.Login(ctx); err == nil {
		out.login = &a
		if !a.Valid() {
			out.res = claudecli.UsageResult{Reason: reasonLoginInvalid}
			out.notStarted = true
			return out, nil
		}
	}
	out.res = in.claude.Usage(ctx, in.dir)
	return out, nil
}

// start begins a read; w, when not nil, is the query that waits for it.
func (m *Module) start(trigger string, w *waiter) {
	exe, env, _ := m.target()
	cl, err := m.newClaude(m.c, exe, env)
	if err != nil {
		r := m.notRead(reasonClaudeUnavailable)
		if !m.repeated(trigger, r) {
			m.c.Log().WarnErr("usage.read", logx.Code(err, reasonClaudeUnavailable), "Claude Code could not be set up for a usage read")
		}
		m.storeIfRecording(trigger, r, trigger == triggerRecord)
		if w != nil {
			m.answer(w.call, r, "")
		}
		return
	}
	m.flight = &flight{trigger: trigger, began: m.c.Now()}
	if w != nil {
		m.flight.waiters = append(m.flight.waiters, *w)
	}
	in := readIn{claude: cl, dir: m.c.Layout().UsageDir()}
	core.JobsChanged(m.c)
	version := m.c.Layout().ClaudeVersionOf(exe)
	core.Go(m.c, "usage.read", workerTimeout, in, runRead, func(out readOut, err error) {
		if has := out.res.Has; err == nil && has != claudetext.HasUntold {
			core.SeeCapability(m.c, core.CapabilitySeen{Version: version, Capability: "usage_request", There: has == claudetext.HasIt})
		}
		m.finish(out, err)
	})
}

// finish records a read's result in the loop and answers the queries that
// waited for it.
func (m *Module) finish(out readOut, err error) {
	fl := m.flight
	m.flight = nil
	core.JobsChanged(m.c)
	if fl == nil {
		return
	}
	now := m.c.Now()
	res := out.res
	if err != nil {
		reason := claudecli.ReasonStartFailed
		if errors.Is(err, context.DeadlineExceeded) {
			reason = claudecli.ReasonTimeout
		}
		res = claudecli.UsageResult{Reason: reason}
	}
	if res.ReadAt.IsZero() {
		res.ReadAt = now
	}
	if out.login != nil {
		m.account = out.login.Account()
	} else {
		m.account = m.accountKnown()
	}
	rd := reading{UsageResult: res, Login: coredecl.SharedLogin, Account: m.account}
	if err != nil && !m.repeated(fl.trigger, rd) {
		m.c.Log().WarnErr("usage.read", logx.Code(err, res.Reason), "the usage read did not finish")
	}
	if !out.notStarted {
		if m.latest == nil {
			m.latest = map[string]reading{}
		}
		m.latest[rd.Account] = rd
		m.noteLimit(rd)
	}
	if !m.repeated(fl.trigger, rd) {
		m.logResult(fl.trigger, rd)
	}
	if res.Reason == claudecli.ReasonSpentUsage {
		m.recordSpent(rd)
	}
	m.storeIfRecording(fl.trigger, rd, !out.notStarted || fl.trigger == triggerRecord)
	var later []waiter
	for _, w := range fl.waiters {
		if !m.serves(rd, fl.began, w.asked) {
			later = append(later, w)
			continue
		}
		why := ""
		if w.capped {
			why = reuseCap
		}
		m.answer(w.call, rd, why)
	}
	if m.pending {
		m.pending = false
		m.beginRecord()
	}
	m.again(later)
}

// nameEarlier gives the readings stored under an address alone, as they were
// before the organisation was part of an account's name, the name of the
// address's account. The readings of an address that was read with several
// accounts stay as they are: whose they were nobody can tell.
func (m *Module) nameEarlier() {
	err := m.c.Tx(func(tx *store.Tx) error {
		read, err := records.Accounts(m.c, tx)
		if err != nil {
			return err
		}
		names := map[string]string{} // by the address; "": it has several
		for _, r := range read {
			name := claudecli.Auth{EmailHash: r.EmailHash, OrgHash: r.OrgHash}.Account()
			if _, more := names[r.EmailHash]; more {
				name = ""
			}
			names[r.EmailHash] = name
		}
		for address, name := range names {
			if name == "" || name == address {
				continue
			}
			if err := renameAccount(tx, address, name); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("usage.account", logx.Code(err, "db_write"), "the earlier readings could not be given their accounts' names")
	}
}

// logResult says in the log what a read gave: a failure that is a defect of
// the read as a warning, the expected ones as information.
func (m *Module) logResult(trigger string, r reading) {
	if r.OK {
		return
	}
	switch r.Reason {
	case claudecli.ReasonTimeout, claudecli.ReasonStartFailed, claudecli.ReasonUnreadable, claudecli.ReasonSpentUsage:
		m.c.Log().Warn("usage.read", r.Reason, "the usage read gave no figures", "trigger", trigger)
	default:
		m.c.Log().Info("usage.read", "the usage read gave no figures", "trigger", trigger, "reason", r.Reason)
	}
}

// recordSpent opens the event of a read that spent usage and stops reading.
// Each occurrence has its own key, so one acknowledged earlier does not hold
// back the next.
func (m *Module) recordSpent(r reading) {
	exe, _, _ := m.target()
	m.spentExe = exe
	version := ""
	for _, folder := range m.c.Facts().Folders() {
		if v := m.c.Facts().ClaudeVersion(ipc.Folder(folder)); v != "" {
			version = v
			break
		}
	}
	if version == "" {
		version = r.Source
	}
	m.c.Emit(codeReadSpent, events.Occurrence{
		Key: exe + "@" + strconv.FormatInt(ms(r.ReadAt), 10),
		Fields: map[string]string{"claude_exe": exe, "claude_version": orUnknown(version),
			"nestbox_version": m.c.Version()}})
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// failureOf is the reason and account of a reading that failed, "" for one
// that read.
func failureOf(r reading) string {
	if r.OK {
		return ""
	}
	return r.Reason + " " + strings.ToLower(r.Account)
}

// repeated reports whether r is an interval reading that failed as the newest
// recorded one did: it adds nothing to the history or the log.
func (m *Module) repeated(trigger string, r reading) bool {
	return trigger == triggerRecord && !r.OK && failureOf(r) == m.lastFailure
}

// storeIfRecording keeps a reading while recording is on; keep says whether
// it is kept at all (a read that did not start is kept only for an interval
// read, so the history shows why a recorded moment is empty). An interval
// reading that repeats the newest recorded failure is not kept again.
func (m *Module) storeIfRecording(trigger string, r reading, keep bool) {
	if !keep || !keyRecord.Get(m.c.Settings()) || m.repeated(trigger, r) {
		return
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		_, err := insertReading(tx, trigger, r)
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("usage.record", logx.Code(err, "db_write"), "a usage reading could not be recorded")
		return
	}
	if trigger == triggerRecord {
		m.lastRecordAt, m.lastFailure = r.ReadAt, failureOf(r)
	}
	m.c.Notify(core.NotifyUsageKept, nil)
}

// beginRecord starts an interval read; one that cannot start is recorded with
// its reason. While no launch spec is known it waits for one.
func (m *Module) beginRecord() {
	if _, _, ok := m.target(); !ok {
		m.waitSpec = true
		return
	}
	if r, no := m.beforeReuse(); no {
		m.storeIfRecording(triggerRecord, r, true)
		return
	}
	if r, no := m.beforeStart(); no {
		m.storeIfRecording(triggerRecord, r, true)
		return
	}
	m.start(triggerRecord, nil)
}

// specKnown starts the interval read that waited for a launch spec.
func (m *Module) specKnown() {
	if !m.waitSpec || !keyRecord.Get(m.c.Settings()) {
		return
	}
	if _, _, ok := m.target(); !ok {
		return
	}
	m.waitSpec = false
	if m.flight != nil {
		m.pending = true
		return
	}
	m.beginRecord()
}

// arm sets the timer of the next interval read from the settings and the
// time of the last one.
func (m *Module) arm() {
	m.timer.Stop()
	m.timer = nil
	s := m.c.Settings()
	if !keyRecord.Get(s) {
		return
	}
	m.timer = m.c.At(m.base.Add(m.interval()), core.Act, "usage.record", m.recordTick)
}

// interval is the recording interval, never below the floor.
func (m *Module) interval() time.Duration {
	return max(keyInterval.Get(m.c.Settings()), intervalFloor)
}

// recordTick starts an interval read, or leaves it to follow the read under
// way.
func (m *Module) recordTick() {
	m.timer = nil
	if !keyRecord.Get(m.c.Settings()) {
		return
	}
	m.base = clock.Calendar(m.c.Now())
	if m.flight != nil {
		m.pending = true
	} else {
		m.beginRecord()
	}
	m.arm()
}
