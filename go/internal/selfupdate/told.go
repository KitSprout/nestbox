package selfupdate

import (
	"slices"
	"time"

	"nestbox/internal/events"
	"nestbox/internal/releases"
	"nestbox/internal/switching"
)

// codeWords say why a switch did not take, where its journal has no words of
// its own.
var codeWords = map[string]string{
	switching.CodeNoSpace:       "too little free disk",
	switching.CodeSwitchRunning: "another switch was under way",
	switching.CodeFileRefused:   "its executable failed the file check",
	switching.CodeNotRecorded:   "the journal could not be written",
	switching.CodeConvertFailed: "the conversion failed",
	switching.CodeStartFailed:   "it did not start",
	switching.CodeCutOff:        "the switch was cut off",
}

// hostsOwn are the codes of a switch that returned for a reason of this host:
// they say nothing of the version, which update run tries again.
var hostsOwn = []string{switching.CodeCutOff, switching.CodeNoSpace, switching.CodeNotRecorded}

// whyNot is the stage in which a switch ended that did not take, and why.
func whyNot(r *switching.Result) string {
	why := r.Detail
	if why == "" || r.Code == switching.CodeCutOff {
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

// tellSwitch reads the journal of the last switch and tells, once, of one
// that did not take: with the event, and by setting the version aside where an
// update returned from it for a reason that says something of the version. What
// an install does is the user's own choice, and one that the user ended before
// it changed anything is not told.
func (m *Module) tellSwitch() {
	j, err := switching.Read(m.c.Layout().SwitchJournal())
	if err != nil {
		m.c.Log().WarnErr("selfupdate.switch", err, "the journal of the last switch could not be read")
		return
	}
	m.last = j
	m.tellLast()
}

// tellLast tells of the last switch as m.last has it, which may be more than
// its journal could be given.
func (m *Module) tellLast() {
	j := m.last
	if j == nil || j.Kind == switching.KindClaude || !j.Ended() || j.Result.Outcome == switching.OutcomeDone ||
		j.Result.Code == switching.CodeCancelled || j.ID == m.st.SwitchTold {
		return
	}
	form := ""
	if j.Result.Outcome == switching.OutcomeReturned {
		form = formReturned
		if j.Caller != switching.CallerInstall && !slices.Contains(hostsOwn, j.Result.Code) && releases.ValidVersion(j.To) {
			m.setVersion(j.To, stateBad, j.Result.Stage, "")
			if m.st.Waiting == j.To {
				m.endWaiting()
			}
		}
	} else {
		form = formRefused
	}
	m.c.Log().Info("selfupdate.switch", "a switch to another version did not take", "version", j.To, "switch", j.ID,
		"outcome", j.Result.Outcome, "stage", j.Result.Stage, "code", j.Result.Code, "detail", j.Result.Detail)
	m.st.SwitchTold = j.ID
	m.saveState()
	m.c.Emit(codeRolledBack, events.Occurrence{Key: j.ID, Form: form,
		Fields: map[string]string{"version": j.To, "from": j.From, "detail": whyNot(j.Result)}})
}

// lastSwitch is the last switch as its journal has it by now: the keeper
// writes the end of one to this version only after the warden's start.
func (m *Module) lastSwitch() *switching.Journal {
	if m.last.Under() {
		if j, err := switching.Read(m.c.Layout().SwitchJournal()); err == nil && j != nil {
			m.last = j
		}
	}
	return m.last
}

// lastTry is what the update list adds of the last switch, or of an update
// that ended before its switch, whichever ended later; "" for nothing.
func (m *Module) lastTry() string {
	v := m.c.Version()
	unswitched, at := m.lastUnswitched()
	j := m.lastSwitch()
	if j == nil || j.Kind == switching.KindClaude || !j.Ended() ||
		unswitched != "" && j.Result.At.Before(at.Truncate(time.Second)) { // a journal has whole seconds
		return unswitched
	}
	switch r := j.Result; {
	case r.Outcome == switching.OutcomeDone && j.To == v && j.From != "":
		return "; switched from " + j.From + " on " + r.At.Local().Format("2006-01-02 15:04")
	case r.Code == switching.CodeCancelled && releases.Compare(j.To, v) > 0:
		return "; the switch to " + j.To + " was cancelled"
	case r.Outcome != switching.OutcomeDone && releases.Compare(j.To, v) > 0:
		return "; the switch to " + j.To + " failed (" + whyNot(r) + ")"
	}
	return unswitched
}

// lastUnswitched is what the update list adds of an update that failed or was
// dropped before its switch, and when that was; "" for none since the
// warden's start.
func (m *Module) lastUnswitched() (string, time.Time) {
	if r := m.run; r != nil && r.p.State == runEnded && r.p.Outcome == outcomeFailed && r.p.To != "" {
		return "; the last try failed: " + trimStop(r.p.Error), r.ended
	}
	if releases.Compare(m.dropped, m.c.Version()) > 0 {
		return "; the update to " + m.dropped + " was dropped: nestbox restarted before it began", m.droppedAt
	}
	return "", time.Time{}
}
