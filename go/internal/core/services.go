package core

import (
	"context"
	"fmt"
	"slices"
	"time"

	"nestbox/internal/core/facts"
	"nestbox/internal/core/launchspec"
	"nestbox/internal/core/services"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// Go runs fn on in as a worker and hands its result to done in the loop. The
// worker gets a value and returns a value; it must not touch module state,
// the database or the events store (the loop records what the result says).
// timeout, when above zero, bounds it on the warden's clock.
func Go[In, Out any](c Core, name string, timeout time.Duration, in In,
	fn func(context.Context, In) (Out, error), done func(Out, error)) {
	c.work(name, timeout, func(ctx context.Context) (any, error) { return fn(ctx, in) },
		func(v any, err error) {
			out, _ := v.(Out)
			done(out, err)
		})
}

// Services is a module's control of the services: holds that keep a
// service from being started, actions that wait for it to be idle,
// the launch specs and messages to the keeper.
type Services struct{ h *handle }

func (h *handle) Services() Services { return Services{h} }

// Hold adds a reason of the module that keeps the service from being
// started; Release removes it. Both persist and reach the keeper's desired
// state.
func (s Services) Hold(of ipc.Service, reason string) {
	if !s.h.w.knows(of) {
		s.h.w.log.Error("core.hold", logx.Code(fmt.Errorf("module %s holds a service of the kind %q", s.h.module, of.Kind), "unknown_kind"),
			"a hold was refused: no module declares this kind of service")
		return
	}
	s.h.w.holds.Hold(s.h.module, of, reason)
}
func (s Services) Release(of ipc.Service, reason string) { s.h.w.holds.Release(s.h.module, of, reason) }

// Holds and Waits read a service's holds and waiting actions, every module's,
// oldest first.
func (s Services) Holds(of ipc.Service) []Hold          { return s.h.w.holds.Of(of) }
func (s Services) Waits(of ipc.Service) []whenidle.Wait { return s.h.w.holds.Waits(of) }

// OwnHolds are the module's holds on the services of a kind, in no order.
func (s Services) OwnHolds(kind string) []Hold { return s.h.w.holds.Own(s.h.module, kind) }

// WhenIdle carries out a once the service is idle, or at once with a.Now. A
// Restart or Apply also waits while the service is held and runs
// (a hold restarts nothing). Waiting actions survive a warden restart. For a
// service of a kind that is never idle or busy it is refused: nothing would
// ever carry it out.
func (s Services) WhenIdle(of ipc.Service, a whenidle.Action) {
	a.Module = s.h.module
	if !s.h.w.kinds[of.Kind].Idle {
		s.h.w.log.Error("core.wait", logx.Code(fmt.Errorf("module %s has %q wait for a service of the kind %q to be idle", a.Module, a.Kind, of.Kind),
			"never_idle"), "an action was refused: a service of this kind is never idle")
		return
	}
	s.h.w.holds.WhenIdle(of, a)
}

// CancelWait drops the module's waiting actions of a kind (and name, for a
// callback) on the service.
func (s Services) CancelWait(of ipc.Service, kind whenidle.ActionKind, name string) {
	s.h.w.holds.CancelWait(of, kind, s.h.module, name)
}

// InvalidateSpecs says an input of the launch specs changed, so they are
// assembled again and sent to the keeper when they differ.
func (s Services) InvalidateSpecs() { s.h.w.stateDirty = true }

// SpecWaits reports whether a newly built launch spec of the service waits for
// its next restart: a restart now would start the service with it.
func (s Services) SpecWaits(of ipc.Service) bool { return s.h.w.specWaits(of) }

// SpecReady reports whether the service's launch spec can be built now: one that starts
// while it cannot does so with the spec of before, if at all.
func (s Services) SpecReady(of ipc.Service) bool { return s.h.w.buildSpec(of).Ready() }

// OnPurpose says that the user has the service start: it was added, set, updated,
// turned on or restarted. Its record begins anew with that start. For a restart
// that waits it is said with the action (whenidle.Action).
func (s Services) OnPurpose(of ipc.Service) { s.h.w.book.OnPurpose(of) }

// All lists every service there is to be, those that cannot start yet too.
func (s Services) All() []ipc.Service { return s.h.w.services() }

// Record is what is known of the service's runs; false before it ran.
func (s Services) Record(of ipc.Service) (services.Record, bool) { return s.h.w.book.Of(of) }

// SetLogFileBytes sets the size at which a service's log is rotated; 0 turns that off.
func (s Services) SetLogFileBytes(n int64) { s.h.w.serviceLogs.SetMaxBytes(n) }

// Note writes lines about the run of a service that is under way into its log.
func (s Services) Note(of ipc.Service, pid int, what string, lines []string) {
	s.h.w.serviceLogs.Note(of, pid, what, lines)
}

// DebugLog is where the folder's service writes its debug log: the place its launch
// spec gives it, which is another for one that an earlier version made.
func (s Services) DebugLog(folder string) string {
	of := ipc.Folder(folder)
	spec, _ := s.h.w.facts.Spec(of)
	if i := slices.Index(spec.Args, "--debug-file") + 1; i > 0 && i < len(spec.Args) {
		return spec.Args[i]
	}
	return s.h.w.o.Layout.ServiceDebugLog(of.Parts())
}

// Keeper sends a message to the keeper; done, when not nil, gets its answer
// (ack or output). It is for what the keeper alone does; a message about the server
// of a folder is refused, as Core.Servers knows who holds that.
func (s Services) Keeper(m ipc.Message, done func(ipc.Message)) {
	if _, folder := m.Service.Folder(); folder {
		s.h.w.log.Error("core.keeper", logx.Code(fmt.Errorf("module %s sends the keeper %s for the server of %s", s.h.module, m.Type, m.Name),
			"not_the_keepers"), "a message to the keeper was refused: it is about the server of a folder")
		if done != nil {
			done(ipc.Message{Type: ipc.TypeAck, Code: ipc.CodeUnknownService, Error: "the server of a folder is not asked of the keeper"})
		}
		return
	}
	s.h.w.sendKeeper(m, done)
}

// logOf is the log for a record about the service: a folder's carries the
// folder, any other's its kind and name, as the keeper's do.
func (w *Warden) logOf(of ipc.Service) *logx.Logger {
	if short, ok := of.Folder(); ok {
		return w.log.WithFolder(short)
	}
	return w.log.With("kind", of.Kind, "name", of.Name)
}

// specSoon reports whether the service's launch spec cannot be built yet and
// this warden has not waited long for it: a restart now would start the
// service with the spec it runs already, and the new one need another.
func (w *Warden) specSoon(of ipc.Service) bool {
	if !w.clk.Now().Before(w.keeper.specsBy) {
		return false
	}
	d := w.buildSpec(of)
	return d.Missing != "" && d.Missing != launchspec.NoExecutable
}

// readFirst reports whether an input of the launch specs is too old for a
// start and is read again now; then runs, in a message of its own, once every
// such input was.
func (w *Warden) readFirst(then func()) bool {
	left := 0
	done := func() {
		if left--; left == 0 {
			w.post(then)
		}
	}
	for _, fn := range w.startInputs {
		w.handle("core.start_input", "", func() {
			if fn(done) {
				left++
			}
		})
	}
	return left > 0
}

// holdsWarden is the warden as the holds and the waiting actions see it.
type holdsWarden struct{ w *Warden }

func (h holdsWarden) Now() time.Time                        { return h.w.clk.Now() }
func (h holdsWarden) LogOf(of ipc.Service) *logx.Logger     { return h.w.logOf(of) }
func (h holdsWarden) At(t time.Time, name string, f func()) { h.w.at(t, Act, name, f) }
func (h holdsWarden) Post(f func())                         { h.w.post(f) }
func (h holdsWarden) Run(name string, f func())             { h.w.handle("core.wait", name, f) }
func (h holdsWarden) Tx(fn func(*store.Tx) error) error     { return h.w.tx(fn) }
func (h holdsWarden) Facts() *facts.Facts                   { return &h.w.facts.Facts }
func (h holdsWarden) Changed()                              { h.w.stateDirty = true }
func (h holdsWarden) Exiting() bool                         { return h.w.exiting }
func (h holdsWarden) KeeperTakes() bool                     { return h.w.o.KeeperLink == nil || h.w.keeper.said }
func (h holdsWarden) InJob(module, name string) bool        { return h.w.jobs.Holds(module, name) }
func (h holdsWarden) SpecSoon(of ipc.Service) bool          { return h.w.specSoon(of) }
func (h holdsWarden) SpecWaits(of ipc.Service) bool         { return h.w.specWaits(of) }
func (h holdsWarden) SpecReady(of ipc.Service) bool         { return h.w.buildSpec(of).Ready() }
func (h holdsWarden) SwapSpec(of ipc.Service, start bool)   { h.w.swapSpec(of, start) }
func (h holdsWarden) ReadFirst(then func()) bool            { return h.w.readFirst(then) }
func (h holdsWarden) StopFirst(of ipc.Service) bool         { return h.w.stopFirst(of) }
func (h holdsWarden) Stop(of ipc.Service)                   { h.w.servers.StopOf(of) }
func (h holdsWarden) Restart(of ipc.Service)                { h.w.servers.RestartOf(of) }
func (h holdsWarden) OnPurpose(of ipc.Service)              { h.w.book.OnPurpose(of) }
func (h holdsWarden) Restarting(r whenidle.Restarting)      { h.w.notify(whenidle.NotifyRestart, r) }
func (h holdsWarden) Write(op, what string, fn func(*store.Tx) error, after func(), of ipc.Service) {
	h.w.write(op, what, fn, after, of)
}
