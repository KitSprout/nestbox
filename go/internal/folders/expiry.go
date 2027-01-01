package folders

import (
	"encoding/json"
	"fmt"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
)

// ExpireContent is the content of the change that sets, changes or cancels a
// folder's expiry.
type ExpireContent struct {
	Folder string `json:"folder" doc:"the folder's short name"`
	At     string `json:"at,omitempty" doc:"when it expires" is:"a time with its zone, or a length from now such as 30d"`
	Action string `json:"action,omitempty" doc:"what happens then" is:"disable or remove"`
	Cancel bool   `json:"cancel,omitempty" doc:"take the expiry away"`
}

// expiryDetails is the expiry a change sets, as a time with its zone.
type expiryDetails struct {
	Expires *expiry `json:"expires,omitempty"`
}

// expiryString writes an expiry as the change record keeps it.
func expiryString(x *expiry) string {
	if x == nil {
		return ""
	}
	return x.At.Format("2006-01-02T15:04:05Z07:00") + " " + x.Action
}

// expiryKey tells an expiry that cannot be carried out from the other
// matters of its folder.
func expiryKey(short string) string { return "expiry:" + short }

// planExpiry sets, changes or cancels an expiry.
func (m *Module) planExpiry(r change.PlanRequest) (change.Plan, error) {
	var xc ExpireContent
	if err := json.Unmarshal(r.Content, &xc); err != nil || xc.Folder == "" {
		return change.Plan{}, refuse("bad_content", "An expiry change names the folder; nestbox folders lists them.")
	}
	if together := xc.At != "" && xc.Action != ""; together == xc.Cancel || (xc.At == "") != (xc.Action == "") {
		if r.Caller.Class == decl.Terminal {
			return change.Plan{}, usage("Missing <time> <action> or --cancel.")
		}
		return change.Plan{}, usage("Give at and action, or cancel.")
	}
	e, err := m.listed(xc.Folder)
	if err != nil {
		return change.Plan{}, err
	}
	p := change.Plan{Target: "the expiry of folder " + e.Short, Targets: folderTargets(e.Short, "expires"), Folder: e.Short, NeedsConfirm: true,
		Old: expiryString(e.Expires)}
	since := m.expirySince(r.RevertOf, e) // that a revert undoes what is no longer there
	though := ""
	if since != "" {
		though, p.Lines = ", though it was changed since", []string{"Changed since: " + since}
	}
	if xc.Cancel {
		if e.Expires == nil {
			return change.Plan{}, refuse("no_expiry", "The folder %s has no expiry; there is nothing to cancel.", e.Short)
		}
		p.What = fmt.Sprintf("expiry: cancelled (was %s at %s)", e.Expires.Action, whenText(e.Expires.At))
		p.Sentence = fmt.Sprintf("Cancel the expiry of %s (%s at %s)%s?", e.Short, e.Expires.Action, whenText(e.Expires.At), though)
		p.Details = expiryDetails{}
		return p, nil
	}
	x, err := m.resolveExpiry(&ExpiryContent{At: xc.At, Action: xc.Action})
	if err != nil {
		return change.Plan{}, err
	}
	p.New = expiryString(x)
	p.What = fmt.Sprintf("expiry: %s at %s", x.Action, whenText(x.At))
	if e.Expires != nil {
		p.What += fmt.Sprintf(" (was %s at %s)", e.Expires.Action, whenText(e.Expires.At))
	}
	var affected []string
	if x.Action == actionRemove {
		affected = m.c.Impact(e.Short, core.ImpactRemove)
	}
	p.Sentence = fmt.Sprintf("%s %s when idle at %s", capital(x.Action), e.Short, whenText(x.At))
	if x.Action == actionRemove {
		p.Sentence = fmt.Sprintf("Remove %s from the list when idle at %s", e.Short, whenText(x.At))
	}
	if x.Action == actionRemove {
		p.Sentence += " (nothing on disk is deleted)"
	}
	p.Sentence += though + "?"
	if e.Expires != nil {
		p.Lines = append(p.Lines, fmt.Sprintf("Instead of: %s at %s", map[string]string{actionDisable: "disabling it",
			actionRemove: "removing it"}[e.Expires.Action], whenText(e.Expires.At)))
	}
	p.Lines = append(p.Lines, alsoLines(affected)...)
	p.Details = expiryDetails{Expires: x}
	return p, nil
}

// expirySince says what the change that a revert undoes had set, where the folder's
// expiry is another one now; "" where it is that one still, and for no revert.
func (m *Module) expirySince(undoes string, e entry) string {
	if undoes == "" {
		return ""
	}
	recs, _ := m.c.Changes().Records()
	for _, r := range recs {
		if r.ID != undoes || r.New == expiryString(e.Expires) {
			continue
		}
		var d expiryDetails
		if _ = json.Unmarshal([]byte(r.Details), &d); d.Expires == nil {
			return undoes + " cancelled it"
		}
		return fmt.Sprintf("%s set it to %s at %s", undoes, d.Expires.Action, whenText(d.Expires.At))
	}
	return ""
}

// expiryOutcome says the folder's expiry as it now is.
func (m *Module) expiryOutcome(r confirm.Record) string {
	var xc ExpireContent
	if json.Unmarshal([]byte(r.Content), &xc) != nil || xc.Folder == "" {
		return ""
	}
	e, ok := m.find(xc.Folder)
	switch {
	case !ok:
		return ""
	case e.Expires == nil:
		return xc.Folder + " has no expiry."
	}
	return fmt.Sprintf("%s will be %s at %s.", xc.Folder,
		map[string]string{actionDisable: "disabled", actionRemove: "removed"}[e.Expires.Action], whenText(e.Expires.At))
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// applyExpiry writes the expiry into the folder's entry.
func (m *Module) applyExpiry(a *change.Applying) {
	var xc ExpireContent
	var d expiryDetails
	_ = json.Unmarshal([]byte(a.Change.Content), &xc)
	_ = json.Unmarshal([]byte(a.Change.Details), &d)
	if _, ok := m.find(xc.Folder); !ok {
		a.Refuse(fmt.Errorf("the folder %s is no longer on the list", xc.Folder))
		return
	}
	text := ""
	if !xc.Cancel {
		if d.Expires == nil || !d.Expires.At.After(m.c.Now()) {
			a.Refuse(fmt.Errorf("the expiry time passed before the change was confirmed"))
			return
		}
		text = expiryText(*d.Expires)
	}
	if err := m.setEntryValue(xc.Folder, "expires", text); err != nil {
		a.Fail(err)
		return
	}
	delete(m.blocked, xc.Folder)
	m.c.Resolve(events.CodeFolderNeedsAction, xc.Folder, expiryKey(xc.Folder))
	a.Done()
}

// revertExpiry is the content that restores the expiry before the change.
func revertExpiry(r confirm.Record) (json.RawMessage, error) {
	var xc ExpireContent
	if err := json.Unmarshal([]byte(r.Content), &xc); err != nil {
		return nil, err
	}
	if r.Old == "" {
		return asJSON(ExpireContent{Folder: xc.Folder, Cancel: true}), nil
	}
	at, action, _ := strings.Cut(r.Old, " ")
	return asJSON(ExpireContent{Folder: xc.Folder, At: at, Action: action}), nil
}

// expirySetBy is the id of the change that set the folder's present expiry,
// "" when it is not found (a hand edit).
func (m *Module) expirySetBy(short string) string {
	recs, err := m.c.Changes().Records()
	if err != nil {
		return ""
	}
	for _, r := range recs { // newest first
		if r.State != confirm.Applied || (r.Kind != KindExpiry && r.Kind != KindAdd) {
			continue
		}
		var c struct {
			Folder string `json:"folder"`
			Cancel bool   `json:"cancel"`
		}
		_ = json.Unmarshal([]byte(r.Content), &c)
		var d addDetails
		_ = json.Unmarshal([]byte(r.Details), &d)
		switch {
		case r.Kind == KindExpiry && c.Folder == short && !c.Cancel:
			return r.ID
		case r.Kind == KindAdd && d.Short == short && d.Expires != nil:
			return r.ID
		}
	}
	return ""
}

// tickExpiry compares the confirmed expiries with the clock, at start and
// every recheck interval; a passed one is carried out when its folder is
// idle.
func (m *Module) tickExpiry() {
	now := m.c.Now()
	for _, e := range m.list() {
		x := e.Expires
		if x == nil || x.At.After(now) {
			continue
		}
		if !e.Enabled && x.Action == actionDisable {
			// A disable expiry on a folder already disabled just ends.
			if err := m.setEntryValue(e.Short, "expires", ""); err != nil {
				m.expiryBlocked(e.Short, err)
			} else { // also one that a warden before found blocked
				delete(m.blocked, e.Short)
				m.c.Resolve(events.CodeFolderNeedsAction, e.Short, expiryKey(e.Short))
			}
			continue
		}
		m.c.Services().WhenIdle(ipc.Folder(e.Short), whenidle.Action{Kind: whenidle.Callback, Name: callbackExpiry, Reason: "expiry"})
	}
	m.expiryTimer = m.c.At(now.Add(coredecl.RecheckInterval), core.Act, "expiry", m.tickExpiry)
}

// callbackExpiry is the name of the callback that carries out a passed expiry.
const callbackExpiry = "expiry"

// runExpiry carries out a passed expiry as a change recorded with the source
// "expiry". The expiry still holds when it runs: an extension or a
// cancellation confirmed while it waited for idle counts.
func (m *Module) runExpiry(of ipc.Service, _ json.RawMessage) {
	short := of.Name
	e, ok := m.find(short)
	if !ok || e.Expires == nil || e.Expires.At.After(m.c.Now()) {
		return
	}
	kind, content := KindRemove, asJSON(RemoveContent{Folder: short, Source: sourceExpiry})
	if e.Expires.Action == actionDisable {
		kind, content = KindState, asJSON(StateContent{Folder: short, State: stateDisabled, Source: sourceExpiry})
	}
	if _, err := m.c.Changes().Propose(change.Proposal{Kind: kind, Content: content}); err != nil {
		m.expiryBlocked(short, err)
		return
	}
	delete(m.blocked, short)
	m.c.Resolve(events.CodeFolderNeedsAction, short, expiryKey(short))
}

// expiryBlocked says that the action of a passed expiry cannot be prepared
// now; it is tried again at the next recheck.
func (m *Module) expiryBlocked(short string, err error) {
	m.blocked[short] = err.Error()
	action := "removed"
	if e, ok := m.find(short); ok && e.Expires != nil && e.Expires.Action == actionDisable {
		action = "disabled"
	}
	m.c.Emit(events.CodeFolderNeedsAction, events.Occurrence{Folder: short, Key: expiryKey(short), Form: "expiry_blocked",
		Fields: map[string]string{"reason": "expiry_blocked", "action": action, "error": err.Error()}})
}
