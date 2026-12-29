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
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/choice"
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
	// switchTries is how often a keeper that says another switch or a trial
	// is under way is asked again.
	switchTries = 3
)

// run is one update that the user asked for, from its check on. Of a
// conversion it drives what comes before the switch, which the keeper then
// carries out: the executables and the extensions' check (prepare), what the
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
	ready        bool // everything is fetched and judged
	claudeAsked  bool // the Claude Code it needs was asked for
	handing      bool // the last look before the switch is under way, or the keeper has the switch
	asksHealth   bool // the keeper's next answer to a health request is awaited
	siteTries    int  // how often the site was read in vain after a restart
	keeperTries  int  // how often the keeper was asked for the switch in vain
	ended        time.Time
}

// follower is a request that waits for something new.
type follower struct {
	call  *core.Call
	after int
	timer *core.Timer
}

func (m *Module) newRun(by switchlog.Asker) *run {
	m.dropped = ""
	r := &run{by: by, p: Progress{State: runChecking}}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	m.run = r
	m.changed()
	return r
}

// going says whether a conversion is being prepared.
func (m *Module) going() bool { return m.run != nil && m.run.p.State == runGoing }

// stage names how far the preparation of a conversion is, as a switch's journal
// names it.
func (r *run) stage() string {
	if r.ready {
		return switchlog.StageCheck
	}
	return switchlog.StageFetch
}

// resuming says whether an update that an earlier warden had begun is being
// taken up again: the site is read for it alone, a few times.
func (m *Module) resuming() bool { r := m.checkingRun(); return r != nil && r.resumed }

// checkingRun is the run that waits to learn which update there is; nil when
// none does.
func (m *Module) checkingRun() *run {
	if m.run == nil || m.run.p.State != runChecking {
		return nil
	}
	return m.run
}

// askedBy is who sends the request, as a switch's journal names them.
func (m *Module) askedBy(r *core.UpdateRequest) switchlog.Asker {
	c := r.Caller
	switch {
	case r.Unattended:
		return switchlog.Asker{Type: switchlog.AskedByProgram}
	case c.Class != decl.ToolProcess:
		return switchlog.Asker{Type: switchlog.AskedByTerminal}
	}
	by := switchlog.Asker{Type: switchlog.AskedBySession, Folder: c.Folder, Session: c.Session}
	if s, ok := m.c.Facts().Session(c.Session); ok {
		by.Address = s.Address
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		all, err := core.Sessions(m.c, tx)
		for _, s := range all {
			if s.ID != c.Session {
				continue
			}
			if s.LocalID != "" {
				by.Session = s.LocalID
			}
			if by.Address == "" {
				by.Address = s.Address
			}
		}
		return err
	})
	if err != nil && !errors.Is(err, core.ErrNoReader) {
		m.c.Log().WarnErr("selfupdate.asked", err, "the session that asked for an update could not be looked up")
	}
	return by
}

// changed counts a change of the run and answers who waits for one.
func (m *Module) changed() {
	m.seq++
	m.run.p.Seq = m.seq
	waiting := m.followers
	m.followers = nil
	for _, f := range waiting {
		f.timer.Stop()
		f.call.Reply(m.progress())
	}
}

func (m *Module) progress() Progress {
	var p Progress
	switch {
	case m.run != nil:
		p = m.run.p
	case m.st.ForcedBy != "" && m.st.Opts.Now: // it goes on at the keeper's hello
		p = Progress{State: runChecking, Begun: true, To: m.st.Forced}
	}
	p.Lines = append([]string{}, p.Lines...)
	p.Extensions = append([]switchlog.Extension{}, p.Extensions...)
	p.Interrupts = append([]string{}, p.Interrupts...)
	return p
}

// follow answers where the update stands once that is not what the caller
// has seen, or after followWait.
func (m *Module) follow(call *core.Call) {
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
	f.timer = m.c.At(m.c.Now().Add(followWait), core.Act, "selfupdate.follow", func() {
		m.followers = slices.DeleteFunc(m.followers, func(x *follower) bool { return x == f })
		call.Reply(m.progress())
	})
	m.followers = append(m.followers, f)
}

// tell adds a line to what is told of the run; the line told last is not
// told again.
func (m *Module) tell(line string) {
	p := &m.run.p
	if n := len(p.Lines); n > 0 && p.Lines[n-1] == line {
		return
	}
	p.Lines = append(p.Lines, line)
	m.changed()
}

// end ends the run; code and text say why it failed.
func (m *Module) end(outcome, code, text string) {
	r := m.run
	r.cancel()
	if r.claudeAsked {
		r.claudeAsked = false
		m.c.Notify(core.NotifyClaudeWanted, core.ClaudeWanted{})
	}
	r.p.State, r.p.Outcome, r.p.Code, r.p.Error = runEnded, outcome, code, text
	r.ended = m.c.Now()
	if outcome != outcomeStarted {
		r.handing = false
	}
	m.dropStanding()
	if outcome == outcomeFailed {
		m.c.Log().Warn("selfupdate.convert", code, "an update that needs a conversion did not come to its switch", "version", r.p.To, "error", text)
	} else {
		m.c.Log().Info("selfupdate.convert", "an update that needs a conversion ended", "version", r.p.To, "outcome", outcome)
	}
	m.changed()
}

func (m *Module) fail(code, format string, a ...any) {
	m.end(outcomeFailed, code, fmt.Sprintf(format, a...))
}

// resume takes up, at the keeper's hello, the conversion for which an earlier
// warden had begun to stop services, to the version it was given for. What
// that warden found is found again.
func (m *Module) resume() {
	if m.st.ForcedBy == "" || m.run != nil || m.src == nil || m.platform() {
		return
	}
	r := m.newRun(m.standing().asker())
	r.resumed, r.own, r.p.Begun, r.p.To = true, true, m.st.Opts.Now, m.st.Forced
	m.c.Log().Info("selfupdate.convert", "an update begun before the warden's restart goes on", "version", m.st.Forced)
	m.findAgain(r)
}

// findAgain reads what the site says of the version that r was begun for, a
// few times while the site is not reached.
func (m *Module) findAgain(r *run) {
	if m.run != r || r.p.State != runChecking {
		return
	}
	again := func() {
		m.c.At(m.c.Now().Add(resumeAgain), core.Act, "selfupdate.resume", func() { m.findAgain(r) })
	}
	if m.checking {
		again()
		return
	}
	m.checking = true
	in := m.checkIn(true)
	in.Want = r.p.To
	core.Go(m.c, "selfupdate.resume", 0, in, runCheck, func(out checkOut, err error) {
		m.checking = false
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
func (m *Module) failAgain(code, format string, a ...any) {
	m.fail(code, format, a...)
	m.hurryAsked()
	m.asked = nil
}

// handed ends the run whose update now goes on without the command. The last
// line and the end come in one answer, since the keeper ends this warden at
// once.
func (m *Module) handed(v string) {
	m.run.p.Lines = append(m.run.p.Lines,
		fmt.Sprintf("nestbox updates to %s now and goes on without this command. Run 'nestbox version' to see which version runs.", v))
	m.end(outcomeStarted, "", "")
}

// kindKnown tells the run what its check found, as soon as that is known and
// before any executable is fetched. Without a conversion, the options of the
// update run now also reach the update this version is still in; until here
// nothing that stops a service went out for it.
func (m *Module) kindKnown(out checkOut, err error) {
	r := m.checkingRun()
	switch {
	case r == nil:
	case err != nil:
		defer m.hurryAsked()
		m.fail(codeCheckFailure, "The check for a new nestbox failed: %s.", oneLine(err.Error()))
	case out.Waiting != nil: // convert
	case r.resumed && out.Refused != nil:
		m.fail(out.Refused.Reason, "nestbox %s was refused (%s).", out.Refused.Version, out.Refused.Reason)
	case r.resumed && out.Take != nil:
		// Now that the keeper is of this version, the release needs no
		// conversion.
		m.handed(out.Take.Version)
	default:
		m.settleNone()
	}
}

// settleNone ends the run that turned out to need no conversion.
func (m *Module) settleNone() {
	m.run.p.State = runNone
	m.dropStanding()
	m.changed()
	m.hurryAsked()
}

func (m *Module) hurryAsked() {
	if m.asked != nil {
		m.hurryWaiting(*m.asked)
	}
}

// convert begins the conversion that the check of an update run found.
func (m *Module) convert(w *choice.Conversion) {
	r := m.run
	if r == nil || r.p.State != runChecking {
		return // cancelled meanwhile
	}
	v := w.Target.Version
	r.w, r.p.To, r.p.State = w, v, runGoing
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
	m.stand(v, r.by, r.p.Begun)
	core.Go(m.c, "selfupdate.prepare", 0, m.prepareIn(r), prepare, func(rests []resting, err error) {
		if m.run != r || r.p.State != runGoing {
			return // cancelled meanwhile
		}
		if err != nil {
			m.prepareFailed(err)
			return
		}
		r.p.Extensions, r.ready = nil, true
		for _, x := range rests {
			r.p.Extensions = append(r.p.Extensions, x.Extension)
		}
		for _, x := range rests {
			m.tell(x.line(v))
		}
		m.goOn()
	})
}

func (m *Module) prepareIn(r *run) prepareIn {
	return prepareIn{checkIn: m.workIn(), ctx: r.ctx, w: r.w, sys: m.sys, set: m.setSize, claude: m.c.Facts().ClaudeInUse()}
}

func (m *Module) prepareFailed(err error) {
	var ref *releases.RefusedError
	var space *noSpace
	v := m.run.p.To
	switch {
	case errors.As(err, &space):
		need, free := space.figures()
		m.fail(switchlog.CodeNoSpace, "nestbox %s needs %s free to update, and %s are free.", v, need, free)
	case errors.As(err, &ref):
		m.refused(ref)
		m.fail(ref.Reason, "nestbox %s was refused (%s).", ref.Version, ref.Reason)
	default:
		code := codeFetchFailure
		if errors.Is(err, syscall.ENOSPC) {
			code = switchlog.CodeNoSpace
		}
		m.fail(code, "nestbox %s could not be fetched: %s.", v, oneLine(err.Error()))
	}
}

// goOn takes the prepared conversion as far as it can go now. Every change of
// what it waits for calls it again.
func (m *Module) goOn() {
	r, k, v := m.run, m.c.Facts().Keeper(), m.c.Version()
	if !m.going() || !r.ready || r.claudeAsked || r.handing || r.asksHealth || k.State != facts.KeeperRunning {
		return
	}
	if job := m.jobUnderWay(); job != "" {
		if t := k.Trial; job == core.JobSwitch && t != nil && t.Stable && t.Version == v {
			return // it is over as soon as the keeper sees that bin/nestbox has moved
		}
		m.tell("Waiting for " + api.JobEnd(job) + ".")
		return
	}
	if m.otherSwitch() {
		return
	}
	low, used := r.w.Target.Info.ClaudeMinimum, m.c.Facts().ClaudeInUse()
	if low != "" && releases.ValidVersion(used) && releases.Compare(used, low) < 0 {
		m.tell(fmt.Sprintf("Updating Claude Code first: nestbox %s needs %s or newer.", r.p.To, low))
		r.claudeAsked = true
		m.c.Notify(core.NotifyClaudeWanted, core.ClaudeWanted{Minimum: low, Begin: func() {
			if m.run == r && r.p.State == runGoing {
				m.beginStops(true)
			}
		}, Done: func(why string) { m.claudeCame(r, low, why) }})
		return
	}
	m.lastLook()
}

// claudeCame goes on once a new enough Claude Code is in use, or ends the
// update when there is none.
func (m *Module) claudeCame(r *run, low, why string) {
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
func (m *Module) otherSwitch() bool {
	path := m.c.Layout().SwitchJournal()
	if _, err := switchlog.Read(path); switchlog.ForNow(err) {
		m.fail(switchlog.CodeNotRecorded, "nestbox %s was not switched to: %s.", m.run.p.To, oneLine(err.Error()))
		return true
	}
	j := switchlog.Current(path)
	if j == nil {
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
func (m *Module) beginStops(all bool) {
	p := &m.run.p
	if p.Begun {
		return
	}
	p.Begun, p.Interrupts = true, m.working(all)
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
func (m *Module) working(all bool) []string {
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
func (m *Module) lastLook() {
	r := m.run
	r.handing = true
	core.Go(m.c, "selfupdate.space", 0, m.prepareIn(r), func(_ context.Context, in prepareIn) (struct{}, error) {
		return struct{}{}, in.space(nil)
	}, func(_ struct{}, err error) {
		if m.run != r || r.p.State != runGoing {
			return
		}
		r.handing = false
		switch {
		case err != nil:
			m.prepareFailed(err)
		case m.jobUnderWay() != "":
			m.goOn()
		default:
			m.handOver()
		}
	})
}

// handOver writes the journal of the switch, without a driver, and sends the
// keeper to it.
func (m *Module) handOver() {
	r, path := m.run, m.c.Layout().SwitchJournal()
	if m.otherSwitch() {
		return
	}
	m.beginStops(false)
	r.handing = true
	m.dropStanding()
	now, from := m.c.Now(), m.c.Version()
	by := r.by
	j := &switchlog.Journal{ID: switchlog.NewID(now, r.p.To), Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: from,
		To: r.p.To, OnFailure: switchlog.OnFailureReturn, Set: switchlog.NewSet(now, from), Extensions: r.p.Extensions, AskedBy: &by}
	for _, c := range r.w.ByWay {
		j.ByWay = append(j.ByWay, c.Version)
	}
	j.Begin(switchlog.StageBackup, now)
	err := m.setAsideUnread()
	if err == nil {
		err = switchlog.Write(path, j)
	}
	if err != nil {
		m.fail(switchlog.CodeNotRecorded, "nestbox %s was not switched to: %s.", r.p.To, oneLine(err.Error()))
		return
	}
	m.c.Services().ReadSwitch()
	m.c.Log().Info("selfupdate.convert", "the switch is handed to the keeper", "version", r.p.To, "switch", j.ID)
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeSwitch, CID: j.ID, Journal: path}, func(a ipc.Message) {
		if !a.Refused() {
			m.handed(r.p.To)
			return
		}
		if r.keeperTries++; a.Code == switchlog.CodeRunning && r.keeperTries < switchTries && os.Remove(path) == nil {
			// A keeper counts itself on trial a little longer than it
			// says so: its next answer to a health request tells.
			m.c.Services().ReadSwitch()
			m.stand(r.p.To, r.by, true)
			r.handing, r.asksHealth = false, true
			m.askHealth()
			return
		}
		m.fail(m.switchRefused(j, a), "nestbox %s was not switched to: %s.", r.p.To, oneLine(a.Error))
	})
}

// setAsideUnread keeps a journal that says nothing readable, damaged or of a
// later form, under another name.
func (m *Module) setAsideUnread() error {
	lay := m.c.Layout()
	_, err := switchlog.Read(lay.SwitchJournal())
	if err == nil {
		return nil
	}
	kept, _, aside := switchlog.SetAside(lay)
	if aside != nil {
		return aside
	}
	m.c.Log().WarnErr("selfupdate.convert", err, "the journal of the last switch cannot be read; it is moved aside", "kept", kept)
	return nil
}

func (m *Module) askHealth() { m.c.Services().Keeper(ipc.Message{Type: ipc.TypeHealth}, nil) }

// switchRefused writes the keeper's refusal into the journal, by which it is
// told (switchEnded), and gives its code.
func (m *Module) switchRefused(j *switchlog.Journal, a ipc.Message) string {
	code := switchCode(a)
	if code == "" {
		code = codeKeeperRefused
	}
	j = j.Clone()
	j.End(switchlog.OutcomeFailed, code, a.Error, m.c.Now())
	path := m.c.Layout().SwitchJournal()
	if err := switchlog.Write(path, j); err != nil {
		// Without its end the switch would be begun by a later warden or keeper.
		m.c.Log().WarnErr("selfupdate.convert", err, "the keeper's refusal could not be written into the journal, which is removed")
		if err := os.Remove(path); err != nil {
			m.c.Log().WarnErr("selfupdate.convert", err, "the journal of a refused switch could not be removed")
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
func (m *Module) unsentSwitch() *switchlog.Journal {
	j := m.c.Facts().Switch()
	if !j.UnderWay() || m.c.Facts().Switching() != nil || j.Caller != switchlog.CallerUpdate || j.Kind != switchlog.KindConversion ||
		j.Stage != switchlog.StageBackup || j.Driver != nil {
		return nil
	}
	return j
}

// sendUnsent sends the keeper such a switch. While something stands before it,
// or the keeper is still on trial, the keeper's next message brings it here
// again.
func (m *Module) sendUnsent() {
	if m.unsent == 0 || m.unsentOut || m.jobUnderWay() != "" {
		return
	}
	j := m.unsentSwitch()
	if j == nil {
		m.unsent = 0
		return
	}
	m.unsent, m.unsentOut = m.unsent-1, true
	m.c.Log().Info("selfupdate.convert", "a switch that no one drives is sent to the keeper", "version", j.To, "switch", j.ID)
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
func (m *Module) cancelRun(call *core.Call) {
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
func (m *Module) abandonCheck() {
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
