package nestbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/placing"
	"nestbox/internal/releases"
	"nestbox/internal/releases/choice"
	"nestbox/internal/switchlog"
)

// followWait is how long a request that follows an update waits for something
// new before it is answered with the state it knows.
const followWait = 10 * time.Second

// Codes of a conversion that did not come to its switch, beside those of a
// refused release and of a switch.
const (
	codeClaudeMinimum = "claude_minimum"  // no Claude Code as new as the release needs
	codeCheckFailure  = "check_failed"    // the site was not reached or not read
	codeFetchFailure  = "fetch_failed"    // an executable could not be fetched or placed
	codeKeeperRefused = "keeper_refused"  // a keeper that refused without a code
	codeGone          = "no_such_version" // the version it was given for is no longer published
)

const (
	// resumeTries is how often the site is read for an update that goes on
	// after a restart before that fails, resumeAgain the time between: the
	// network may take a moment too.
	resumeTries = 5
	resumeAgain = 30 * time.Second
	// switchTries is how often a keeper that says another switch is
	// under way is asked again.
	switchTries = 3
)

// run is one update that the user asked for, from its check on. It drives what comes
// before the switch, which the keeper then carries out, whether or not that converts
// anything: the executables and the extensions' check (prepare), what the
// switch would cut short and the Claude Code it needs (goOn), and the journal
// (handOver). It ends with the switch handed on, a failure or a
// cancel. A warden started again goes on with it once a service was stopped
// for it (resume), and drops it before that.
type run struct {
	by switchlog.Asker
	p  Progress
	// own says that the check under way was begun for it, resumed that an
	// earlier warden began it.
	own, resumed bool
	ctx          context.Context // ends with it, and so do its workers
	cancel       context.CancelFunc
	w            *choice.Conversion
	kind         string // of its switch
	ready        bool   // everything is fetched and judged
	claudeAsked  bool   // the Claude Code it needs was asked for
	handing      bool   // the last look before the switch is under way, or the keeper has the switch
	siteTries    int    // how often the site was read in vain after a restart
	ended        time.Time
}

// follower is a request that waits for something new.
type follower struct {
	call  *core.Call
	after int
	timer *core.Timer
}

func (m *Part) newRun(by switchlog.Asker) *run {
	m.dropped = ""
	r := &run{by: by, p: Progress{State: runChecking}}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	m.run = r
	m.changed()
	return r
}

// going says whether an update that the user asked for is being prepared.
func (m *Part) going() bool { return m.run != nil && m.run.p.State == runGoing }

// stage names how far the preparation of an update is, as a switch's journal
// names it.
func (r *run) stage() string {
	if r.ready {
		return switchlog.StageCheck
	}
	return switchlog.StageFetch
}

// resuming says whether an update that an earlier warden had begun is being
// taken up again: the site is read for it alone, a few times.
func (m *Part) resuming() bool { r := m.checkingRun(); return r != nil && r.resumed }

// checkingRun is the run that waits to learn which update there is; nil when
// none does.
func (m *Part) checkingRun() *run {
	if m.run == nil || m.run.p.State != runChecking {
		return nil
	}
	return m.run
}

// changed counts a change of the run and answers who waits for one.
func (m *Part) changed() {
	m.seq++
	m.run.p.Seq = m.seq
	m.claude.Wake() // an update of nestbox may be on its way by now, or no more
	waiting := m.followers
	m.followers = nil
	for _, f := range waiting {
		f.timer.Stop()
		f.call.Reply(m.progress())
	}
}

func (m *Part) progress() Progress {
	var p Progress
	switch {
	case m.run != nil:
		p = m.run.p
	case m.st.Standing && m.st.Opts.Now: // it goes on at the keeper's hello
		p = Progress{State: runChecking, Begun: true, To: m.st.Forced}
	}
	p.Lines = append([]string{}, p.Lines...)
	p.Extensions = append([]switchlog.Extension{}, p.Extensions...)
	p.Interrupts = append([]string{}, p.Interrupts...)
	return p
}

// follow answers where the update stands once that is not what the caller
// has seen, or after followWait.
func (m *Part) follow(call *core.Call) {
	var a FollowArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if p := m.progress(); p.Seq != a.After {
		call.Reply(p)
		return
	}
	call.Later()
	f := &follower{call: call, after: a.After}
	f.timer = m.c.At(m.c.Now().Add(followWait), core.Act, "nestbox.follow", func() {
		m.followers = slices.DeleteFunc(m.followers, func(x *follower) bool { return x == f })
		call.Reply(m.progress())
	})
	m.followers = append(m.followers, f)
}

// tell adds a line to what is told of the run; the line told last is not
// told again.
func (m *Part) tell(line string) {
	p := &m.run.p
	if n := len(p.Lines); n > 0 && p.Lines[n-1] == line {
		return
	}
	p.Lines = append(p.Lines, line)
	m.changed()
}

// end ends the run; code and text say why it failed.
func (m *Part) end(outcome, code, text string) {
	r := m.run
	r.cancel()
	if r.claudeAsked {
		r.claudeAsked = false
		m.claude.WantNone()
	}
	r.p.State, r.p.Outcome, r.p.Code, r.p.Error = runEnded, outcome, code, text
	r.ended = m.c.Now()
	if outcome != outcomeStarted {
		r.handing = false
	}
	m.dropStanding()
	switch outcome {
	case outcomeFailed:
		m.c.Log().Warn("nestbox.convert", code, "an update asked for did not come to its switch", "version", r.p.To, "error", text)
		m.leave()
	case outcomeCancelled:
		m.cancelled()
	}
	if outcome != outcomeFailed {
		m.c.Log().Info("nestbox.convert", "an update asked for ended", "version", r.p.To, "outcome", outcome)
	}
	m.changed()
	m.lookAgain(0) // an update that waits for idle folders goes on
}

func (m *Part) fail(code, format string, a ...any) {
	m.end(outcomeFailed, code, fmt.Sprintf(format, a...))
}

// resume takes up, at the keeper's hello, the conversion for which an earlier
// warden had begun to stop services, to the version it was given for. What
// that warden found is found again.
func (m *Part) resume() {
	if !m.st.Standing || m.run != nil || m.src == nil || m.platform() {
		return
	}
	by := switchlog.Asker{Type: switchlog.AskedByTerminal}
	if m.st.By != nil {
		by = *m.st.By
	}
	r := m.newRun(by)
	r.resumed, r.own, r.p.Begun, r.p.To = true, true, m.st.Opts.Now, m.st.Forced
	m.c.Log().Info("nestbox.convert", "an update begun before the warden's restart goes on", "version", m.st.Forced)
	m.findAgain(r)
}

// findAgain reads what the site says of the version that r was begun for, a
// few times while the site is not reached.
func (m *Part) findAgain(r *run) {
	if m.run != r || r.p.State != runChecking {
		return
	}
	again := func() {
		m.c.At(m.c.Now().Add(resumeAgain), core.Act, "nestbox.resume", func() { m.findAgain(r) })
	}
	if m.checking {
		again()
		return
	}
	m.checking = true
	in := m.checkIn(true)
	in.Want = r.p.To
	core.Go(m.c, "nestbox.resume", 0, in, runCheck, func(out checkOut, err error) {
		m.checkEnded()
		switch {
		case m.run != r || r.p.State != runChecking:
			m.afterAbandoned()
		case err != nil && out.Waiting == nil:
			if r.siteTries++; r.siteTries < resumeTries {
				again()
				return
			}
			m.failAgain(codeCheckFailure, "The check for a new nestbox failed: %s.", oneLine(err.Error()))
		case out.Gone:
			m.failAgain(codeGone, "nestbox %s is no longer published.", r.p.To)
		default:
			m.checking = true
			m.found(in, out, err, true)
		}
	})
}

// failAgain ends an update that could not be taken up again, and with it an
// update run that has joined it: no check follows that would take its options.
func (m *Part) failAgain(code, format string, a ...any) {
	m.fail(code, format, a...)
	m.asked = nil
}

// handed ends the run whose update now goes on without the command. The last
// line and the end come in one answer, since the keeper ends this warden at
// once.
func (m *Part) handed(v string) {
	m.run.p.Lines = append(m.run.p.Lines,
		fmt.Sprintf("nestbox updates to %s now and goes on without this command. Run 'nestbox version' to see which version runs.", v))
	m.end(outcomeStarted, "", "")
}

// nothingNew ends the run that found nothing to update to. An update to this very
// version whose services come over is made at once instead of waiting for idle folders, any
// other switch under way is named, and a service that still runs the version before moves.
func (m *Part) nothingNew() {
	r := m.run
	switch j := m.c.Facts().Switching(); {
	case m.brings() != nil:
		r.p.To, r.p.Interrupts = j.To, m.working(false)
		if job := m.jobBefore(); job != "" {
			r.p.Lines = append(r.p.Lines, "Waiting for "+api.JobEnd(job)+".")
		}
		m.nameInterrupts()
		m.handed(j.To)
	case j != nil:
		r.p.To = j.To
		m.fail(switchlog.CodeRunning, "Another switch, to nestbox %s, is under way (%s).", j.To, j.Stage)
		return
	default:
		behind := m.behind()
		r.p.Interrupts = slices.DeleteFunc(m.working(false), func(f string) bool { return !slices.Contains(behind, f) })
		m.nameInterrupts()
		r.p.State = runNone
		m.dropStanding()
		m.changed()
	}
	m.hurryWaiting()
}

// nameInterrupts adds the line that names the folders whose turns the run interrupts.
func (m *Part) nameInterrupts() {
	if p := &m.run.p; len(p.Interrupts) > 0 {
		p.Lines = append(p.Lines, interruptsLine(p.Interrupts))
	}
}

// convert begins the update that the check of an update run found, by a switch of
// kind.
func (m *Part) convert(w *choice.Conversion, kind string) {
	r := m.run
	if r == nil || r.p.State != runChecking {
		return // cancelled meanwhile
	}
	v := w.Target.Version
	r.w, r.kind, r.p.To, r.p.State = w, kind, v, runGoing
	m.next = ""
	m.changed()
	if m.otherSwitch() {
		return
	}
	switch w.Code {
	case "":
	case choice.DataTooOld:
		m.fail(w.Code, "nestbox %s does not convert the data of %s. Update to %s first.", v, m.c.Version(), w.Target.Info.ConvertsFrom)
		return
	default:
		m.fail(w.Code, "The way to nestbox %s goes by a release that was refused (%s).", v, w.Code)
		return
	}
	if m.c.Facts().Switching() == nil { // else one waits for idle folders: its journal stays until this takes its place
		if err := m.begin(v, switchlog.StageFetch, kind, &r.by); err != nil {
			m.notWritten(err)
			return
		}
	}
	m.stand(v, r.by, r.p.Begun)
	core.Go(m.c, "nestbox.prepare", 0, m.prepareIn(r), prepare, func(got prepared, err error) {
		if m.run != r || r.p.State != runGoing {
			return // cancelled meanwhile
		}
		if err != nil {
			m.prepareFailed(err)
			return
		}
		m.placed(v, got.sha)
		r.p.Extensions, r.ready = nil, true
		for _, x := range got.rests {
			r.p.Extensions = append(r.p.Extensions, x.Extension)
		}
		for _, x := range got.rests {
			m.tell(x.Line(v))
		}
		if err := m.stage(switchlog.StageCheck); err != nil {
			m.notWritten(err)
			return
		}
		m.goOn()
	})
}

func (m *Part) prepareIn(r *run) prepareIn {
	in := prepareIn{checkIn: m.workIn(), ctx: r.ctx, w: r.w, sys: m.sys}
	if r.kind == switchlog.KindConversion { // the data is copied, and that Claude Code stays with it
		in.set, in.claude = m.setSize, m.c.Facts().ClaudeInUse()
	}
	return in
}

// notWritten ends the run whose journal could not be written, or is another switch's
// by now.
func (m *Part) notWritten(err error) {
	if errors.Is(err, errOther) && m.otherSwitch() {
		return
	}
	m.fail(switchlog.CodeNotRecorded, "nestbox %s was not switched to: %s.", m.run.p.To, oneLine(err.Error()))
}

func (m *Part) prepareFailed(err error) {
	var ref *releases.RefusedError
	var space *placing.NoSpace
	v := m.run.p.To
	switch {
	case errors.As(err, &space):
		need, free := space.Figures()
		m.fail(switchlog.CodeNoSpace, "nestbox %s needs %s free to update, and %s are free.", v, need, free)
	case errors.As(err, &ref):
		m.refused(ref)
		m.st.Outcome, m.st.Reason, m.st.Found = api.OutcomeRefused, ref.Reason, ref.Version
		m.endWaiting() // it is no longer one to update to
		m.saveState()
		m.fail(ref.Reason, "nestbox %s was refused (%s).", ref.Version, ref.Reason)
	default:
		code := codeFetchFailure
		if errors.Is(err, syscall.ENOSPC) {
			code = switchlog.CodeNoSpace
		}
		m.fail(code, "nestbox %s could not be fetched: %s.", v, oneLine(err.Error()))
	}
}

// goOn takes the prepared update as far as it can go now. Every change of
// what it waits for calls it again.
func (m *Part) goOn() {
	r := m.run
	if !m.going() || !r.ready || r.claudeAsked || r.handing || m.c.Facts().Keeper().State != facts.KeeperRunning {
		return
	}
	low, used := r.w.Target.Info.ClaudeMinimum, m.c.Facts().ClaudeInUse()
	needs := low != "" && releases.ValidVersion(used) && releases.Compare(used, low) < 0
	if job := m.jobBefore(); job != "" && !(needs && job == jobs.Switch) { // else the one that is judged may be what it needs
		m.tell("Waiting for " + api.JobEnd(job) + ".")
		if w := m.up; w != nil && (w.j.WaitingFor == nil || w.j.WaitingFor.What != job) {
			m.waitsFor(job)
		}
		return
	}
	if r.kind == switchlog.KindRolling && !needs && m.claude.Fetching() {
		return // it comes along, and says when it is there or cannot come
	}
	if m.up != nil && m.up.j.WaitingFor != nil { // the job has ended
		if err := m.rewrite(func(j *switchlog.Journal) { j.WaitingFor = nil }); err != nil {
			m.notWritten(err)
			return
		}
	}
	if m.otherSwitch() {
		return
	}
	if needs {
		m.tell(fmt.Sprintf("Updating Claude Code first: nestbox %s needs %s or newer.", r.p.To, low))
		r.claudeAsked = true
		m.claude.Want(low, &r.by, func() {
			if m.run == r && r.p.State == runGoing {
				m.beginStops(true)
			}
		}, func(why string) { m.claudeCame(r, low, why) })
		return
	}
	m.lastLook()
}

// claudeCame goes on once a new enough Claude Code is in use, or ends the
// update when there is none.
func (m *Part) claudeCame(r *run, low, why string) {
	if m.run != r || r.p.State != runGoing {
		return
	}
	r.claudeAsked = false
	if why != "" {
		m.fail(codeClaudeMinimum, "nestbox %s needs Claude Code %s or newer: %s.", r.p.To, low, why)
		return
	}
	m.goOn()
}

// otherSwitch ends the run when a switch of nestbox is under way already, or
// when that cannot be told for now: its journal is not written over.
func (m *Part) otherSwitch() bool {
	if m.up != nil && !m.up.run {
		m.leave() // an update by itself gives way
	}
	m.putBack()
	path := m.c.Layout().SwitchJournal()
	if _, err := switchlog.Read(path); switchlog.ForNow(err) {
		m.fail(switchlog.CodeNotRecorded, "nestbox %s was not switched to: %s.", m.run.p.To, oneLine(err.Error()))
		return true
	}
	j := switchlog.Current(path)
	if j == nil || m.up != nil && m.up.j.ID == j.ID || j.WaitsIdle() { // the keeper gives the place of one that waits to this
		return false
	}
	settle := j.ToSettle()
	if m.unsent > 0 || m.unsentOut { // this warden sends it
		settle = ""
	}
	m.fail(switchlog.CodeRunning, "Another switch, to nestbox %s, is under way (%s)%s.", j.To, j.Stage, settle)
	return true
}

// beginStops comes before the first step that stops a service: from here on
// the update cannot be cancelled. The folders in which a turn runs are named: all of
// them where Claude Code is switched first, which restarts every service, else those that
// the switch of nestbox reaches.
func (m *Part) beginStops(all bool) {
	p := &m.run.p
	if p.Begun {
		return
	}
	p.Begun, p.Interrupts = true, m.working(all)
	for _, folder := range m.claude.Interrupted() {
		if !slices.Contains(p.Interrupts, folder) {
			p.Interrupts = append(p.Interrupts, folder)
		}
	}
	m.stand(p.To, m.run.by, true)
	if len(p.Interrupts) > 0 {
		m.tell(interruptsLine(p.Interrupts))
	}
}

func interruptsLine(folders []string) string {
	return "Working now and interrupted by the update: " + strings.Join(folders, ", ") + "."
}

// working are the folders in whose service a turn runs; without all only those whose
// server the keeper holds, which is what a switch of nestbox ends.
func (m *Part) working(all bool) []string {
	f := m.c.Facts()
	var out []string
	for _, folder := range f.Folders() {
		s, ok := m.c.Servers().State(folder)
		if en, _ := f.Enabled(folder); en && ok && s.State == ipc.StateRunning && (all || m.c.Servers().OfKeeper(folder)) && f.Busy(ipc.Folder(folder)) {
			out = append(out, folder)
		}
	}
	return out
}

// lastLook looks at the free disk once more, now that everything is fetched,
// and then hands the switch over.
func (m *Part) lastLook() {
	r := m.run
	r.handing = true
	core.Go(m.c, "nestbox.space", 0, m.prepareIn(r), func(_ context.Context, in prepareIn) (struct{}, error) {
		return struct{}{}, in.disk().Space(nil)
	}, func(_ struct{}, err error) {
		if m.run != r || r.p.State != runGoing {
			return
		}
		r.handing = false
		switch {
		case err != nil:
			m.prepareFailed(err)
		case m.jobBefore() != "":
			m.goOn()
		default:
			m.handOver()
		}
	})
}

// handOver writes the stage that the keeper begins with, without a driver, and sends
// the keeper to it.
func (m *Part) handOver() {
	r := m.run
	if m.otherSwitch() {
		return
	}
	m.beginStops(m.claude.Comes() != nil) // its rollout restarts every service
	r.handing = true
	m.dropStanding()
	ready := func(j *switchlog.Journal) {
		now := m.c.Now()
		j.Driver, j.Extensions = nil, r.p.Extensions
		if r.kind == switchlog.KindRolling {
			j.Claude = m.comesAlong(r.kind)
			j.Begin(switchlog.StageWarden, now)
			return
		}
		j.Set = switchlog.NewSet(now, j.From)
		for _, c := range r.w.ByWay {
			j.ByWay = append(j.ByWay, c.Version)
		}
		j.Begin(switchlog.StageBackup, now)
	}
	err := error(nil)
	if m.up != nil {
		err = m.rewrite(ready)
	} else if err = m.setAsideUnread(); err == nil { // in the place of one that waits for idle folders
		j := m.newJournal(r.p.To, switchlog.StageCheck, r.kind, &r.by)
		ready(j)
		err = m.write(j, nil)
	}
	if err != nil {
		m.notWritten(err)
		return
	}
	m.up.sent = true
	j := m.up.j
	m.tellJobs()
	m.c.Log().Info("nestbox.convert", "the switch is handed to the keeper", "version", j.To, "switch", j.ID)
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeSwitch, CID: j.ID, Journal: m.c.Layout().SwitchJournal()}, func(a ipc.Message) {
		m.up = nil
		defer m.tellJobs()
		if !a.Refused() {
			m.handed(j.To)
			return
		}
		m.fail(m.switchRefused(j, a), "nestbox %s was not switched to: %s.", j.To, oneLine(a.Error))
	})
}

// setAsideUnread keeps a journal that says nothing readable, damaged or of a
// later form, under another name.
func (m *Part) setAsideUnread() error {
	lay := m.c.Layout()
	_, err := switchlog.Read(lay.SwitchJournal())
	if err == nil {
		return nil
	}
	kept, _, aside := switchlog.SetAside(lay)
	if aside != nil {
		return aside
	}
	m.c.Log().WarnErr("nestbox.convert", err, "the journal of the last switch cannot be read; it is moved aside", "kept", kept)
	return nil
}

// switchRefused writes the keeper's refusal into the journal, by which it is
// told (switchEnded), and gives its code.
func (m *Part) switchRefused(j *switchlog.Journal, a ipc.Message) string {
	code := switchCode(a)
	if code == "" {
		code = codeKeeperRefused
	}
	if !m.stillMine(j) {
		// Another switch waits for idle folders, whose journal the keeper has put
		// back: it stays, and the refusal is only told.
		m.c.Services().ReadSwitch()
		return code
	}
	j = j.Clone()
	j.End(switchlog.OutcomeFailed, code, a.Error, m.c.Now())
	m.noteSwitch(switchlog.NoteEnd(m.c.Layout(), m.c.Clock(), j))
	path := m.c.Layout().SwitchJournal()
	if err := switchlog.Write(path, j); err != nil {
		// Without its end the switch would be begun by a later warden or keeper.
		m.c.Log().WarnErr("nestbox.convert", err, "the keeper's refusal could not be written into the journal, which is removed")
		if err := os.Remove(path); err != nil {
			m.c.Log().WarnErr("nestbox.convert", err, "the journal of a refused switch could not be removed")
		}
		m.c.Services().ReadSwitch()
		m.switchEnded(j)
		return code
	}
	m.c.Services().ReadSwitch()
	return code
}

// unsentSwitch is the switch of an update that an earlier warden wrote down and
// did not send: at its first stage, and taken by nobody. nil when there is none.
func (m *Part) unsentSwitch() *switchlog.Journal {
	j := m.c.Facts().Switch()
	if !j.UnderWay() || m.c.Facts().Switching() != nil || j.Driver != nil {
		return nil
	}
	switch {
	case j.Kind == switchlog.KindConversion && j.Caller == switchlog.CallerUpdate && j.Stage == switchlog.StageBackup:
	case j.Kind == switchlog.KindRolling && j.Caller != switchlog.CallerInstall && j.Stage == switchlog.StageWarden:
	default:
		return nil
	}
	return j
}

// sendUnsent sends the keeper such a switch. While something stands before it,
// the keeper's next message brings it here
// again.
func (m *Part) sendUnsent() {
	if m.unsent == 0 || m.unsentOut || m.jobBefore() != "" {
		return
	}
	j := m.unsentSwitch()
	if j == nil {
		m.unsent = 0
		return
	}
	if j.Caller == switchlog.CallerAutomatic && m.off() { // turned off since
		m.unsent = 0
		j = j.Clone()
		j.End(switchlog.OutcomeFailed, switchlog.CodeCancelled, "", m.c.Now())
		m.noteSwitch(switchlog.NoteEnd(m.c.Layout(), m.c.Clock(), j))
		if err := switchlog.Write(m.c.Layout().SwitchJournal(), j); err != nil {
			m.c.Log().WarnErr("nestbox.upgrade", logx.Code(err, switchlog.CodeNotRecorded), "the end of an update that nobody took could not be written down")
		}
		m.c.Services().ReadSwitch()
		return
	}
	m.unsent, m.unsentOut = m.unsent-1, true
	m.c.Log().Info("nestbox.convert", "a switch that no one drives is sent to the keeper", "version", j.To, "switch", j.ID)
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeSwitch, CID: j.ID, Journal: m.c.Layout().SwitchJournal()}, func(a ipc.Message) {
		m.unsentOut = false
		if a.Code == switchlog.CodeRunning && m.unsent > 0 {
			return
		}
		m.unsent = 0
		if a.Refused() {
			m.switchRefused(j, a)
		}
	})
}

// cancelRun ends the update that was asked for while nothing was stopped for
// it.
func (m *Part) cancelRun(call *core.Call) {
	r := m.run
	if r == nil || r.p.Begun || r.p.State != runChecking && r.p.State != runGoing {
		call.Reply(CancelReply{})
		return
	}
	m.abandonCheck()
	m.end(outcomeCancelled, switchlog.CodeCancelled, "")
	call.Reply(CancelReply{Cancelled: true})
}

// abandonCheck has the check that only the run waits for count for nothing.
func (m *Part) abandonCheck() {
	r := m.checkingRun()
	if r == nil {
		return
	}
	m.asked = nil
	switch {
	case !r.own:
	case m.checking:
		m.abandoned = true
	case m.checkHeld:
		m.checkHeld = false
		m.scheduleCheck()
	}
}

// trimStop is a sentence without its last stop, to go on after.
func trimStop(s string) string { return strings.TrimSuffix(strings.TrimSpace(s), ".") }

// oneLine folds the line breaks of another program's words.
func oneLine(s string) string { return trimStop(strings.Join(strings.Fields(s), " ")) }
