// Package backup is the feature module that backs up the sessions'
// native records and Claude Code's memory files to a destination and restores
// them after confirmation.
//
// A backup runs daily at backup.schedule in the host's local time and on
// request; a scheduled time missed while the destination was in force (the
// host was off or the warden stopped) is caught up, while a time that
// passed before the destination or the schedule was set is not; when that was
// is stored, so it does not begin anew with the warden. It runs in a worker of
// the core, one at a time and never beside a retention pass of the sweep, and
// the loop records its result. With no destination nothing runs and nothing is
// recorded.
package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/records"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/events"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/pattern"
	"nestbox/internal/schedule"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// Results of a run, as backup_runs records them.
const (
	resultOK       = "ok"
	resultUnusable = "unusable"
	resultFailed   = "failed"
)

// Triggers of a run.
const (
	triggerSchedule = "schedule"
	triggerRequest  = "request"
)

// Option tunes a Module.
type Option func(*Module)

// Module is the backup module.
type Module struct {
	c core.Core

	running   bool         // a backup is under way
	restoring bool         // a restore writes
	jobSince  time.Time    // since when either is
	retaining bool         // a retention pass of the sweep is under way
	requested bool         // a session asked for a backup during a retention pass
	waiters   []*core.Call // terminal requests waiting for the next backup's result
	lastAt    time.Time    // when the run recorded last started
	retainAt  time.Time    // when retention last ran, in a backup or a pass
	// since is when the target in force was set: a scheduled time up to it was not
	// missed. Both are stored, so a start of the warden leaves them.
	target  target
	since   time.Time
	timer   *core.Timer
	reached time.Time // a scheduled time that has come and whose backup has not begun
	// afterRead is a test hook run after each file copy; beforeRetain one
	// run in the sweep's retention worker.
	afterRead    func(path string, attempt int)
	beforeRetain func()
	atRestore    func(point string) // a test hook of applyRestore, run in its worker
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Name is the module's name.
func (*Module) Name() string { return Name }

// Start registers the handlers, reads the last run and arms the schedule.
func (m *Module) Start(c core.Core) error {
	m.c = c
	c.Handle(OpBackup, m.stateOp)
	c.Handle(OpBackupNow, m.nowOp)
	c.Changes().Register(change.Kind{Name: KindRestore, Prepare: m.prepareRestore, Plan: m.planRestore, Apply: m.applyRestore,
		Outcome: m.restoredOutcome, Waiting: m.restoreWaiting, Instead: m.restoreInstead, Replaces: restoreReplaces})
	c.Contribute(core.StatusPart(m.statusPart))
	c.Contribute(core.JobsUnderWay(m.jobs))
	c.On(core.OnNotify(core.NotifySettings, core.Observe, func(any) { m.arm() }))
	c.On(core.OnNotify(jobs.Notify, core.Act, func(any) { m.goOn() }))
	c.On(core.OnNotify(core.NotifySweep, core.Act, m.sweep))
	var last runRecord
	err := c.Tx(func(tx *store.Tx) (err error) {
		if last, _, err = lastRun(tx); err == nil {
			m.target, m.since, err = readTarget(tx)
		}
		return err
	})
	if err != nil {
		c.Log().WarnErr("backup.start", logx.Code(err, "db_read"), "the last backup run could not be read")
	}
	m.lastAt = last.At
	if t := m.inForce(); m.target == (target{}) && t != m.target && t.destination == last.Destination {
		// A version before stored no target. This one was set by the last run.
		m.setTarget(t, last.At)
	}
	// Once every module has started: one of them says whether a switch is under way.
	c.At(c.Now(), core.Act, "backup.start", m.arm)
	return nil
}

// jobs is the backup, or the restore, that is under way.
func (m *Module) jobs() []jobs.Job {
	if !m.running && !m.restoring {
		return nil
	}
	return []jobs.Job{{Name: jobs.Backup, Since: m.jobSince}}
}

func (m *Module) jobBegins() {
	m.jobSince = m.c.Now()
	core.JobsChanged(m.c)
}

// destination is the destination in force; "" when not set.
func (m *Module) destination() string { return strings.TrimSpace(keyDestination.Get(m.c.Settings())) }

// schedule is the daily time. The key gives none but one that reads: it checks
// its value, and one that it refuses counts as not set.
func (m *Module) schedule() schedule.Schedule {
	minute, _ := schedule.ReadTime(keySchedule.Get(m.c.Settings()))
	return daily(minute)
}

// daily is the schedule of a time of day, in minutes after midnight; one missed
// is caught up.
func daily(minute int) schedule.Schedule {
	return schedule.Schedule{At: []int{minute}, CatchUp: true}
}

// inForce is the target that the settings name.
func (m *Module) inForce() target {
	if m.destination() == "" {
		return target{}
	}
	return target{m.destination(), keySchedule.Get(m.c.Settings())}
}

// setTarget takes the target as set at since and stores it.
func (m *Module) setTarget(t target, since time.Time) {
	m.target, m.since = t, since
	if err := m.c.Tx(func(tx *store.Tx) error { return writeTarget(tx, t, since) }); err != nil {
		m.c.Log().WarnErr("backup.target", logx.Code(err, "db_write"), "when the backup destination was set could not be stored")
	}
}

// scheduleRetry is how soon a due scheduled backup that could not start
// (the records could not be read) is tried again.
const scheduleRetry = 10 * time.Minute

// arm sets the timer of the next scheduled run, or starts the run when one
// is due; nothing with no destination. A due run waits for a backup or
// retention pass under way or a switch of versions, whose end arms again.
func (m *Module) arm() {
	m.timer.Stop()
	m.timer = nil
	now := clock.Calendar(m.c.Now())
	if t := m.inForce(); t != m.target {
		m.reached = time.Time{}
		m.setTarget(t, now)
	}
	if m.target == (target{}) {
		return
	}
	if m.since.After(now) { // the clock was set back
		m.setTarget(m.target, now)
	}
	due, next := m.schedule().Due(m.since, m.lastAt, now, time.Local)
	if m.reached.IsZero() {
		m.reached = due
	}
	if !m.reached.IsZero() {
		if m.busy() || core.JobRuns(m.c, jobs.Switch) {
			return
		}
		if !m.begin(triggerSchedule, nil) {
			m.timer = m.c.At(m.c.Now().Add(scheduleRetry), core.Act, "backup.schedule", m.arm)
		}
		return
	}
	m.timer = m.c.At(next, core.Act, "backup.schedule", func() { m.reach(next) })
}

// reach begins the backup of the scheduled time that the timer has run for. After
// a clock set back the timer runs before that time, once the host has been awake
// for as long as was left: the backup is due then too, and only the seconds of a
// small correction are waited for.
func (m *Module) reach(slot time.Time) {
	if early := slot.Sub(m.c.Now()); early <= 0 || early > time.Minute {
		m.reached = slot
	}
	m.arm()
}

// busy: a backup or a retention pass is under way.
func (m *Module) busy() bool { return m.running || m.retaining }

// runIn is what a backup worker gets.
type runIn struct {
	opts    runOptions
	lay     layout.Layout
	folders []folder
	refs    []sessionRef
	open    []string // run folders of the open retention events
}

// runOut is what a backup worker returns.
type runOut struct {
	res      runResult
	repaired []string // of runIn.open, those whose manifest reads again or whose folder is gone
}

// gather reads what a run needs from the database and the settings: the
// folders, the recorded transcripts and every name of the host.
func (m *Module) gather() (runIn, error) {
	set := m.c.Settings()
	var rows []sessionRow
	var recs records.FolderRecords
	names := []string{}
	if err := m.c.Tx(func(tx *store.Tx) (err error) { rows, err = m.readSessions(tx); return }); err != nil {
		return runIn{}, err
	}
	// Without the folders it is not known what is left out, so there is no backup then.
	if err := m.c.Tx(func(tx *store.Tx) (err error) { recs, err = records.Folders(m.c, tx); return }); err != nil {
		return runIn{}, err
	}
	names = append(names, recs.HostNames...)
	var hadRuns bool
	if err := m.c.Tx(func(tx *store.Tx) (err error) { hadRuns, err = hadOKRun(tx, m.destination()); return }); err != nil {
		m.c.Log().WarnErr("backup.runs", logx.Code(err, "db_read"), "the earlier backup runs could not be read")
	}
	if !slices.Contains(names, m.c.Host()) {
		names = append(names, m.c.Host())
	}
	folders := append([]folder{{Short: core.EntryFolder, Path: m.c.Layout().Entry, Exclude: keyEntryExclude.Get(set)}}, m.foldersOf(recs)...)
	refs := make([]sessionRef, 0, len(rows))
	for _, r := range rows {
		refs = append(refs, sessionRef{Folder: r.Folder, Transcript: r.Transcript})
	}
	in := runIn{lay: m.c.Layout(), folders: folders, refs: refs,
		opts: runOptions{Destination: m.destination(), Host: m.c.Host(), Names: names,
			KeepCount: keyKeepCount.Get(set), KeepAge: keyKeepAge.Get(set), Now: m.c.Now(), HadRuns: hadRuns,
			afterRead: m.afterRead}}
	if open, err := m.c.Events().Open(context.Background()); err == nil {
		for _, e := range open {
			if e.Code == codeRetentionFailed.Name() && e.Fields["destination"] == in.opts.Destination {
				in.open = append(in.open, e.Key)
			}
		}
	}
	return in, nil
}

// foldersOf are the listed folders and the removed ones, the oldest first, each with what
// is set for it, or was when it was removed.
func (m *Module) foldersOf(recs records.FolderRecords) []folder {
	set := m.c.Settings()
	var out []folder
	for _, k := range recs.Known {
		f := folder{Short: k.Short, Path: k.Path, Removed: !set.HasFolder(k.Short)}
		if !f.Removed {
			f.Exclude = keyExclude.For(set, k.Short)
		} else if was, err := settings.RemovedFolder(m.c.Layout(), k.Short); err != nil {
			m.c.Log().WithFolder(k.Short).WarnErr("backup.folders", logx.Code(err, "file_unreadable"),
				"what was set for a removed folder could not be read, so it is backed up")
		} else if was != nil {
			f.Exclude = keyExclude.For(was, k.Short)
		}
		out = append(out, f)
	}
	return out
}

// begin starts a backup and says whether it started; call, when set, is a
// terminal request answered with its result. The waiting requests are
// answered with the failure when it cannot start.
func (m *Module) begin(trigger string, call *core.Call) bool {
	in, err := m.gather()
	if err != nil {
		m.c.Log().WarnErr("backup.run", logx.Code(err, "db_read"), "no backup was made: the records of the sessions and the folders could not be read")
		if call != nil {
			call.FailErr(err)
		}
		for _, w := range m.waiters {
			w.FailErr(err)
		}
		m.waiters = nil
		return false
	}
	m.running = true
	m.jobBegins()
	m.reached = time.Time{}
	if call != nil {
		call.Later()
		m.waiters = append(m.waiters, call)
	}
	core.Go(m.c, "backup.run", 0, in, doRun, func(out runOut, err error) { m.ended(trigger, in, out, err) })
	return true
}

// doRun is the worker of a backup.
func doRun(ctx context.Context, in runIn) (runOut, error) {
	files := backupSet(in.lay, in.folders, in.refs)
	res, err := makeRun(ctx, in.opts, files)
	out := runOut{res: res}
	if err == nil {
		out.repaired = repaired(in.opts.Destination, in.open)
	}
	return out, err
}

// repaired returns those of the run folders whose manifest reads again or
// that are gone, judged only while the destination itself can be read (an
// unmounted share says nothing about its runs).
func repaired(dest string, open []string) []string {
	if _, err := os.ReadDir(dest); err != nil {
		return nil
	}
	var out []string
	for _, folder := range open {
		if _, err := os.Lstat(folder); errors.Is(err, os.ErrNotExist) {
			out = append(out, folder)
			continue
		}
		if _, err := readManifest(filepath.Dir(folder), filepath.Base(folder)); err == nil {
			out = append(out, folder)
		}
	}
	return out
}

// ended records a run's result, keeps the events in step and answers the
// waiting requests.
func (m *Module) ended(trigger string, in runIn, out runOut, err error) {
	m.running = false
	core.JobsChanged(m.c)
	dest := in.opts.Destination
	rec := runRecord{At: in.opts.Now.UTC(), Trigger: trigger, Destination: dest, RunDir: out.res.Dir, Files: out.res.Files,
		Copied: out.res.Copied, Bytes: out.res.Bytes, ManifestSHA256: out.res.ManifestSHA256, Result: resultOK}
	switch {
	case errors.Is(err, errUnusable):
		rec.Result, rec.Message = resultUnusable, err.Error()
		m.c.Log().Warn("backup.run", "destination_unusable", "the backup destination cannot be used", "error", err.Error())
		m.c.Emit(codeUnusable, events.Occurrence{
			Fields: map[string]string{"destination": dest, "error": err.Error()}})
	case err != nil:
		rec.Result, rec.Message = resultFailed, err.Error()
		m.c.Log().WarnErr("backup.run", logx.Code(err, "backup_failed"), "the backup did not finish")
	default:
		m.c.Resolve(codeUnusable, "", "")
		m.retentionEvents(dest, out.res.Retention, out.repaired)
		m.c.Log().Info("backup.run", "backup done", "run", out.res.Dir, "files", out.res.Files,
			"copied", out.res.Copied, "bytes", out.res.Bytes, "skipped", out.res.Skipped)
	}
	if err := m.c.Tx(func(tx *store.Tx) error { return insertRun(tx, rec) }); err != nil {
		m.c.Log().WarnErr("backup.run", logx.Code(err, "db_write"), "the backup run could not be recorded")
	}
	m.lastAt = rec.At
	if err == nil {
		m.retainAt = rec.At
	}
	reply := RunReply{State: rec.Result, Run: &rec, Message: runText(rec, m.c.Layout().Home)}
	for _, call := range m.waiters {
		if rec.Result == resultOK {
			call.Reply(reply)
		} else {
			call.Fail(&api.Error{Code: "backup_" + rec.Result, Message: reply.Message, Exit: api.ExitError})
		}
	}
	m.waiters = nil
	m.arm()
}

// retentionEvents opens backup_retention_failed for each damaged run (keyed
// by its folder) and ends the open ones that were repaired.
func (m *Module) retentionEvents(dest string, r retention, fixed []string) {
	for _, d := range r.Damaged {
		folder := filepath.Join(dest, filepath.FromSlash(d.Run))
		m.c.Emit(codeRetentionFailed, events.Occurrence{Key: folder,
			Fields: map[string]string{"destination": dest, "run_folder": folder, "error": fmt.Sprint(d.Err)}})
	}
	for _, f := range fixed {
		m.c.Resolve(codeRetentionFailed, "", f)
	}
	if r.Err != nil {
		m.c.Log().WarnErr("backup.retention", logx.Code(r.Err, "retention_incomplete"), "old backup runs could not all be removed")
	}
}

// retainEvery is how often the sweep applies retention when no backup did:
// each backup applies it itself, so a destination is walked about once a
// day, not at every sweep.
const retainEvery = 24 * time.Hour

// sweep applies retention to the destination, at most once a retainEvery,
// and deletes run records older than backup.keep_age, in the pass of the
// core's sweep. A backup under way applies retention itself.
func (m *Module) sweep(data any) {
	s, ok := data.(core.Sweep)
	if !ok {
		return
	}
	if age := keyKeepAge.Get(m.c.Settings()); age > 0 {
		if err := m.c.Tx(func(tx *store.Tx) error { return deleteRunsBefore(tx, s.At.Add(-age)) }); err != nil {
			m.c.Log().WarnErr("backup.sweep", logx.Code(err, "db_write"), "old backup run records could not be deleted")
		}
	}
	if m.busy() || m.destination() == "" || !m.retainAt.IsZero() && s.At.Sub(m.retainAt) < retainEvery {
		return
	}
	in, err := m.gather()
	if err != nil {
		return
	}
	m.retaining = true
	before := m.beforeRetain
	core.Go(m.c, "backup.retention", 0, in, func(_ context.Context, in runIn) (runOut, error) {
		if before != nil {
			before()
		}
		if err := in.opts.checkRuns(); err != nil {
			return runOut{}, err
		}
		return runOut{res: runResult{Retention: retain(in.opts)}, repaired: repaired(in.opts.Destination, in.open)}, nil
	}, func(out runOut, err error) {
		m.retaining = false
		if err == nil {
			m.retainAt = in.opts.Now
			m.retentionEvents(in.opts.Destination, out.res.Retention, out.repaired)
		}
		m.goOn()
	})
}

// goOn begins the backup that was asked for while something stood before it, or
// arms the schedule again.
func (m *Module) goOn() {
	if m.busy() {
		return
	}
	if (len(m.waiters) > 0 || m.requested) && !core.JobRuns(m.c, jobs.Switch) {
		m.requested = false
		if m.begin(triggerRequest, nil) {
			return
		}
	}
	m.arm()
}

// statusPart gives host.backup.
func (m *Module) statusPart(b *statusdoc.Builder) {
	b.Host("backup.destination", m.destination(), "backup settings")
}

// stateOp answers nestbox backup.
func (m *Module) stateOp(call *core.Call) {
	set := m.c.Settings()
	rep := StateReply{Destination: m.destination(), Schedule: keySchedule.Get(set), KeepCount: keyKeepCount.Get(set),
		KeepAge: textfmt.Duration(keyKeepAge.Get(set)), Running: m.running}
	if rep.Destination != "" && m.timer != nil {
		rep.Next = m.timer.Due().UTC()
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		r, ok, err := lastRun(tx)
		if ok {
			rep.Last = &r
		}
		return err
	})
	if err != nil {
		call.FailErr(logx.Code(err, "db_read"))
		return
	}
	call.Reply(rep)
}

// nowOp runs a backup now. A terminal request waits for its result; a
// session's call answers once it started.
func (m *Module) nowOp(call *core.Call) {
	if m.destination() == "" {
		call.Fail(&api.Error{Code: "backup_not_set", Exit: api.ExitError,
			Message: "No backup destination is set in backup.destination, so nothing is backed up."})
		return
	}
	switch {
	case core.JobRuns(m.c, jobs.Switch): // the end of this warden would cut it off
		call.Wait(jobs.Switch)
	case call.Tool != "" && m.running:
		call.Reply(RunReply{State: "busy", Message: "A backup is already under way; nestbox backup shows its result once it ends."})
	case call.Tool != "" && m.retaining:
		m.requested = true
		call.Reply(RunReply{State: "started", Message: "Backup starts once the removal of old backups under way ends; nestbox backup shows its result."})
	case call.Tool != "":
		m.begin(triggerRequest, nil)
		call.Reply(RunReply{State: "started", Message: "Backup started; nestbox backup shows its result."})
	case m.busy():
		call.Later()
		m.waiters = append(m.waiters, call)
	default:
		m.begin(triggerRequest, call)
	}
}

// sessionIDShape is what a session id or local id looks like.
var sessionIDShape = pattern.Late(`^[A-Za-z0-9_-]{1,128}$`)
