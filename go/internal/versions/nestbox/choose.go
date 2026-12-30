package nestbox

import (
	"nestbox/internal/api"
	"nestbox/internal/events"
	"nestbox/internal/releases"
	"nestbox/internal/releases/choice"
)

// oldestPart is the lowest version among the parts of nestbox that run: the
// keeper, this warden, and for each service the version whose plugin it runs
// or is to start with. A part whose version is not known, or is not a
// release's, is left out.
func (m *Part) oldestPart() string {
	f := m.c.Facts()
	parts := []string{m.c.Version(), f.Keeper().Version}
	for _, folder := range f.Folders() {
		parts = append(parts, m.behindOn(folder))
	}
	oldest := ""
	for _, v := range parts {
		if releases.ValidVersion(v) && (oldest == "" || releases.Compare(v, oldest) < 0) {
			oldest = v
		}
	}
	return oldest
}

// conversionFound opens the notice of a release that waits for the user. An
// update run goes on with it (convert); the notice then stays until the
// version runs, whatever becomes of the update. quiet opens none, for a look while the
// updates are turned off.
func (m *Part) conversionFound(w *choice.Conversion, quiet bool) {
	v := w.Target.Version
	if m.st.Waiting != v {
		m.endWaiting()
	}
	m.st.Waiting, m.st.WaitingMinimum, m.st.WaitingFirst = v, w.Target.Info.MinimumCompatible, w.First
	m.saveState() // first, so that a notice is never open unknown to it
	if quiet {
		return
	}
	form, fields := m.waitingForm()
	if w.Extensions {
		form = map[string]string{"": formExtensions, formFirst: formFirstExtensions}[form]
	}
	if w.Code != "" {
		fields["code"] = w.Code
	}
	m.c.Emit(codeWaiting, events.Occurrence{Key: waitingKey(v), Form: form, Fields: fields})
}

// waitingForm is the form of the notice for the version that waits, and its
// fields.
func (m *Part) waitingForm() (string, map[string]string) {
	fields := map[string]string{"version": m.st.Waiting, "reason": api.ReasonConversion, "waits": "needs 'nestbox update run'"}
	if m.st.WaitingFirst == "" {
		return "", fields
	}
	fields["first"], fields["address"] = m.st.WaitingFirst, m.src.Page(m.st.WaitingFirst)
	return formFirst, fields
}

// endWaiting closes the notice of the version that waits, if one does.
func (m *Part) endWaiting() {
	if m.st.Waiting == "" {
		return
	}
	m.c.Resolve(codeWaiting, "", waitingKey(m.st.Waiting))
	m.st.Waiting, m.st.WaitingMinimum, m.st.WaitingFirst = "", "", ""
	m.saveState()
}

// modeChanged forgets how the last check ended, and closes the notice, when the update mode was turned off: no check
// would ever close it then. The first check after it is turned on again opens
// it anew where the version still waits.
func (m *Part) modeChanged() {
	was := m.wasOff
	if m.wasOff = m.off(); m.wasOff && !was {
		if !m.mayProceed() { // the keeper no longer waits for idle folders alone
			m.c.Resolve(codeKeeperDelayed, "", "")
		}
		m.endWaiting()
		m.closeClash(func(events.Event) bool { return true })
		// What the last check found is no longer followed; one that update run
		// asks for says anew how things stand.
		m.st.Outcome, m.st.Reason = api.OutcomeNotChecked, ""
		m.saveState()
	}
}

// judgeWaiting closes the notice once no running part is below the version's
// minimum any more; the next check then takes it with the services running.
func (m *Part) judgeWaiting() {
	if m.st.Waiting != "" && !choice.Below(m.oldestPart(), m.st.WaitingMinimum) {
		m.endWaiting()
	}
}

func waitingKey(v string) string { return v + " " + api.ReasonConversion }

// waiting is the version that waits for the user; "" when none does, or when
// it or a newer one runs by now.
func (m *Part) waiting() string {
	if m.st.Waiting == "" || releases.Compare(m.st.Waiting, m.c.Version()) <= 0 {
		return ""
	}
	return m.st.Waiting
}

// heldCheck carries out the check that waited for the keeper to say its
// version and what its services run.
func (m *Part) heldCheck() {
	switch {
	case !m.checkHeld:
	case m.asked != nil:
		m.checkHeld = false
		m.check(true)
	default:
		m.checkHeld = false
		m.scheduleCheck()
	}
}
