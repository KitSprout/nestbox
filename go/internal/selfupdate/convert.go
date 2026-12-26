package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/switching"
)

// followWait is how long a request that follows an update waits for something
// new before it is answered with the state it knows.
const followWait = 10 * time.Second

// Codes of a conversion that did not come to its switch, beside those of a
// refused release and of a switch.
const (
	codeClaudeMinimum = "claude_minimum" // no Claude Code as new as the release needs
	codeCheckFailure  = "check_failed"   // the site was not reached or not read
	codeFetchFailure  = "fetch_failed"   // an executable could not be fetched or placed
	codeKeeperFailure = "keeper_refused" // the keeper did not take this version
)

// run is one update that the user asked for, from its check on. Of a
// conversion it drives what comes before the switch, which the keeper then
// carries out: the executables and the extensions' check (prepare), what the
// switch would cut short, the Claude Code and the keeper it needs (goOn), and
// the journal (handOver). It ends with the switch handed on, a failure or a
// cancel; a restart of the warden takes it up again (resume).
type run struct {
	by switching.AskedBy
	p  Progress
	// own says that the check under way was begun for it, resumed that an
	// earlier warden began it.
	own, resumed bool
	ctx          context.Context // ends with it, and so do its workers
	cancel       context.CancelFunc
	w            *conversion
	ready        bool // everything is fetched and judged
	claudeAsked  bool // the Claude Code it needs was asked for
	bringing     bool // the keeper was asked to take this version
	handing      bool // the last look before the switch, or the switch, is under way
}

// follower is a request that waits for something new.
type follower struct {
	call  *core.Call
	after int
	timer *core.Timer
}

func (m *Module) newRun(by switching.AskedBy) *run {
	r := &run{by: by, p: Progress{State: runChecking}}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	m.run = r
	m.changed()
	return r
}

// going says whether a conversion is being prepared.
func (m *Module) going() bool { return m.run != nil && m.run.p.State == runGoing }

// checkingRun is the run that waits to learn which update there is; nil when
// none does.
func (m *Module) checkingRun() *run {
	if m.run == nil || m.run.p.State != runChecking {
		return nil
	}
	return m.run
}

// askedBy is who sends the request, as a switch's journal names them.
func (m *Module) askedBy(c core.Caller) switching.AskedBy {
	if c.Class != decl.ToolProcess {
		return switching.AskedBy{Type: switching.AskedTerminal}
	}
	by := switching.AskedBy{Type: switching.AskedSession, Folder: c.Folder, Session: c.Session}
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
	if m.run == nil {
		return Progress{Lines: []string{}, Extensions: []switching.Extension{}, Interrupts: []string{}}
	}
	p := m.run.p
	p.Lines = append([]string{}, p.Lines...)
	p.Extensions = append([]switching.Extension{}, p.Extensions...)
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
	r.p.State, r.p.Outcome, r.p.Code, r.p.Error = runEnded, outcome, code, text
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

// stand keeps the update in the database, so that a warden started again
// goes on with it; dropStanding ends that. It is dropped before the switch
// begins: the data put back after a switch that failed must not begin it
// again.
func (m *Module) stand(v string, by switching.AskedBy, begun bool) {
	b, _ := json.Marshal(by) // texts always encode
	m.st.Forced, m.st.Opts, m.st.ForcedBy = v, coredecl.UpdateArgs{Now: begun}, string(b)
	m.saveState()
}

func (m *Module) dropStanding() {
	if m.st.ForcedBy != "" {
		m.st.Forced, m.st.Opts, m.st.ForcedBy = "", coredecl.UpdateArgs{}, ""
		m.saveState()
	}
}

// resume takes up, at the keeper's hello, the conversion that an earlier
// warden was preparing. What it found is found again.
func (m *Module) resume() {
	if m.st.ForcedBy == "" || m.run != nil || m.src == nil || m.platform() {
		return
	}
	if releases.Compare(m.st.Forced, m.c.Version()) <= 0 {
		m.dropStanding()
		return
	}
	by := switching.AskedBy{Type: switching.AskedTerminal}
	if err := json.Unmarshal([]byte(m.st.ForcedBy), &by); err != nil {
		m.c.Log().WarnErr("selfupdate.convert", err, "who asked for the update cannot be read")
	}
	r := m.newRun(by)
	r.resumed, r.p.Begun, r.p.To = true, m.st.Opts.Now, m.st.Forced
	m.c.Log().Info("selfupdate.convert", "an update asked for before the warden's restart goes on", "version", m.st.Forced)
	if r.own = m.check(true); !r.own {
		m.askUpdate(coredecl.UpdateArgs{})
	}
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
// before any executable is fetched.
func (m *Module) kindKnown(out checkOut, err error) {
	r := m.checkingRun()
	switch {
	case r == nil:
	case err != nil:
		m.fail(codeCheckFailure, "The check for a new nestbox failed: %s.", oneLine(err.Error()))
	case out.Waiting != nil: // convert
	case r.resumed && out.Take != nil:
		// Now that the keeper is of this version, the release needs no
		// conversion.
		m.handed(out.Take.Version)
	default:
		r.p.State = runNone
		m.dropStanding()
		m.changed()
	}
}

// convert begins the conversion that the check of an update run found.
func (m *Module) convert(w *conversion) {
	r := m.run
	if r == nil || r.p.State != runChecking {
		return // cancelled meanwhile
	}
	v := w.Target.Version
	r.w, r.p.To, r.p.State = w, v, runGoing
	m.changed()
	switch w.Code {
	case "":
	case dataTooOld:
		m.fail(w.Code, "nestbox %s does not convert the data of %s. Update to %s first.", v, m.c.Version(), w.Target.Info.ConvertsFrom)
		return
	default:
		m.fail(w.Code, "The way to nestbox %s goes by a release that was refused (%s).", v, w.Code)
		return
	}
	m.stand(v, r.by, r.p.Begun)
	in := prepareIn{checkIn: m.workIn(), ctx: r.ctx, w: w, sys: m.sys, claude: m.c.Facts().ClaudeInUse()}
	core.Go(m.c, "selfupdate.prepare", 0, in, prepare, func(rests []switching.Extension, err error) {
		if m.run != r || r.p.State != runGoing {
			return // cancelled meanwhile
		}
		if err != nil {
			m.prepareFailed(err)
			return
		}
		r.p.Extensions, r.ready = rests, true
		for _, x := range rests {
			m.tell(fmt.Sprintf("%s rests until it is updated: %s. Then run 'nestbox extensions update %s'; nestbox updates it after the switch where a version is out.",
				strings.TrimSpace(x.Name+" "+x.Version), oneLine(strings.Join(x.Problems, "; ")), x.Name))
		}
		m.goOn()
	})
}

func (m *Module) prepareFailed(err error) {
	var ref *releases.RefusedError
	var space *noSpace
	v := m.run.p.To
	switch {
	case errors.As(err, &space):
		need, free := space.figures()
		m.fail(switching.CodeNoSpace, "nestbox %s needs %s free to update, and %s are free.", v, need, free)
	case errors.As(err, &ref):
		m.refused(ref)
		m.fail(ref.Reason, "nestbox %s was refused (%s).", ref.Version, ref.Reason)
	default:
		m.fail(codeFetchFailure, "nestbox %s could not be fetched: %s.", v, oneLine(err.Error()))
	}
}

// waitWords say what an update waits for.
var waitWords = map[string]string{waitsLogin: "the login renewal", waitsBackup: "the backup"}

// goOn takes the prepared conversion as far as it can go now. Every change of
// what it waits for calls it again.
func (m *Module) goOn() {
	r, k, v := m.run, m.c.Facts().Keeper(), m.c.Version()
	if !m.going() || !r.ready || r.claudeAsked || r.handing || r.bringing && m.keeperAsked || k.State != facts.KeeperRunning {
		return
	}
	switch w := m.standsBefore(); w {
	case "":
	case waitsSwitch:
		m.tell("Waiting for the update to " + v + " on trial to end.")
		return
	default:
		m.tell("Waiting for " + waitWords[w] + " to end.")
		return
	}
	low, used := r.w.Target.Info.ClaudeMinimum, m.c.Facts().ClaudeInUse()
	if low != "" && releases.ValidVersion(used) && releases.Compare(used, low) < 0 {
		m.beginStops()
		m.tell(fmt.Sprintf("Updating Claude Code first: nestbox %s needs %s or newer.", r.p.To, low))
		r.claudeAsked = true
		m.c.Notify(core.NotifyClaudeWanted, core.ClaudeWanted{Minimum: low, Done: func(why string) { m.claudeCame(r, low, why) }})
		return
	}
	if releases.ValidVersion(k.Version) && releases.ValidVersion(v) && releases.Compare(k.Version, v) < 0 {
		m.beginStops()
		m.tell("Bringing the keeper to " + v + " first; all services restart.")
		m.bringKeeper(k)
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

// bringKeeper has the keeper of an earlier version replaced by this one's at
// once and without a trial's time, also after an earlier trial that failed.
// It ends every service and this warden; the next one resumes the update.
func (m *Module) bringKeeper(k facts.KeeperInfo) {
	v := m.c.Version()
	if x := m.vers[v]; x != nil && x.State == stateBad {
		m.setVersion(v, statePlaced, "", "")
		m.keeperRetry = true
	}
	m.run.bringing = true
	m.keeperUpgrade(k, true)
}

// keeperFailed ends the update that brings the keeper to this version when
// that did not work.
func (m *Module) keeperFailed(code, why string) {
	if m.st.ForcedBy == "" || !m.st.Opts.Now || m.run == nil || m.run.p.State != runGoing && m.run.p.State != runChecking {
		return
	}
	m.abandonCheck()
	m.fail(code, "The keeper could not be brought to %s: %s.", m.c.Version(), oneLine(why))
}

// beginStops comes before the first step that stops a service: from here on
// the update cannot be cancelled. The folders in which a turn runs are named.
func (m *Module) beginStops() {
	p := &m.run.p
	if p.Begun {
		return
	}
	p.Begun, p.Interrupts = true, m.working()
	m.stand(p.To, m.run.by, true)
	if len(p.Interrupts) > 0 {
		m.tell(interruptsLine(p.Interrupts))
	}
}

func interruptsLine(folders []string) string {
	return "Working now and interrupted by the update: " + strings.Join(folders, ", ") + "."
}

// working are the folders in whose service a turn runs.
func (m *Module) working() []string {
	f := m.c.Facts()
	var out []string
	for _, folder := range f.Folders() {
		s, ok := f.Service(folder)
		if en, _ := f.Enabled(folder); en && ok && s.State == ipc.StateRunning && f.Busy(folder) {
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
	in := prepareIn{checkIn: m.workIn(), w: r.w, sys: m.sys, claude: m.c.Facts().ClaudeInUse()}
	core.Go(m.c, "selfupdate.space", 0, in, func(_ context.Context, in prepareIn) (struct{}, error) {
		return struct{}{}, in.space(nil)
	}, func(_ struct{}, err error) {
		if m.run != r || r.p.State != runGoing {
			return
		}
		r.handing = false
		switch {
		case err != nil:
			m.prepareFailed(err)
		case m.standsBefore() != "":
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
	if j, err := switching.Read(path); err == nil && j.Under() {
		m.fail(switching.CodeSwitchRunning, "Another switch, to nestbox %s, is under way (%s).", j.To, j.Stage)
		return
	}
	m.beginStops()
	r.handing = true
	m.dropStanding()
	now, from := m.c.Now(), m.c.Version()
	by := r.by
	j := &switching.Journal{Schema: switching.Schema, ID: switching.NewID(now, r.p.To), Caller: switching.CallerUpdate,
		Kind: switching.KindConversion, From: from, To: r.p.To, OnFailure: switching.OnFailureReturn, Set: switching.SetName(now, from),
		Extensions: r.p.Extensions, AskedBy: &by}
	for _, c := range r.w.ByWay {
		j.ByWay = append(j.ByWay, c.Version)
	}
	j.Begin(switching.StageBackup, now)
	if err := switching.Write(path, j); err != nil {
		m.fail(switching.CodeNotRecorded, "nestbox %s was not switched to: %s.", r.p.To, oneLine(err.Error()))
		return
	}
	m.c.Log().Info("selfupdate.convert", "the switch is handed to the keeper", "version", r.p.To, "switch", j.ID)
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeSwitch, Journal: path}, func(a ipc.Message) {
		if a.Error == "" {
			m.handed(r.p.To)
			return
		}
		code := refusalCode(a)
		j.End(switching.OutcomeFailed, code, a.Error, m.c.Now())
		if err := switching.Write(path, j); err != nil {
			m.c.Log().WarnErr("selfupdate.convert", err, "the keeper's refusal could not be written into the journal")
		}
		m.tellSwitch()
		m.fail(code, "nestbox %s was not switched to: %s.", r.p.To, oneLine(a.Error))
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
	m.end(outcomeCancelled, switching.CodeCancelled, "")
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

// workIn is what a worker of a conversion needs of the host.
func (m *Module) workIn() checkIn {
	return checkIn{src: m.src, lay: m.c.Layout(), running: m.c.Version(), clk: m.c.Clock(), readExe: m.readExe, checked: m.checked}
}

// trimStop is a sentence without its last stop, to go on after.
func trimStop(s string) string { return strings.TrimSuffix(strings.TrimSpace(s), ".") }

// oneLine folds the line breaks of another program's words.
func oneLine(s string) string { return trimStop(strings.Join(strings.Fields(s), " ")) }
