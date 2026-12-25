package core

import (
	"nestbox/internal/core/coredecl"
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/events"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// The change service lives in core/change; modules name its types there
// (change.Kind, change.Plan, change.Proposal and so on) and meet it through
// their Core handle.

// Changes is a module's access to the change service.
type Changes struct{ h *handle }

func (h *handle) Changes() Changes { return Changes{h} }

// Register registers a kind of nestbox change of the module.
func (s Changes) Register(k change.Kind) { s.h.w.changes.Register(s.h.module, k) }

// Propose submits a change.
func (s Changes) Propose(p change.Proposal) (change.Proposed, error) { return s.h.w.changes.Propose(p) }

// ProposeThen submits a change after its kind's Prepare; done gets the
// result, at once or later.
func (s Changes) ProposeThen(p change.Proposal, done func(change.Proposed, error)) {
	s.h.w.changes.ProposeThen(p, done)
}

// Records reads the recorded changes.
func (s Changes) Records() ([]confirm.Record, error) { return s.h.w.changes.Records() }

// Withdraw ends a pending change of the module's that has become moot, as
// superseded with the reason.
func (s Changes) Withdraw(id, reason string) { s.h.w.changes.Withdraw(id, reason) }

// Prune deletes the ended changes decided before cutoff (the log sweep calls
// it).
func (s Changes) Prune(cutoff time.Time) (int, error) { return s.h.w.changes.Prune(cutoff) }

// changeWarden is the warden as the change service sees it.
type changeWarden struct{ w *Warden }

func (h changeWarden) Now() time.Time    { return h.w.clk.Now() }
func (h changeWarden) Log() *logx.Logger { return h.w.log }
func (h changeWarden) At(t time.Time, name string, f func()) change.Timer {
	return h.w.at(t, Act, name, f)
}
func (h changeWarden) Post(f func())                            { h.w.post(f) }
func (h changeWarden) Run(module string, f func())              { h.w.handle("core.change", module, f) }
func (h changeWarden) Tx(fn func(*store.Tx) error) error        { return h.w.tx(fn) }
func (h changeWarden) Emit(c *events.Code, o events.Occurrence) { h.w.Emit(c, o) }
func (h changeWarden) Resolve(c *events.Code, folder, key string) {
	h.w.resolve(c, folder, key)
}
func (h changeWarden) Expiry() time.Duration          { return coredecl.KeyChangeExpiry.Get(h.w.set) }
func (h changeWarden) ReadOthers(session string) bool { return h.w.facts.ReadOthers(session) }

// Address reads a session's address from the sessions' records.
func (h changeWarden) Address(session string) string {
	if session == "" || h.w.sessionReader == nil {
		return ""
	}
	addr := ""
	_ = h.w.tx(func(tx *store.Tx) error {
		recs, err := h.w.sessionReader(tx)
		for _, r := range recs {
			if r.ID == session || r.LocalID == session {
				addr = r.Address
			}
		}
		return err
	})
	return addr
}

// registerChanges serves the change operations from the change service.
func (w *Warden) registerChanges(h *handle) {
	s := w.changes
	h.Handle(coredecl.OpPropose, func(c *Call) {
		var a change.ProposeArgs
		if c.decode(&a) {
			c.Later()
			s.ProposeThen(change.Proposal{Kind: a.Kind, Content: a.Content, Caller: c.Caller, TTY: c.TTY},
				func(p change.Proposed, err error) { c.result(p, err) })
		}
	})
	h.Handle(coredecl.OpConfirm, func(c *Call) {
		var a change.ConfirmArgs
		if c.decode(&a) {
			c.result(s.Confirm(c.Caller, c.Tool == coredecl.ToolConfirm, c.TTY, a))
		}
	})
	byID := func(f func(c *Call, id string) (any, error)) Handler {
		return func(c *Call) {
			var a change.IDArgs
			if c.decode(&a) {
				c.result(f(c, a.ID))
			}
		}
	}
	h.Handle(coredecl.OpReject, byID(func(c *Call, id string) (any, error) { return s.Reject(c.Caller, id) }))
	h.Handle(coredecl.OpRevert, byID(func(c *Call, id string) (any, error) { return s.Revert(c.Caller, c.TTY, id) }))
	h.Handle(coredecl.OpDisplay, byID(func(_ *Call, id string) (any, error) { return s.Display(id) }))
	h.Handle(coredecl.OpShow, byID(func(_ *Call, id string) (any, error) { return s.Show(id) }))
	h.Handle(coredecl.OpStatus, byID(func(_ *Call, id string) (any, error) { return s.Status(id) }))
	h.Handle(coredecl.OpList, func(c *Call) {
		var a change.ListArgs
		if c.decode(&a) {
			c.result(s.List(a.All))
		}
	})
}
