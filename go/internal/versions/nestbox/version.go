package nestbox

import (
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

// Versions is how the versions of nestbox stand, as the answers have it.
func (m *Part) Versions() *api.NestboxVersions {
	s := m.standing()
	v := &api.NestboxVersions{Version: m.c.Version(), UpdatedBy: "nestbox", FoldersOnOtherVersion: []api.OtherVersion{}}
	v.KindVersions = api.KindVersions{Switch: m.switchForm(), Outcome: s.Outcome, Reason: s.Reason, Detail: s.Detail, Mode: m.mode(), NotRead: []string{},
		LastCheckAt: stamp(m.st.LastCheck), CheckFailedSince: stamp(m.st.FailingSince), LastSwitch: m.st.LastSwitch.Form()}
	if v.Switch == nil && m.noChecks() == "" {
		v.LastTry = m.lastTry()
	}
	if v.Switch != nil { // it says these itself
		v.Outcome, v.Reason, v.Detail = api.OutcomeSwitching, "", ""
	}
	if m.platform() {
		v.UpdatedBy = "platform"
	}
	if releases.ValidVersion(s.Version) && releases.Compare(s.Version, m.c.Version()) > 0 {
		v.Available = s.Version
	}
	// The record of a switch says more of it than what is kept beside the versions; an update
	// that came after it has none.
	if j := m.c.Facts().Switch(); j != nil && j.Kind != switchlog.KindClaude && j.Result != nil && !m.st.LastSwitch.After(j) {
		v.LastSwitch = j.EndedForm(m.c.Layout())
	} else if l := m.st.LastSwitch; l != nil && l.ID != "" && l.Outcome != switchlog.OutcomeReturned {
		v.LastSwitch.Notes = switchlog.Notes(m.c.Layout(), l.ID)
	}
	for _, folder := range m.behind() {
		o := api.OtherVersion{Folder: folder, Version: m.behindOn(folder)}
		if holds := m.c.Services().Holds(ipc.Folder(folder)); len(holds) > 0 {
			o.Hold = holds[0].Reason
		}
		v.FoldersOnOtherVersion = append(v.FoldersOnOtherVersion, o)
	}
	return v
}

// switchForm is the switch under way: that of the record, or a conversion that is being
// prepared; nil for none.
func (m *Part) switchForm() *api.SwitchUnderWay {
	if j := m.brings(); j != nil {
		return m.bringsForm(j)
	}
	if j := m.underWay(); j != nil {
		return j.Form()
	}
	if m.going() {
		u := &api.SwitchUnderWay{To: m.run.p.To, Stage: m.run.stage(), Folders: []string{}}
		if m.run.ready {
			u.WaitingFor = m.jobBefore()
		}
		return u
	}
	return nil
}

// pausedOff is said of an update whose services have come over, or do so, while updates
// are off: it ends once the user asks for one.
const pausedOff = "paused while update.nestbox is off: run 'nestbox update' to finish it"

// bringsForm is the stage in which the services come over, with what this warden
// knows of the wait and the journal does not: the job, or the folders at work.
func (m *Part) bringsForm(j *switchlog.Journal) *api.SwitchUnderWay {
	u := j.Form()
	switch job := m.jobBefore(); {
	case !m.mayProceed():
		u.WaitingFor, u.Unsettled = "", pausedOff
	case job != "":
		u.WaitingFor = job
	case m.immediate():
		u.WaitingFor = ""
	default:
		for _, folder := range m.c.Facts().Folders() {
			if en, _ := m.c.Facts().Enabled(folder); en && m.c.Servers().OfKeeper(folder) && m.c.Facts().Busy(ipc.Folder(folder)) {
				u.Folders = append(u.Folders, folder)
			}
		}
	}
	return u
}

// Look reads which releases there are, in either mode, and records it as a check does;
// nothing is fetched nor begun, and then is called once it is known. While a check or an
// update is under way, or where nothing is checked, that says how things stand.
func (m *Part) Look(then func()) {
	if m.noChecks() != "" || m.checking || m.going() || m.resuming() || m.c.Facts().Keeper().State == facts.KeeperUnknown {
		then()
		return
	}
	m.checking = true
	core.Go(m.c, "nestbox.look", 0, m.checkIn(false), runCheck, func(out checkOut, err error) {
		m.checkEnded()
		m.looked(out, err)
		then()
	})
}

// looked records what a look found. The next periodic check keeps its time; an update that
// was asked for meanwhile is made at once.
func (m *Part) looked(out checkOut, err error) {
	m.st.LastCheck = clock.Calendar(m.c.Now())
	switch {
	case err != nil:
		m.st.Outcome, m.st.Reason = api.OutcomeCheckFailed, coredecl.CheckFailure(err)
		if m.st.FailingSince.IsZero() {
			m.st.FailingSince = m.st.LastCheck
		}
		m.c.Log().WarnErr("nestbox.look", err, "the nestbox releases could not be read")
	case out.Take != nil && m.st.Outcome == api.OutcomeWaiting && m.st.Reason == api.ReasonExtension && m.st.Found == out.Take.Version:
		// What its commands are named is known since a check fetched it.
	case out.Take != nil:
		m.st.Outcome, m.st.Reason, m.st.Found = api.OutcomeNewVersion, "", out.Take.Version
	case out.Waiting != nil:
		m.st.Outcome, m.st.Reason, m.st.Found = api.OutcomeWaiting, api.ReasonConversion, out.Waiting.Target.Version
	default:
		m.st.Outcome, m.st.Reason, m.st.Found = out.Outcome, out.Reason, out.Version
	}
	if err == nil {
		m.st.LastSuccess, m.st.FailingSince = m.st.LastCheck, time.Time{}
		switch {
		case out.Waiting != nil:
			m.conversionFound(out.Waiting, m.off())
		case out.Waiting == nil && !(out.Outcome == api.OutcomeRefused && releases.Compare(out.Version, m.st.Waiting) > 0):
			m.endWaiting()
		}
		if out.Refused != nil {
			m.refused(out.Refused)
		}
	}
	m.saveState()
	switch r := m.checkingRun(); {
	case r != nil:
		r.own = m.check(true)
	case m.checkTimer == nil:
		m.scheduleCheck()
	default:
		m.judgeChecks()
	}
}
