package nestbox

import (
	"reflect"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/releases"
	"nestbox/internal/releases/choice"
	"nestbox/internal/versions/items"
	"nestbox/internal/versions/nestbox/waiting"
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

// conversionFound has a release wait for the user that needs a conversion. nestbox update
// goes on with it (convert); the notice then stays until the version runs, whatever becomes
// of the update. quiet opens none, for a look while the updates are turned off.
func (m *Part) conversionFound(w *choice.Conversion, quiet bool) {
	m.wait(waiting.Of{Waiting: items.Waiting{Version: w.Target.Version, Minimum: w.Target.Info.MinimumCompatible, First: w.First,
		Reason: api.ReasonConversion, Of: m.foldersBelow(w.Target.Info.MinimumCompatible)}, Extensions: w.Extensions, Code: w.Code}, quiet)
}

// foldersBelow are the folders whose services run an older nestbox than minimum, where
// nothing else that runs does: once they are restarted the update needs no stop.
func (m *Part) foldersBelow(minimum string) (out []string) {
	for _, v := range []string{m.c.Version(), m.c.Facts().Keeper().Version} {
		if releases.ValidVersion(v) && choice.Below(v, minimum) {
			return nil
		}
	}
	for _, folder := range m.c.Facts().Folders() {
		if v := m.behindOn(folder); releases.ValidVersion(v) && choice.Below(v, minimum) {
			out = append(out, folder)
		}
	}
	return out
}

// wait has the release w wait, in the place of the one that did.
func (m *Part) wait(w waiting.Of, quiet bool) {
	if was := m.st.Waits; was != nil && (was.Version != w.Version || was.Reason != w.Reason) {
		m.endWaiting()
	}
	if !reflect.DeepEqual(m.st.Waits, &w.Waiting) {
		m.st.Waits = &w.Waiting
		m.saveState() // first, so that a notice is never open unknown to it
	}
	if quiet {
		return
	}
	w.Page = m.src.Page
	waiting.Open(m.c, w)
}

// endWaiting closes the notice of the version that waits, if one does.
func (m *Part) endWaiting() {
	if m.st.Waits == nil {
		return
	}
	waiting.Close(m.c, m.st.Waits)
	m.st.Waits = nil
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
		// What the last check found is no longer followed; one that nestbox update
		// asks for says anew how things stand.
		m.st.Outcome, m.st.Reason = api.OutcomeNotChecked, ""
		m.saveState()
	}
}

// judgeWaiting closes the notice once its reason is gone: no running part is below the
// version's minimum any more, none of the extensions is installed, or a Claude Code that is new
// enough comes. The next check then takes the version with the services running; for a Claude
// Code that comes it is made at once.
func (m *Part) judgeWaiting() {
	w := m.st.Waits
	if w == nil {
		return
	}
	switch w.Reason {
	case api.ReasonExtension:
		if len(core.Extensions(m.c).Clashes(w.Names)) == 0 {
			m.endWaiting()
		}
	case api.ReasonClaudeMinimum:
		m.judgeClaudeMinimum(w)
	default:
		if m.c.Facts().Keeper().State != facts.KeeperRunning {
			return // which parts run is not known yet
		}
		if !choice.Below(m.oldestPart(), w.Minimum) {
			m.endWaiting()
			return
		}
		// Where another version comes first the notice names no folders.
		if of := m.foldersBelow(w.Minimum); w.First == "" && len(w.Of) > 0 && len(of) > 0 && !slices.Equal(of, w.Of) {
			now := *w
			now.Of = of
			m.wait(waiting.Of{Waiting: now}, m.off())
		}
	}
}

// extensionChanged has a release that waits for the extension judged again: it may run on it now.
func (m *Part) extensionChanged(name any) {
	w := m.st.Waits
	of, _ := name.(string)
	again := w != nil && w.Reason == api.ReasonExtension && slices.Contains(w.Names, of) && !m.off()
	m.judgeWaiting()
	if again {
		m.check(false)
	}
}

// waitsAgain judges, as nestbox starts or a setting changes, a release that waits for a Claude
// Code: whether one may come, and what is told, can be another by now.
func (m *Part) waitsAgain() {
	if w := m.st.Waits; w != nil && w.Reason == api.ReasonClaudeMinimum && !m.off() {
		if short, _, _ := m.claudeShort(w.Minimum); short {
			m.waitForClaude(w.Version, w.Minimum)
			return
		}
	}
	m.judgeWaiting()
}

// claudeShort says whether the release, whose lowest Claude Code is minimum, would find an
// older one here, and none that comes along.
func (m *Part) claudeShort(minimum string) (short, soon bool, why string) {
	if !below(m.c.Facts().ClaudeInUse(), minimum) {
		return false, false, ""
	}
	comes, soon, why := m.claude.Brings(minimum)
	return !comes, soon, why
}

// waitForClaude has the release version wait for a Claude Code of at least minimum. While one
// may come before long the user is not told.
func (m *Part) waitForClaude(version, minimum string) {
	_, soon, why := m.claudeShort(minimum)
	if !soon && why != "" && m.claudeLooked != version {
		m.claudeLooked = version
		m.claude.LookSooner() // the release may need one that is newer than the last check
		_, soon, why = m.claudeShort(minimum)
	}
	if !soon {
		m.claudeSoon = time.Time{}
	} else if m.claudeSoon.IsZero() {
		m.claudeSoon = m.c.Now()
	}
	quiet := soon && m.c.Now().Sub(m.claudeSoon) < claudeQuiet
	m.wait(waiting.Of{Waiting: items.Waiting{Version: version, Minimum: minimum, Reason: api.ReasonClaudeMinimum}, Why: why}, quiet)
	m.lookForClaude(soon)
}

// claudeAgain is how often it is looked whether a Claude Code comes that is being fetched.
const claudeAgain = time.Minute

// claudeQuiet is how long one may come before the user is told.
const claudeQuiet = time.Hour

func (m *Part) lookForClaude(soon bool) {
	if m.waitsTimer != nil {
		m.waitsTimer.Stop()
		m.waitsTimer = nil
	}
	if soon {
		m.waitsTimer = m.c.At(m.c.Now().Add(claudeAgain), core.Act, "nestbox.claude_minimum", func() {
			m.waitsTimer = nil
			m.waitsAgain()
		})
	}
}

func (m *Part) judgeClaudeMinimum(w *items.Waiting) {
	if short, _, _ := m.claudeShort(w.Minimum); short {
		return
	}
	m.endWaiting()
	m.lookForClaude(false)
	if !m.off() {
		m.c.At(m.c.Now(), core.Act, "nestbox.check", func() { m.check(false) })
	}
}

// waits says whether a version waits for the user; not once it or a newer one runs.
func (m *Part) waits() bool {
	return m.st.Waits != nil && releases.Compare(m.st.Waits.Version, m.c.Version()) > 0
}

// heldCheck carries out the check that waited for the keeper to say its
// version and what its services run.
func (m *Part) heldCheck() {
	switch {
	case !m.checkHeld:
	case m.asked:
		m.checkHeld = false
		m.check(true)
	default:
		m.checkHeld = false
		m.scheduleCheck()
	}
}
