package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/serverholder"
	"nestbox/internal/core/settingsfile"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// handle is one module's view of the core.
type handle struct {
	w      *Warden
	module string
	log    *logx.Logger
}

func (w *Warden) handleFor(module string) *handle {
	return &handle{w: w, module: module, log: w.o.Log.WithComp(module)}
}

var _ Core = (*handle)(nil)

func (h *handle) Module() string        { return h.module }
func (h *handle) Now() time.Time        { return h.w.clk.Now() }
func (h *handle) Clock() clock.Clock    { return h.w.clk }
func (h *handle) Log() *logx.Logger     { return h.log }
func (h *handle) Host() string          { return h.w.host }
func (h *handle) Version() string       { return h.w.o.Version }
func (h *handle) Layout() layout.Layout { return h.w.o.Layout }
func (h *handle) KeeperPID() int        { return h.w.o.KeeperPID }
func (h *handle) Environment() string   { return h.w.env.String() }

// asRoot reports whether nestbox runs as root.
func (w *Warden) asRoot() bool {
	if w.o.AsRoot != nil {
		return w.o.AsRoot()
	}
	return os.Geteuid() == 0
}

func (h *handle) Limits() []decl.Limit {
	var out []decl.Limit
	for _, d := range h.w.decls {
		for _, l := range d.Limits() {
			if l.AsRoot && !h.w.asRoot() || l.AtTimes {
				continue
			}
			if len(l.Environments) == 0 || slices.Contains(l.Environments, h.w.env.String()) {
				out = append(out, l)
			}
		}
	}
	return out
}
func (h *handle) Declarations() []*decl.Decl { return h.w.decls }
func (h *handle) Facts() *facts.Facts        { return &h.w.facts.Facts }
func (h *handle) Events() *events.Store      { return h.w.ev }

func (h *handle) Servers() *serverholder.Servers { return &h.w.servers.Servers }

func (h *handle) Handle(op string, fn Handler) { h.serve(op, fn) }

// serve is Handle for the core itself, which serves the operation of each kind of
// change by the kind.
func (h *handle) serve(op string, fn Handler) {
	if _, ok := h.w.ops[op]; !ok {
		panic(fmt.Sprintf("module %s handles operation %q, which no module declares", h.module, op))
	}
	if _, dup := h.w.routes[op]; dup {
		panic(fmt.Sprintf("operation %q has two handlers", op))
	}
	h.w.routes[op] = fn
}

func (h *handle) Notify(name string, data any) { h.w.notify(name, data) }

// Exit asks the warden to end once the answers given leave; the keeper starts
// it again with the services untouched.
func (h *handle) Exit() { h.w.exit() }

// On registers a subscription made by OnSignal, OnFact, OnService, OnNotify,
// OnKeeper, OnUpdate or OnIdle.
func (h *handle) On(s Subscription) {
	if s.add != nil {
		s.add(h)
	}
}

// Subscription is one of the module's subscriptions, made by the On
// functions of this package and registered with Core.On.
type Subscription struct{ add func(h *handle) }

// OnSignal subscribes to a hook event that the plugin declares (decl.HookStop, ...).
func OnSignal(event string, p Phase, f func(Signal)) Subscription {
	return Subscription{func(h *handle) {
		h.w.seq++
		h.w.signalSubs[event] = append(h.w.signalSubs[event], subscriber[func(Signal)]{p, h.w.seq, h.module, f})
	}}
}

// OnHandSignal subscribes to a hook event of sessions the user opened
// by hand: no service the keeper holds is above them, so Folder is empty and
// Session is the session process's id. OnSignal subscribers never get
// these.
func OnHandSignal(event string, p Phase, f func(Signal)) Subscription {
	return Subscription{func(h *handle) {
		h.w.seq++
		h.w.handSubs[event] = append(h.w.handSubs[event], subscriber[func(Signal)]{p, h.w.seq, h.module, f})
	}}
}

// OnFact subscribes to changes of a fact that is about no service.
func OnFact(f facts.Fact, p Phase, fn func(facts.Change)) Subscription {
	if f.OfService() {
		panic(fmt.Sprintf("the fact %s is about services: OnService says of which kinds", f))
	}
	return onFact(f, p, fn)
}

func onFact(f facts.Fact, p Phase, fn func(facts.Change)) Subscription {
	return Subscription{func(h *handle) {
		h.w.seq++
		h.w.factSubs[f] = append(h.w.factSubs[f], subscriber[func(facts.Change)]{p, h.w.seq, h.module, fn})
	}}
}

// OnService subscribes to changes of a fact about services, those of the kinds
// for which the question "of" is answered with yes (decl.JudgedOnline, ...). Every kind of service has the facts, so a
// subscriber says which it means; of any other it hears nothing.
func OnService(f facts.ServiceFact, of func(decl.ServiceKind) bool, p Phase, fn func(facts.Change)) Subscription {
	return Subscription{func(h *handle) {
		h.On(onFact(facts.Fact(f), p, func(c facts.Change) {
			if !h.w.kinds.Is(c.Service.Kind, of) {
				return
			}
			if h.w.o.Told != nil {
				h.w.o.Told(h.module, c)
			}
			fn(c)
		}))
	}}
}

// OnNotify subscribes to an internal notification by name (Core.Notify
// sends one, handled after the current message).
func OnNotify(name string, p Phase, fn func(data any)) Subscription {
	return Subscription{func(h *handle) {
		h.w.seq++
		h.w.notifySubs[name] = append(h.w.notifySubs[name], subscriber[func(any)]{p, h.w.seq, h.module, fn})
	}}
}

// OnKeeper receives every message from the keeper after the core has taken
// what it needs: service states, pending records, trial states.
func OnKeeper(fn func(ipc.Message)) Subscription {
	return Subscription{func(h *handle) { h.w.keeperSubs = append(h.w.keeperSubs, fn) }}
}

// OnUpdate answers the update request that spans modules: the state query,
// and "update now" when r.Now is set.
func OnUpdate(fn func(r *UpdateRequest)) Subscription {
	return Subscription{func(h *handle) {
		h.w.seq++
		h.w.updateSubs = append(h.w.updateSubs, subscriber[func(*UpdateRequest)]{Act, h.w.seq, h.module, fn})
	}}
}

// OnIdle registers the named callback that the module's waiting actions of
// kind Callback and Apply run.
func OnIdle(name string, fn func(of ipc.Service, data json.RawMessage)) Subscription {
	return Subscription{func(h *handle) {
		h.w.idleFns[h.module+"."+name] = func(of ipc.Service, data []byte) { fn(of, data) }
	}}
}

// OnIdleOfAll is OnIdle for what ends the folder's sessions that nestbox opened as well:
// it waits until these are idle too.
func OnIdleOfAll(name string, fn func(of ipc.Service, data json.RawMessage)) Subscription {
	return Subscription{func(h *handle) {
		OnIdle(name, fn).add(h)
		h.w.idleOfAll[h.module+"."+name] = true
	}}
}

func (h *handle) At(t time.Time, p Phase, name string, f func()) *Timer {
	return h.w.at(t, p, h.module+"."+name, f)
}

func (h *handle) work(name string, timeout time.Duration, fn func(context.Context) (any, error), done func(any, error)) {
	h.w.work(h.module+"."+name, timeout, fn, done)
}

// writes checks that the module is the fact's one writer: the first module
// that writes a fact owns it.
func (h *handle) writes(f facts.Fact) bool {
	owner, ok := h.w.factOwner[f]
	if !ok {
		h.w.factOwner[f] = h.module
		return true
	}
	if owner != h.module {
		h.w.log.Error("core.fact", logx.Code(fmt.Errorf("module %s wrote fact %s, which %s writes", h.module, f, owner),
			"fact_writer"), "a fact was written by a module that does not own it")
		return false
	}
	return true
}

// Publish writes a fact this module owns. Busy has no one writer: it is the
// "or" of its sources, and a change of it runs the actions waiting for idle.
// A folder's enabled fact, or its removal, changes the keeper's desired
// state; a removal also drops the folder's holds.
func (h *handle) Publish(u facts.Update) {
	f := u.Fact()
	if f == 0 || f != facts.Fact(facts.FactBusy) && !h.writes(f) {
		return
	}
	c := h.w.facts.Apply(u)
	h.w.changed(c)
	if f == facts.FactEnabled && (c != nil || u.Removes()) {
		if u.Removes() {
			h.w.dropHolds(ipc.Folder(u.Key()))
		}
		h.w.stateDirty = true
	}
}

// Text asks every text contributor and joins their parts.
func (h *handle) Text(r hooktext.Request) hooktext.Piece { return hooktext.Join(r, h.w.textParts) }

// Status makes the status document from every contributor.
func (h *handle) Status() *statusdoc.Doc {
	w := h.w
	return statusdoc.Build(w.clk.Now(), w.statusParts, func(module, scope, field string) {
		w.log.Warn("core.status", "status_field_twice", "a status field was given twice; the first value stands",
			"module", module, "scope", scope, "field", field)
	})
}

func (h *handle) Tx(fn func(*store.Tx) error) error { return h.w.tx(fn) }

// Emit records an event of the module.
func (h *handle) Emit(code *events.Code, o events.Occurrence) { h.w.Emit(code, o) }
func (h *handle) Resolve(code *events.Code, folder, key string) {
	h.w.resolve(code, folder, key)
}

func (h *handle) Settings() *settings.Set { return h.w.set }

// SettingsFiles is a module's access to nestbox's settings files and the
// reading in force.
type SettingsFiles struct{ h *handle }

func (h *handle) SettingsFiles() SettingsFiles { return SettingsFiles{h} }

// Replace makes s the reading in force (the module that keeps the confirmed
// copies does); the settings notification follows.
func (s SettingsFiles) Replace(set *settings.Set) {
	if set != nil {
		s.h.w.set, s.h.w.read = set, true
		s.h.w.stateDirty = s.h.w.stateDirty || s.h.w.unread
		s.h.w.unread = false
		s.h.w.notify(NotifySettings, set)
	}
}

// InForce reports whether the settings are the user's: false while the files gave
// no reading since the start, and the settings are the defaults for that.
func (s SettingsFiles) InForce() bool { return !s.h.w.unread }

// Reload reads the files again (the confirmed copies, with a keeper) and
// makes the reading the one in force. A file that does not parse leaves the
// reading as it was and is the error.
func (s SettingsFiles) Reload() (*settings.Set, error) { return s.adopt(s.h.w.files.Read()) }

// Edit is the one write of a settings file by a module, for a change
// confirmed or applied at once (settingsfile.Files.Edit); the new reading is
// the one in force.
func (s SettingsFiles) Edit(f settings.File, edit func(src []byte) ([]byte, error)) (*settings.Set, error) {
	return s.adopt(s.h.w.files.Edit(f, edit))
}

func (s SettingsFiles) adopt(set *settings.Set, err error) (*settings.Set, error) {
	if err != nil {
		s.h.w.unread = !s.h.w.read // no reading was ever in force: the defaults are not the user's
		return nil, err
	}
	s.Replace(set)
	return set, nil
}

// Keep registers the module that keeps the confirmed copies.
func (s SettingsFiles) Keep(k settingsfile.Keeper) { s.h.w.files.Keeper = k }

// Registry is the registry of every declared key, for reading and comparing
// the files.
func (s SettingsFiles) Registry() *settings.Registry { return s.h.w.reg }

// NotifySettings is the notification sent when the settings in force change;
// its data is the new *settings.Set.
const NotifySettings = "settings"

// changed queues the subscribers of a fact change.
func (w *Warden) changed(c *facts.Change) {
	if c == nil {
		return
	}
	if c.Fact == facts.FactEnabled && c.Old == false && c.New == true {
		w.book.OnPurpose(ipc.Folder(c.Key)) // only the user enables a folder
	}
	process := c.Fact == facts.Fact(facts.FactService)
	if c.Fact == facts.Fact(facts.FactBusy) && c.New == false || process && len(w.waits[c.Service]) > 0 {
		// Idle, or a held service ended: the waiting actions may run.
		w.post(func() { w.serviceIdle(c.Service) })
	}
	if c.Fact == facts.FactBusyOpened && c.New == false {
		w.checkIdle(ipc.Folder(c.Key))
	}
	if c.Fact == facts.FactSwitch {
		for of := range w.waits { // what waited for the end of the switch
			w.checkIdle(of)
		}
	}
	if process && !w.kinds[c.Service.Kind].SpecAtOnce {
		w.stateDirty = true // a spec held aside goes once the service is not running
	}
	subs := w.factSubs[c.Fact]
	if len(subs) == 0 {
		return
	}
	change := *c
	w.post(func() {
		for _, s := range subs {
			w.handle("core.fact", s.module, func() { s.fn(change) })
		}
	})
}

func (w *Warden) notify(name string, data any) {
	subs := w.notifySubs[name]
	if len(subs) == 0 {
		return
	}
	w.post(func() {
		for _, s := range subs {
			w.handle("core.notify", s.module, func() { s.fn(data) })
		}
	})
}
