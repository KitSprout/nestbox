package folders

import (
	"encoding/json"
	"fmt"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
)

// sourceExpiry marks the change nestbox makes itself when an expiry passes.
const sourceExpiry = "expiry"

// sourceDirectEdit starts the source of an add or a removal that carries out
// a confirmed direct edit of folders.toml, followed by that change's id;
// kindDirectEdit is the kind of that change.
const (
	sourceDirectEdit = "direct_edit:"
	kindDirectEdit   = "direct_edit"
)

// StateContent is the content of the change that disables or enables a
// folder; Now disables at once instead of when the folder is idle. Source
// "expiry" is honoured only for a change the module makes itself.
type StateContent struct {
	Folder string `json:"folder" doc:"the folder's short name"`
	State  string `json:"state" doc:"what it becomes" is:"enabled or disabled"`
	Now    bool   `json:"now,omitempty" doc:"disable it at once, not when it is idle"`
	Source string `json:"source,omitempty" set:"nestbox"`
}

// stateDetails is recorded with a change that disables or enables: the
// items an expiry-made change affected, for the event.
type stateDetails struct {
	Expiry   bool     `json:"expiry,omitempty"`
	Affected []string `json:"affected,omitempty"`
}

// listed finds a folder a change names, or refuses.
func (m *Module) listed(short string) (entry, error) {
	if short == core.EntryFolder {
		return entry{}, refuse("entry_fixed", "The host entry cannot be disabled, enabled, removed or given an expiry; it goes only with the whole host; name another folder.")
	}
	e, ok := m.find(short)
	if !ok {
		return entry{}, refuse("not_found", "%s", api.NoFolder(short))
	}
	return e, nil
}

// expiryOrigin checks that a change made by the module itself follows from a
// passed expiry, and says which change set it.
// directEditOrigin reports whether a change is the folder-list part of a
// direct edit of folders.toml the user confirmed: proposed by the warden
// itself (no caller), its source naming that direct edit, which is being
// applied. Such a change needs no second confirmation.
func (m *Module) directEditOrigin(r change.PlanRequest) (string, bool) {
	var sc struct {
		Source string `json:"source"`
	}
	_ = json.Unmarshal(r.Content, &sc)
	id, ok := strings.CutPrefix(sc.Source, sourceDirectEdit)
	if !ok || r.Caller.Class != 0 {
		return "", false
	}
	recs, err := m.c.Changes().Records()
	if err != nil {
		return "", false
	}
	for _, c := range recs {
		if c.ID == id && c.Kind == kindDirectEdit && c.State == confirm.Applying {
			return id, true
		}
	}
	return "", false
}

func (m *Module) expiryOrigin(r change.PlanRequest, e entry, action string) (bool, string, error) {
	var sc struct {
		Source string `json:"source"`
	}
	_ = json.Unmarshal(r.Content, &sc)
	if sc.Source != sourceExpiry || r.Caller.Class != 0 {
		return false, "", nil
	}
	if e.Expires == nil || e.Expires.Action != action || e.Expires.At.After(m.c.Now()) {
		return false, "", refuse("expiry_not_due", "The folder's expiry is not due, or it is not that action; nestbox folders shows the expiry.")
	}
	return true, m.expirySetBy(e.Short), nil
}

// asStatement keeps a sentence that is itself the question when it is all a
// terminal is told; followed by more lines, it becomes a statement and the
// question comes on a line of its own.
func asStatement(question string, lines []string) string {
	if len(lines) == 0 {
		return question
	}
	return strings.TrimSuffix(question, "?") + "."
}

// withAffected is a question followed, in the same sentence, by what else
// the change affects ("Disable docs now, even in the middle of a turn; 1
// session ends (studio/docs/1)."), which makes it a statement the
// question then follows; with nothing affected it stays the question.
func withAffected(question string, affected []string) string {
	if len(affected) == 0 {
		return question
	}
	parts := make([]string, len(affected))
	for i, a := range affected {
		parts[i] = strings.TrimSuffix(a, ".")
	}
	return strings.TrimSuffix(question, "?") + "; " + strings.Join(parts, "; ") + "."
}

// alsoLines are what else a change affects, one line each, for a terminal.
func alsoLines(affected []string) []string {
	var out []string
	for _, a := range affected {
		out = append(out, "Also: "+strings.TrimSuffix(a, ".")+".")
	}
	return out
}

// stateWaiting says what an enable or a disable still being applied waits
// for: the service to come online, or the folder to be idle.
func stateWaiting(r confirm.Record) string {
	var sc StateContent
	if json.Unmarshal([]byte(r.Content), &sc) != nil || sc.Folder == "" {
		return ""
	}
	if sc.State == stateEnabled {
		return sc.Folder + " is enabled, but its service is not online yet; run 'nestbox status' to check."
	}
	return sc.Folder + " will be disabled when it is idle."
}

// stateOutcome says, once a folder is enabled or disabled, what its service
// is doing.
func (m *Module) stateOutcome(r confirm.Record) string {
	var sc StateContent
	if json.Unmarshal([]byte(r.Content), &sc) != nil || sc.Folder == "" {
		return ""
	}
	if sc.State == stateEnabled {
		if m.c.Facts().Online(ipc.Folder(sc.Folder)).State == stateOnline {
			return sc.Folder + " is online."
		}
		return sc.Folder + " is enabled, but its service is not online yet; run 'nestbox status' to check."
	}
	if s, ok := m.c.Servers().State(sc.Folder); ok && s.State == ipc.StateRunning {
		return sc.Folder + " is disabled; its service is stopping."
	}
	return sc.Folder + " is disabled."
}

// planState disables or enables a folder.
func (m *Module) planState(r change.PlanRequest) (change.Plan, error) {
	var sc StateContent
	if err := json.Unmarshal(r.Content, &sc); err != nil || (sc.State != stateDisabled && sc.State != stateEnabled) {
		return change.Plan{}, refuse("bad_content", "A folder is disabled or enabled: give its short name; nestbox folders lists them.")
	}
	e, err := m.listed(sc.Folder)
	if err != nil {
		return change.Plan{}, err
	}
	if (sc.State == stateEnabled) == e.Enabled {
		return change.Plan{}, refuse("no_change", "The folder %s is already %s.", e.Short, sc.State)
	}
	p := change.Plan{Target: "folder " + e.Short, Targets: folderTargets(e.Short, "state"), Folder: e.Short, NeedsConfirm: true,
		Old: map[bool]string{true: stateEnabled, false: stateDisabled}[e.Enabled], New: sc.State}
	details := stateDetails{}
	if sc.State == stateDisabled {
		p.Change = "disable"
		p.Timing = "when the folder is idle (a turn in progress finishes first)"
		p.Sentence = fmt.Sprintf("Disable %s (its service stops when it is idle)?", e.Short)
		if sc.Now {
			p.Timing = "now, even in the middle of a turn"
			p.Sentence = fmt.Sprintf("Disable %s now, even in the middle of a turn?", e.Short)
		}
		p.Affected = m.c.Impact(e.Short, core.ImpactDisable)
		p.Sentence = withAffected(p.Sentence, p.Affected)
		if from, setBy, err := m.expiryOrigin(r, e, actionDisable); err != nil {
			return change.Plan{}, err
		} else if from {
			p.NeedsConfirm, p.Source, details = false, "expiry set by change "+setBy, stateDetails{Expiry: true}
		}
	} else {
		p.Change = "enable"
		p.Timing = "now"
		p.Sentence = fmt.Sprintf("Enable %s and start its service now?", e.Short)
		p.Notes = m.c.Impact(e.Short, core.ImpactEnable)
		if e.Expires != nil && !e.Expires.At.After(m.c.Now()) {
			p.Notes = append(p.Notes, "The expiry that has passed is cleared.")
		}
		p.Lines = p.Notes
		p.Sentence = asStatement(p.Sentence, p.Lines)
	}
	p.Details = details
	return p, nil
}

// applyState writes the folder's state and tells the core.
func (m *Module) applyState(a *change.Applying) {
	var sc StateContent
	_ = json.Unmarshal([]byte(a.Change.Content), &sc)
	var det stateDetails
	_ = json.Unmarshal([]byte(a.Change.Details), &det)
	e, ok := m.find(sc.Folder)
	if !ok {
		a.Refuse(fmt.Errorf("the folder %s is no longer on the list", sc.Folder))
		return
	}
	do := func() {
		if sc.State == stateEnabled {
			if err := m.enableEntry(e); err != nil {
				a.Fail(err)
				return
			}
			// Enabling tries a service again that was held for a refused trust.
			delete(m.trustRetried, sc.Folder)
			delete(m.trustMoved, sc.Folder)
			m.c.Services().Release(ipc.Folder(sc.Folder), holdTrust)
			m.c.Resolve(events.CodeFolderNeedsAction, sc.Folder, holdTrust)
			m.c.Publish(facts.SetEnabled(sc.Folder, true))
			// The enable ends as an add does: once the service is online, or
			// after folders.add_wait.
			m.waitOnline(a, sc.Folder)
			return
		}
		if err := m.setEntryValue(sc.Folder, "state", quote(stateDisabled)); err != nil {
			a.Fail(err)
			return
		}
		m.c.Publish(facts.SetEnabled(sc.Folder, false))
		if det.Expiry {
			m.c.Emit(codeFolderExpired, events.Occurrence{Folder: sc.Folder, Form: actionDisable,
				Fields: map[string]string{"action": actionDisable}})
		}
		a.Done()
	}
	if sc.State == stateEnabled || sc.Now || det.Expiry {
		do()
		return
	}
	m.afterIdle(a, sc.Folder, "disable", do)
}

// enableEntry makes the folder's entry enabled and clears an expiry that has
// passed, so a folder disabled by its expiry is not disabled again.
func (m *Module) enableEntry(e entry) error {
	if err := m.setEntryValue(e.Short, "state", ""); err != nil {
		return err
	}
	if e.Expires != nil && !e.Expires.At.After(m.c.Now()) {
		return m.setEntryValue(e.Short, "expires", "")
	}
	return nil
}

// revertState is the content that undoes a disable or an enable.
func revertState(r confirm.Record) (json.RawMessage, error) {
	var sc StateContent
	if err := json.Unmarshal([]byte(r.Content), &sc); err != nil {
		return nil, err
	}
	sc.State = map[string]string{stateDisabled: stateEnabled, stateEnabled: stateDisabled}[sc.State]
	sc.Now, sc.Source = false, ""
	return asJSON(sc), nil
}

// idleData is what a waiting step keeps with the core.
type idleData struct {
	ID string `json:"id"`
}

// afterIdle carries out fn once the folder is idle. The wait is the core's,
// so it outlives a warden restart: the change is applied again then, finds
// the wait done, and carries on.
func (m *Module) afterIdle(a *change.Applying, folder, reason string, fn func()) {
	id := a.Change.ID
	if m.ready[id] {
		delete(m.ready, id)
		fn()
		return
	}
	m.waiting[id] = fn
	a.Rest()
	m.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Callback, Name: callbackContinue, Reason: reason,
		Data: asJSON(idleData{ID: id})})
}

// callbackContinue is the name of the callback that resumes a waiting change.
const callbackContinue = "continue"

func (m *Module) onContinue(_ ipc.Service, data json.RawMessage) {
	var d idleData
	if json.Unmarshal(data, &d) != nil {
		return
	}
	if fn, ok := m.waiting[d.ID]; ok {
		delete(m.waiting, d.ID)
		fn()
		return
	}
	m.ready[d.ID] = true
}
