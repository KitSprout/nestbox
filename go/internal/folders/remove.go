package folders

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/facts"
	"nestbox/internal/events"
	"nestbox/internal/logx"
)

// RemoveContent is the content of the change that removes a folder. Source
// "expiry" is honoured only for a change the module makes itself. Now
// removes it at once, not when the folder is idle.
type RemoveContent struct {
	Folder string `json:"folder" doc:"the folder's short name"`
	Now    bool   `json:"now,omitempty" doc:"remove it at once, not when it is idle"`
	Source string `json:"source,omitempty" set:"nestbox"`
}

// removeDetails is recorded with a removal: the folder's path (kept after the
// entry is gone), whether an expiry made it, what it affected and what became
// of the trust key.
type removeDetails struct {
	Path     string   `json:"path"`
	Expiry   bool     `json:"expiry,omitempty"`
	Affected []string `json:"affected,omitempty"`
}

// The steps of a removal.
const (
	stepStopped = "stopped"
	stepRetired = "retired"
	stepSaved   = "saved"
	stepPointer = "pointer"
	stepRevoked = "revoked"
)

// trustFate says in a sentence what removing the folder does to the trust
// recorded for it.
func (m *Module) trustFate(short string) string {
	var row trustRow
	var have bool
	_ = m.c.Tx(func(tx txn) error {
		var err error
		row, have, err = trustOf(tx, short)
		return err
	})
	switch {
	case !have:
		return "nestbox recorded no trust for it, so none is taken back."
	case len(remove(row.Folders, short)) > 0:
		return "Trust for " + row.Key + " stays: another listed folder uses it."
	case row.Predates:
		return "Trust for " + row.Key + " was there before nestbox added the folder, so it stays."
	}
	return "Trust for " + row.Key + ", written by nestbox, is taken back; Claude Code asks again when you open that path by hand."
}

// trustShort is what becomes of a removed folder's trust, in the clause of
// the statement: taken back when nestbox wrote it for this folder alone.
func (m *Module) trustShort(short string) string {
	var row trustRow
	var have bool
	_ = m.c.Tx(func(tx txn) error {
		var err error
		row, have, err = trustOf(tx, short)
		return err
	})
	switch {
	case !have:
		return "nestbox recorded no trust for it"
	case len(remove(row.Folders, short)) > 0:
		return "its trust stays, as another listed folder uses it"
	case row.Predates:
		return "its trust stays, as it was there before"
	}
	return "its trust is taken back"
}

// planRemove lists what a removal affects and what becomes of the trust.
func (m *Module) planRemove(r change.PlanRequest) (change.Plan, error) {
	var rc RemoveContent
	if err := json.Unmarshal(r.Content, &rc); err != nil || rc.Folder == "" {
		return change.Plan{}, refuse("bad_content", "Removing a folder needs its short name.")
	}
	e, err := m.listed(rc.Folder)
	if err != nil {
		return change.Plan{}, err
	}
	affected := m.c.Impact(e.Short, core.ImpactRemove)
	p := change.Plan{Target: "folder " + e.Short, Targets: folderTargets(e.Short), Folder: e.Short, NeedsConfirm: true,
		Change:   "remove " + m.homeShort(e.Path),
		Sentence: fmt.Sprintf("Remove %s from the list when it is idle. Nothing on disk is deleted; %s.", e.Short, m.trustShort(e.Short)),
		Lines:    alsoLines(affected),
		Timing:   "when the folder is idle",
		Affected: affected,
		// The messages and rules it affects are in the affected lines, with
		// their counts, only when there are any.
		Notes: []string{"Its service stops, its sessions are marked as of a removed folder and its short name is " +
			"never used again; nothing on disk is deleted.", m.trustFate(e.Short)},
		Details: removeDetails{Path: e.Path}}
	if rc.Now {
		p.Timing = "now, even in the middle of a turn"
		p.Sentence = fmt.Sprintf("Remove %s from the list now, even in the middle of a turn. Nothing on disk is deleted; %s.",
			e.Short, m.trustShort(e.Short))
	}
	from, setBy, err := m.expiryOrigin(r, e, actionRemove)
	if err != nil {
		return change.Plan{}, err
	}
	if id, ok := m.directEditOrigin(r); ok {
		p.NeedsConfirm, p.Source = false, "the direct edit confirmed as change "+id
	}
	if from {
		p.NeedsConfirm, p.Source = false, "expiry set by change "+setBy
		p.Details = removeDetails{Path: e.Path, Expiry: true, Affected: affected}
	}
	return p, nil
}

// applyRemove carries out a confirmed removal by its recorded steps.
func (m *Module) applyRemove(a *change.Applying) {
	var rc RemoveContent
	var d removeDetails
	_ = json.Unmarshal([]byte(a.Change.Content), &rc)
	_ = json.Unmarshal([]byte(a.Change.Details), &d)
	short := rc.Folder
	run := func() {
		steps := []step{
			{stepStopped, func(done func(error)) {
				m.c.Publish(facts.SetEnabled(short, false))
				done(nil)
			}},
			{stepRetired, func(done func(error)) {
				done(m.c.Tx(func(tx txn) error { return retireName(tx, short, m.c.Now()) }))
			}},
			{stepSaved, func(done func(error)) { done(m.removeEntry(short, m.c.Now())) }},
			{stepPointer, func(done func(error)) {
				// A later add at the path is a new computer, not this one back.
				for _, p := range m.c.Layout().BridgePointers(d.Path) {
					if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
						done(err)
						return
					}
				}
				done(nil)
			}},
			{stepRevoked, func(done func(error)) {
				m.revokeFor(short, func(outcome string) {
					m.c.Log().Info("folders.remove", "a removed folder's trust was handled", "folder", short, "outcome", outcome)
					done(nil)
				})
			}},
		}
		m.runSteps(a, steps, func(string) {}, func() { m.finishRemove(a, short, d) })
	}
	if rc.Now {
		run()
		return
	}
	m.afterIdle(a, short, "remove", run)
}

// removeOutcome says what a removal left.
func removeOutcome(r confirm.Record) string {
	var rc RemoveContent
	if json.Unmarshal([]byte(r.Content), &rc) != nil || rc.Folder == "" {
		return ""
	}
	return rc.Folder + " is removed."
}

// removeWaiting says what a removal still being applied waits for: the
// folder to be idle.
func removeWaiting(r confirm.Record) string {
	var rc RemoveContent
	if json.Unmarshal([]byte(r.Content), &rc) != nil || rc.Folder == "" {
		return ""
	}
	return rc.Folder + " will be removed when it is idle."
}

// finishRemove makes the folder go from the core and tells the modules that
// hold things aimed at it.
func (m *Module) finishRemove(a *change.Applying, short string, d removeDetails) {
	m.c.Publish(facts.RemoveFolder(short))
	delete(m.adding, short)
	delete(m.blocked, short)
	delete(m.trustRetried, short)
	delete(m.trustMoved, short)
	m.c.Resolve(events.CodeFolderNeedsAction, short, expiryKey(short))
	m.c.Resolve(events.CodeFolderNeedsAction, short, holdTrust)
	m.c.Resolve(codeFolderMissing, short, "")
	m.closeEventsOf(short)
	m.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: short, Path: d.Path})
	if d.Expiry {
		o := events.Occurrence{Folder: short, Form: actionRemove, Fields: map[string]string{"action": actionRemove}}
		if len(d.Affected) > 0 {
			o.Form, o.Fields["affected"] = formRemovedAffected, joinItems(d.Affected)
		}
		m.c.Emit(codeFolderExpired, o)
	}
	a.Done()
}

// closeEventsOf closes every open event of a removed folder, whichever
// module raised it: what it was about went with the folder, and status has
// no row of the folder to show it on. Events raised for the removal itself
// (an expiry's record, a rule that named the folder) come after this.
func (m *Module) closeEventsOf(short string) {
	ev := m.c.Events()
	if ev == nil {
		return
	}
	if _, err := ev.ResolveFolder(context.Background(), short); err != nil {
		m.c.Log().WarnErr("folders.remove", logx.Code(err, "event_failed"), "a removed folder's events could not be closed",
			"folder", short)
	}
}

// closeRemovedEvents closes, at a start, the events still open of folders
// removed before, as an earlier build left them.
func (m *Module) closeRemovedEvents() {
	var retired []string
	if err := m.c.Tx(func(tx txn) (err error) { retired, err = retiredNames(tx); return err }); err != nil {
		m.c.Log().WarnErr("folders.start", logx.Code(err, "db_read"), "the removed folders could not be read")
		return
	}
	for _, short := range retired {
		m.closeEventsOf(short)
	}
}
