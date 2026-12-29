package nestbox

import (
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

// A switch of versions, driven by the keeper by its journal: the warden hands
// on the one that install has prepared, judges the first service on the new
// version (first.go) and tells how it ended. What the journal says is a fact of
// the core's (facts.FactSwitch).

// opSwitchBegin hands a prepared switch to the keeper; install alone asks for
// it, in a terminal or in a session.
const opSwitchBegin = "switch_begin"

// SwitchArgs are the arguments of switch_begin.
type SwitchArgs struct {
	Journal string `json:"journal"` // the absolute path of the journal
}

// SwitchReply is its answer, which holds nothing: that it is given says that
// the keeper took the switch over.
type SwitchReply struct{}

// jobBefore names a job of another module that the end of this warden would cut short, ""
// for none.
func (m *Part) jobBefore() string {
	if jobs := core.Jobs(m.c); len(jobs) > 0 {
		return jobs[0].Name
	}
	return ""
}

// onTrial says whether a new warden or keeper is on trial, or the keeper was asked for one:
// its end replaces this warden.
func (m *Part) onTrial() bool {
	k := m.c.Facts().Keeper()
	return k.KnownGoodWarden != "" && k.KnownGoodWarden != m.c.Version() || k.Trial != nil && k.Trial.Version == k.Version ||
		m.keeperAsked && !m.keeperRefused
}

// jobUnderWay names a job that the end of this warden would cut short, "" for
// none. A switch that the journal names is the keeper's to refuse.
func (m *Part) jobUnderWay() string {
	if job := m.jobBefore(); job != "" {
		return job
	}
	if m.c.Facts().Switching() == nil && m.onTrial() {
		return jobs.Switch
	}
	return ""
}

// jobs is the switch of nestbox under way that would cut another job short: not while it
// waits for idle folders, which lets one run.
func (m *Part) jobs() []jobs.Job {
	switch f := m.c.Facts(); {
	case m.handing():
		return []jobs.Job{{Name: jobs.Switch, Since: m.underWay().Since[m.underWay().Stage].Time}}
	case f.JobsWait():
		j := f.Switching()
		return []jobs.Job{{Name: jobs.Switch, Since: j.Since[j.Stage].Time}}
	case f.Switching() != nil:
	case f.Keeper().State == facts.KeeperUnknown: // it has not said yet whether this warden is on trial
		return []jobs.Job{{Name: jobs.Switch, Since: m.started}}
	case m.onTrial() && !(f.Keeper().Trial != nil && f.Keeper().Trial.Stable): // a stable one replaces nothing any more
		return []jobs.Job{{Name: jobs.Switch, Since: m.st.UpdatedAt}}
	}
	return nil
}

// tellJobs tells the other modules once a switch has begun or ended that they wait for.
func (m *Part) tellJobs() {
	if now := len(m.jobs()) > 0; now != m.jobTold {
		m.jobTold = now
		core.JobsChanged(m.c)
	}
}

// switchCode is the code with which the keeper refused the switch it was handed;
// "" when it did not come to judging it: it does not know the message, or was
// not reached.
func switchCode(r ipc.Message) string {
	if slices.Contains([]string{ipc.CodeUnknownMessage, ipc.CodeNoKeeper, ipc.CodeNotSent}, r.Code) {
		return ""
	}
	return r.Code
}

// switchBegin hands the journal's switch to the keeper and answers what the
// keeper answered. It judges nothing: install has checked the host.
func (m *Part) switchBegin(call *core.Call) {
	var a SwitchArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if job := m.jobUnderWay(); job != "" {
		call.Wait(job)
		return
	}
	call.Later()
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeSwitch, CID: call.CID, Journal: a.Journal}, func(r ipc.Message) {
		switch {
		case !r.Refused():
			call.Reply(nil)
		case switchCode(r) == "":
			call.Fail(&api.Error{Code: api.CodeUnknownOp, Exit: api.ExitError, Message: "The running keeper does not know a switch of versions: " + r.Error + "."})
		default:
			call.Fail(&api.Error{Code: r.Code, Exit: api.ExitError, Message: r.Error})
		}
	})
}

// switchChanged follows the journal: the end of a switch is told once, and what
// waited for it goes on.
func (m *Part) switchChanged() {
	m.lookAtFirst()
	if m.inStart() == nil {
		m.c.Services().StartRest() // whatever came of the first service
	}
	if m.brings() == nil {
		m.c.Resolve(codeKeeperDelayed, "", "")
	}
	m.noteTrial()
	if j := m.c.Facts().Switch(); j != nil && j.Result != nil && j.Kind != switchlog.KindClaude {
		m.switchEnded(j)
	}
}

// switchEnded takes note of how the switch j ended, once, and tells one that did
// not succeed.
func (m *Part) switchEnded(j *switchlog.Journal) {
	r, before := j.Result, m.st.LastSwitch
	noted := before != nil && before.ID == j.ID
	last := &items.Switch{ID: j.ID, From: j.From, To: j.To, Outcome: r.Outcome, Stage: r.Stage, Code: r.Code, Detail: r.Detail, At: r.At.Time, By: j.AskedBy}
	if r.Outcome == switchlog.OutcomeDone {
		v := m.c.Version()
		moved := j.To == v && j.From != v && j.From != "" && m.st.PreviousBin != j.From
		if moved {
			m.st.PreviousBin = j.From // the keeper moved the link
		}
		if moved || !noted {
			m.st.LastSwitch = last
			m.saveState()
			if j.To == v {
				m.ranThrough()
			}
			m.noteLeft(j)
		}
		if moved {
			m.c.Notify(core.NotifySweep, nil)
		}
		return
	}
	if noted {
		return
	}
	install := j.Caller == switchlog.CallerInstall
	returned := r.Outcome == switchlog.OutcomeReturned
	if j.Caller == switchlog.CallerAutomatic && !returned && r.Code != switchlog.CodeCancelled {
		m.automaticRefused(j, last)
		return
	}
	// An install that stays or was refused says so itself, and what the user
	// ended is no failure.
	if !returned && install || r.Code == switchlog.CodeCancelled {
		m.st.LastSwitch = last
		m.saveState()
		return
	}
	m.c.Log().Info("nestbox.switch", "a switch to another nestbox version did not succeed", "version", j.To, "outcome", r.Outcome,
		"stage", r.Stage, "why", r.Code, "detail", r.Detail)
	form := formSwitch
	switch {
	case install:
	case r.Outcome == switchlog.OutcomeFailed: // an update stays only where the keeper refused it
		form = formRefused
	case r.Code == switchlog.CodeCutOff:
		form = formCutOff
	case r.Code == switchlog.CodeNoSpace || r.Code == switchlog.CodeNotRecorded:
		form = formDisk
	}
	fields := map[string]string{"version": j.To, "stage": r.Stage, "code": r.Code, "detail": r.Detail}
	if form == formRefused {
		fields["from"], fields["detail"] = j.From, whyNot(r)
	}
	err := m.c.Tx(func(*store.Tx) error {
		m.st.LastSwitch = last // in the event's transaction
		m.saveState()
		if !install && r.AgainstVersion() && (returned || tried(r.Stage)) && releases.ValidVersion(j.To) && j.To != m.c.Version() {
			m.setVersion(j.To, items.Bad, r.Code, "")
			if m.st.Waiting == j.To {
				m.endWaiting() // update run still tries it once more
			}
		}
		if j.To == m.st.Forced {
			m.endOpts()
		}
		m.c.Emit(codeRolledBack, events.Occurrence{Key: j.ID, Form: form, Fields: fields})
		return nil
	})
	if err != nil {
		m.st.LastSwitch = before
		m.c.Log().WarnErr("nestbox.switch", err, "the end of a switch could not be recorded; the next warden tells it")
	}
}

// automaticRefused takes note of an update by itself that the keeper refused before
// anything had stopped. It is tried again with each check, and told once for each
// version and reason; a file that is not to be started has its own notice.
func (m *Part) automaticRefused(j *switchlog.Journal, last *items.Switch) {
	before := m.st.LastSwitch
	m.st.LastSwitch = last
	m.saveState()
	if j.Result.Code == switchlog.CodeFileRefused {
		m.c.Emit(codeFileRefused, events.Occurrence{Key: j.To,
			Fields: map[string]string{"version": j.To, "check": fileCheck(j.Result.Detail), "detail": j.Result.Detail}})
		return
	}
	if before != nil && before.To == last.To && before.Outcome == last.Outcome && before.Code == last.Code {
		return
	}
	m.c.Emit(codeRolledBack, events.Occurrence{Key: j.ID, Form: formRefused,
		Fields: map[string]string{"version": j.To, "from": j.From, "stage": j.Result.Stage, "code": j.Result.Code, "detail": whyNot(j.Result)}})
}

// fileCheck names the check that the file of a version failed, by the keeper's
// refusal: "... is refused: <check>: <why>".
func fileCheck(refusal string) string {
	_, of, _ := strings.Cut(refusal, " is refused: ")
	if check, _, ok := strings.Cut(of, ":"); ok && ipc.Refusal(check) {
		return check
	}
	return switchlog.CodeFileRefused
}

// tried says whether a switch that failed in stage had run anything of the new
// version: before that nothing speaks against it.
func tried(stage string) bool {
	switch stage {
	case switchlog.StageWarden, switchlog.StageServices, switchlog.StageConvert, switchlog.StageStart:
		return true
	}
	return false
}

// codeWords say why a switch did not take, where its journal has no words of
// its own.
var codeWords = map[string]string{
	switchlog.CodeNoSpace:       "too little free disk",
	switchlog.CodeRunning:       "another switch was under way",
	switchlog.CodeFileRefused:   "its executable failed the file check",
	switchlog.CodeNotRecorded:   "the journal could not be written",
	switchlog.CodeConvertFailed: "the conversion failed",
	switchlog.CodeStartFailed:   "it did not start",
	switchlog.CodeCutOff:        "the switch was cut off",
}

// whyNot is the stage in which a switch ended that did not take, and why.
func whyNot(r *switchlog.Result) string {
	why := r.Detail
	if why == "" || r.Code == switchlog.CodeCutOff {
		if w := codeWords[r.Code]; w != "" {
			why = w
		} else if why == "" {
			why = r.Code
		}
	}
	if why == "" {
		return r.Stage
	}
	return r.Stage + ": " + oneLine(why)
}

// lastTry is what the update list adds: how an update ended that did not come to
// its switch, or how the last switch did, whichever is newer; "" for nothing.
func (m *Part) lastTry() string {
	words, at := "", time.Time{}
	if r := m.run; r != nil && r.p.State == runEnded && r.p.Outcome == outcomeFailed && r.p.To != "" {
		words, at = "; the last try failed: "+trimStop(r.p.Error), r.ended
	} else if releases.Compare(m.dropped, m.c.Version()) > 0 {
		words, at = "; the update to "+m.dropped+" was dropped: nestbox restarted before it began", m.droppedAt
	}
	j := m.c.Facts().Switch()
	if j == nil || j.Kind == switchlog.KindClaude || j.Result == nil || words != "" && j.Result.At.Before(at.Truncate(time.Second)) {
		return words
	}
	if s := m.lastSwitch(j); s != "" {
		return s
	}
	return words
}

// lastSwitch says how the switch j ended, where that still says something of
// the version that runs.
func (m *Part) lastSwitch(j *switchlog.Journal) string {
	v := m.c.Version()
	switch r := j.Result; {
	case r.Outcome == switchlog.OutcomeDone && j.To == v && j.From != "":
		return "; switched from " + j.From + " on " + r.At.Local().Format("2006-01-02 15:04")
	case r.Code == switchlog.CodeCancelled && releases.Compare(j.To, v) > 0:
		return "; the switch to " + j.To + " was cancelled"
	case r.Outcome != switchlog.OutcomeDone && releases.Compare(j.To, v) > 0:
		return "; the switch to " + j.To + " failed (" + whyNot(r) + ")"
	}
	return ""
}
