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
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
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
// of the trust key. Entry is the folder's entry where a direct edit took it out:
// the removal is applied when the list no longer has it.
type removeDetails struct {
	Path     string   `json:"path"`
	Entry    string   `json:"entry,omitempty"`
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

// trustShort is what becomes of a removed folder's trust, for the row of the
// statement: taken back when nestbox wrote it for this folder alone.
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
		return "stays, as another listed folder uses it"
	case row.Predates:
		return "stays, as it was there before"
	}
	return "taken back"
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
		What:     "remove " + m.homeShort(e.Path),
		Sentence: fmt.Sprintf("Remove %s from the list when it is idle; nothing on disk is deleted.", e.Short),
		Lines:    append([]string{"Trust: " + m.trustShort(e.Short)}, alsoLines(affected)...),
		Details:  removeDetails{Path: e.Path}}
	if rc.Now {
		p.Sentence = fmt.Sprintf("Remove %s from the list now, even in the middle of a turn; nothing on disk is deleted.", e.Short)
	}
	from, setBy, err := m.expiryOrigin(r, e, actionRemove)
	if err != nil {
		return change.Plan{}, err
	}
	if id, ok := m.directEditOrigin(r); ok {
		p.NeedsConfirm, p.Source = false, "the direct edit confirmed as change "+id
		p.Details = removeDetails{Path: e.Path, Entry: string(m.entryText(e.Short))}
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
	if d.Entry != "" {
		// Before the wait for the folder to be idle: it is off the list already.
		if err := settings.SaveRemoved(m.c.Layout(), short, []byte(d.Entry), m.c.Now()); err != nil {
			a.Fail(err)
			return
		}
	}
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
					for _, f := range []string{p, p + layout.Unfinished} {
						if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
							done(err)
							return
						}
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
	m.afterIdle(a, short, callbackRemove, "remove", run)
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

// keepRemovedByHand keeps, at a start, the entries of folders that a direct edit took off
// the list under a version before, which kept none of them: the record of the edit has
// each value, for as long as it is kept.
func (m *Module) keepRemovedByHand() {
	recs, err := m.c.Changes().Records()
	if err != nil {
		m.c.Log().WarnErr("folders.start", logx.Code(err, "db_read"), "the recorded changes could not be read")
		return
	}
	for _, r := range recs { // the newest first
		if r.Kind != kindDirectEdit || r.State != confirm.Applied && r.State != confirm.Applying {
			continue
		}
		var d struct {
			Keys []struct{ Folder, Path, Old string }
			List struct{ Removes []struct{ Short string } }
		}
		_ = json.Unmarshal([]byte(r.Details), &d)
		for _, gone := range d.List.Removes {
			if was, err := settings.RemovedFolder(m.c.Layout(), gone.Short); was != nil || err != nil || m.c.Settings().HasFolder(gone.Short) {
				continue
			}
			entry := "[[folder]]\n"
			for _, k := range d.Keys {
				if k.Folder == gone.Short && k.Old != "" {
					entry += k.Path + " = " + k.Old + "\n"
				}
			}
			if err := settings.SaveRemoved(m.c.Layout(), gone.Short, []byte(entry), m.c.Now()); err != nil {
				m.c.Log().WarnErr("folders.start", logx.Code(err, "file_write"), "what was set for a removed folder could not be kept", "folder", gone.Short)
			}
		}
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
