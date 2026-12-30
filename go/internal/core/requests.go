package core

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/answer"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/core/refusal"
	"nestbox/internal/core/requests"
	"nestbox/internal/core/socket"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// Request takes one socket request with its caller; reply is called once,
// from the loop or, for a signal, when it is queued. Any goroutine may call
// it: the socket's connections do, and component tests call it with fake
// callers.
func (w *Warden) Request(c Caller, req api.Request, reply func(api.Response)) {
	if e := api.CheckVersion(req.V); e != nil {
		reply(api.Fail(e))
		return
	}
	if req.Op == coredecl.OpSignal && (c.Class == decl.Hook || c.Hand) && !w.dbRefused() {
		// Acknowledged when queued: the hook needs no answer and must
		// not wait for the loop.
		r := api.Response{V: api.Version, OK: true}
		if c.Event == decl.HookStop && w.turnTeller != nil && w.turnTeller(c.Folder, c.Background) {
			r.Data = json.RawMessage(`{"tells":true}`) // coredecl.SignalReply
		}
		reply(r)
		reply = func(api.Response) {}
	}
	w.post(func() { w.router.Dispatch(c, req, reply) })
}

// Public gives a successful answer the public form when the request asks for it
// and the operation has one. It touches nothing of the loop's: the socket calls
// it where it writes the answer.
func (w *Warden) Public(req api.Request, r api.Response) (made api.Response) {
	defer func() { // no answer's form may end the warden
		if p := recover(); p != nil {
			w.log.Error("core.answer", logx.Code(fmt.Errorf("panic: %v", p), "panic"), "making the public form of an answer failed", "op", req.Op)
			made = answer.Refused(r.Host, &api.Error{Code: api.CodeInternal, Exit: api.ExitError, Message: "The answer could not be written in its form."})
		}
	}()
	made = answer.Public(w.forms, req, r)
	if r.OK && !made.OK {
		w.log.Warn("core.answer", made.Error.Code, "an answer could not be given its public form", "op", req.Op, "why", made.Error.Message)
	}
	return made
}

// registerOwn registers the core's own handlers.
func (w *Warden) registerOwn() {
	h := w.handleFor(ModuleName)
	h.Handle(coredecl.OpToolCall, w.router.ToolCall)
	h.Handle(coredecl.OpSignal, w.signal)
	h.Handle(coredecl.OpUpdate, func(c *Call) { w.update(c, false) })
	h.Handle(coredecl.OpUpdateNw, func(c *Call) { w.update(c, true) })
	w.trackHeld(h)
	w.registerChanges(h)
}

// handSession is the id a session opened by hand is recorded under, its own
// where there is no record, and whether it is a service's session after all.
func (w *Warden) handSession(session string) (id string, service bool) {
	if w.readers.Hand == nil {
		return session, false
	}
	return w.readers.Hand(session)
}

// signal hands a hook signal to the event's subscribers. The event is the
// hook's own, from its command line, whatever the arguments say.
func (w *Warden) signal(call *Call) {
	var a coredecl.SignalArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	ev := call.Caller.Event
	if ev == "" {
		ev = a.Event
	}
	call.Reply(struct{}{})
	if !w.signalIDs.Take(a.ID) {
		call.Log().Info("core.signal_repeated", "a hook signal whose id was already taken is dropped", "event", ev,
			"id", a.ID)
		return
	}
	s := Signal{Event: ev, ID: a.ID, Folder: call.Caller.Folder, Session: call.Caller.Session, Background: call.Caller.Background, CID: call.CID,
		At: w.clk.Now(), Payload: a.Payload}
	if waited := s.At.Sub(a.T); waited > 0 && waited <= api.HookTimeoutSessionStart { // no hook runs for longer: another time is not to be trusted
		s.At = a.T
	}
	subs := w.signalSubs[ev]
	if call.Caller.Hand {
		subs = w.handSubs[ev]
	}
	for _, sub := range subs {
		w.handle("core.signal", sub.module, func() { sub.fn(s) })
	}
}

// signalIDsKept is how many hook signal ids the warden remembers to drop a
// signal it gets twice: once sent and once from the spool. The spool holds
// at most as many signals.
const signalIDsKept = 4096

// update asks every subscriber for its part and answers when all have.
func (w *Warden) update(call *Call, now bool) {
	var args coredecl.UpdateArgs
	if now && !call.Decode(&args) {
		return
	}
	r := requests.NewUpdate(UpdateRequest{Now: now, Caller: call.Caller, Unattended: call.Unattended, Args: args}, len(w.updateSubs), func(p []coredecl.UpdatePart) {
		sort.SliceStable(p, func(i, j int) bool { return p[i].Module < p[j].Module })
		call.Reply(coredecl.UpdateReply{Parts: p})
	})
	if len(w.updateSubs) == 0 {
		call.Reply(coredecl.UpdateReply{Parts: []coredecl.UpdatePart{}})
		return
	}
	call.Later()
	for _, s := range w.updateSubs {
		w.handle("core.update", s.module, func() { s.fn(r) })
	}
}

// serveSocket opens the local socket. The caller check reads which services
// are held from the copy the loop keeps current (trackHeld).
func (w *Warden) serveSocket() error {
	if err := fsx.EnsureDir(filepath.Dir(w.o.Layout.Socket())); err != nil {
		return err
	}
	srv, err := socket.Listen(w.o.Layout.Socket(), socket.Options{Proc: w.o.Proc, UID: w.o.UID,
		Data: w.o.Layout.Data, Log: w.log, Clock: w.clk, Ready: func() bool { return w.o.KeeperLink == nil || w.servicesKnown.Load() },
		Held: w.heldFolder, Public: w.Public, Holder: w.servers.Parent, Opened: w.opened})
	if err != nil {
		return err
	}
	w.sock = srv
	ctx, cancel := context.WithCancel(context.Background())
	w.sockCancel = cancel
	go srv.Serve(ctx, w.Request)
	return nil
}

type heldService struct {
	folder string
	start  time.Time
	run    string
}

// routerWarden is the warden as the router of the requests sees it.
type routerWarden struct{ w *Warden }

func (h routerWarden) Now() time.Time             { return h.w.clk.Now() }
func (h routerWarden) Log() *logx.Logger          { return h.w.log }
func (h routerWarden) Run(op string, f func())    { h.w.handle("core.request", op, f) }
func (h routerWarden) Unattended() bool           { return coredecl.KeyUnattended.Get(h.w.set) }
func (h routerWarden) FolderAt(dir string) string { return FolderAt(h.w.handleFor(ModuleName), dir) }
func (h routerWarden) HandSession(session string) (id string, service bool) {
	return h.w.handSession(session)
}
func (h routerWarden) MayAnswer(c Caller, id string) bool { return h.w.changes.MayAnswer(c, id) }
func (h routerWarden) Signal(c *Call)                     { h.w.signal(c) }
func (h routerWarden) HandPlaced(c Caller)                { h.w.notify(NotifyHandPlaced, c) }
func (h routerWarden) ChangeRefused(o events.Occurrence)  { h.w.Emit(events.CodeChangeRefused, o) }
func (h routerWarden) ReadRefused(op string, c Caller, args json.RawMessage) {
	h.w.notify(NotifyReadRefused, ReadRefused{Op: op, Caller: c, Args: args})
}

func (h routerWarden) Refuses() *api.Error {
	switch {
	case h.w.newer != nil:
		return refusal.Newer(h.w.newer, h.w.o.Version, h.w.waysOut)
	case h.w.older != nil:
		return refusal.Older(h.w.older, h.w.o.Version)
	}
	return nil
}

func (h routerWarden) Hosts() (names []string, read bool) {
	c := h.w.handleFor(ModuleName)
	err := c.Tx(func(tx *store.Tx) error {
		_, err := records.Folders(c, tx)
		names = records.Hosts(c, tx)
		return err
	})
	return names, err == nil
}

func (h routerWarden) PluginBehind(folder string, behind bool) {
	h.w.changed(h.w.facts.SetOf(facts.FactPluginBehind, ipc.Folder(folder), behind))
}
