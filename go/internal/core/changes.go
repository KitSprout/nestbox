package core

import (
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// The change service lives in core/change; modules name its types there
// (change.Kind, change.Plan, change.Proposal and so on) and meet it through
// their Core handle.

// Changes is a module's access to the change service.
type Changes struct{ h *handle }

func (h *handle) Changes() Changes { return Changes{h} }

// Register registers a kind of nestbox change of the module and serves the kind's
// operation, unless the module does so itself: what the operation is given is the
// content of the change proposed.
func (s Changes) Register(k change.Kind) {
	w := s.h.w
	if d, ok := w.changeKinds[k.Name]; ok && (d.Undone == "") != (k.Revert == nil) {
		panic("change kind " + k.Name + ": its declaration and its code differ on whether it can be undone")
	}
	w.changes.Register(s.h.module, k)
	if !w.router.Declared(k.Name) || k.Answers {
		return
	}
	s.h.serve(k.Name, func(c *Call) {
		c.Later()
		w.changes.ProposeThen(change.Proposal{Kind: k.Name, Content: c.Content(), Caller: c.Caller, TTY: c.TTY},
			func(p change.Proposed, err error) { c.Result(p, err) })
	})
}

// Propose submits a change.
func (s Changes) Propose(p change.Proposal) (change.Proposed, error) { return s.h.w.changes.Propose(p) }

// ProposeThen is Propose after the kind's Prepare; done gets the result, at once or later.
func (s Changes) ProposeThen(p change.Proposal, done func(change.Proposed, error)) {
	s.h.w.changes.ProposeThen(p, done)
}

// Records reads the recorded changes.
func (s Changes) Records() ([]confirm.Record, error) { return s.h.w.changes.Records() }

// Withdraw ends a pending change of the module's that is moot, as superseded with the reason.
func (s Changes) Withdraw(id, reason string) { s.h.w.changes.Withdraw(id, reason) }

// FellBack records that the start options which an applied change set went.
func (s Changes) FellBack(id string) { s.h.w.changes.FellBack(id) }

// Prune deletes the ended changes decided before cutoff, for the log sweep.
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
func (h changeWarden) Kind(name string) (decl.ChangeKind, bool) {
	k, ok := h.w.changeKinds[name]
	return k, ok
}
func (h changeWarden) Expiry() time.Duration          { return coredecl.KeyChangeExpiry.Get(h.w.set) }
func (h changeWarden) ReadOthers(session string) bool { return h.w.facts.ReadOthers(session) }
func (h changeWarden) Unreadable(file string) string  { return h.w.files.Unreadable(file) }
func (h changeWarden) Home(path string) string {
	return textfmt.HomePath(path, h.w.o.Layout.Home)
}
func (h changeWarden) Database() string              { return h.w.o.Layout.DB() }
func (h changeWarden) Address(session string) string { return h.session(session).Address }
func (h changeWarden) Mode(c change.Caller) string {
	if mode := h.session(c.Session).Mode; mode != "" || h.w.readers.Mode == nil {
		return mode
	}
	return h.w.readers.Mode(c.Folder)
}

func (h changeWarden) HooksRun(c change.Caller) bool {
	return c.Folder == "" || h.w.facts.PluginHealthy(ipc.Folder(c.Folder))
}

// session is a session as it is recorded, by either of its ids.
func (h changeWarden) session(id string) (out records.SessionRecord) {
	if id != "" && h.w.readers.Session != nil {
		_ = h.w.tx(func(tx *store.Tx) error {
			recs, err := h.w.readers.Session(tx)
			for _, r := range recs {
				if r.ID == id || r.LocalID == id {
					out = r
				}
			}
			return err
		})
	}
	return out
}

// registerChanges serves the change operations from the change service.
func (w *Warden) registerChanges(h *handle) {
	s := w.changes
	h.Changes().Register(change.Kind{Name: change.KindRevert, Revert: change.OfNoRecord})
	h.Handle(coredecl.OpPropose, func(c *Call) {
		var a change.ProposeArgs
		if c.Decode(&a) {
			c.Later()
			s.ProposeThen(change.Proposal{Kind: a.Kind, Content: a.Content, Caller: c.Caller, TTY: c.TTY, Named: true},
				func(p change.Proposed, err error) { c.Result(p, err) })
		}
	})
	h.Handle(coredecl.OpConfirm, func(c *Call) {
		var a change.ConfirmArgs
		if c.Decode(&a) {
			c.Result(s.Confirm(c.Caller, c.Tool == coredecl.ToolConfirm, c.TTY, a))
		}
	})
	byID := func(f func(c *Call, id string) (any, error)) Handler {
		return func(c *Call) {
			var a change.IDArgs
			if c.Decode(&a) {
				c.Result(f(c, a.ID))
			}
		}
	}
	h.Handle(coredecl.OpReject, byID(func(c *Call, id string) (any, error) { return s.Reject(c.Caller, id) }))
	h.Handle(coredecl.OpQuestion, byID(func(c *Call, id string) (any, error) { return s.Question(c.Caller, id) }))
	h.Handle(coredecl.OpDisplay, byID(func(_ *Call, id string) (any, error) { return s.Display(id) }))
	h.Handle(coredecl.OpShow, byID(func(_ *Call, id string) (any, error) { return s.Show(id) }))
	h.Handle(coredecl.OpStatus, func(c *Call) {
		var a change.StatusArgs
		if c.Decode(&a) {
			c.Result(s.Status(a))
		}
	})
	h.Handle(coredecl.OpList, func(c *Call) {
		var a change.ListArgs
		if c.Decode(&a) {
			c.Result(s.List(a.All))
		}
	})
}
