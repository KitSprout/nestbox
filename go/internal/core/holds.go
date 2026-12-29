package core

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"nestbox/internal/clock"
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
	s.h.w.hold(s.h.module, of, reason)
}
func (s Services) Release(of ipc.Service, reason string) { s.h.w.release(s.h.module, of, reason) }

// Holds and Waits read a service's holds and waiting actions, every module's,
// oldest first.
func (s Services) Holds(of ipc.Service) []Hold          { return s.h.w.Holds(of) }
func (s Services) Waits(of ipc.Service) []whenidle.Wait { return s.h.w.Waits(of) }

// OwnHolds are the module's holds on the services of a kind, in no order.
func (s Services) OwnHolds(kind string) []Hold {
	var out []Hold
	for of := range s.h.w.holds {
		if of.Kind == kind {
			out = append(out, slices.DeleteFunc(s.h.w.Holds(of), func(h Hold) bool { return h.Module != s.h.module })...)
		}
	}
	return out
}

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
	s.h.w.whenIdle(of, a)
}

// CancelWait drops the module's waiting actions of a kind (and name, for a
// callback) on the service.
func (s Services) CancelWait(of ipc.Service, kind whenidle.ActionKind, name string) {
	s.h.w.cancelWait(of, kind, s.h.module, name)
}

// InvalidateSpecs says an input of the launch specs changed, so they are
// assembled again and sent to the keeper when they differ.
func (s Services) InvalidateSpecs() { s.h.w.stateDirty = true }

// SpecWaits reports whether a newly built launch spec of the service waits for
// its next restart: a restart now would start the service with it.
func (s Services) SpecWaits(of ipc.Service) bool { return s.h.w.specWaits(of) }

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

type holdKey struct{ module, reason string }

// Hold is one reason that keeps a service from being started.
type Hold struct {
	Service        ipc.Service
	Module, Reason string
	Since          time.Time
}

// Holds lists the service's holds, oldest first.
func (w *Warden) Holds(of ipc.Service) []Hold {
	var out []Hold
	for k, since := range w.holds[of] {
		out = append(out, Hold{Service: of, Module: k.module, Reason: k.reason, Since: since})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Since.Equal(out[j].Since) {
			return out[i].Since.Before(out[j].Since)
		}
		return out[i].Module+out[i].Reason < out[j].Module+out[j].Reason
	})
	return out
}

// logOf is the log for a record about the service: a folder's carries the
// folder, any other's its kind and name, as the keeper's do.
func (w *Warden) logOf(of ipc.Service) *logx.Logger {
	if short, ok := of.Folder(); ok {
		return w.log.WithFolder(short)
	}
	return w.log.With("kind", of.Kind, "name", of.Name)
}

func (w *Warden) hold(module string, of ipc.Service, reason string) {
	k := holdKey{module, reason}
	if _, ok := w.holds[of][k]; ok {
		return
	}
	now := w.clk.Now()
	w.write("core.hold", "a hold could not be recorded", func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT OR IGNORE INTO holds (service_kind, service_name, module, reason, since) VALUES (?, ?, ?, ?, ?)`,
			of.Kind, of.Name, module, reason, now.UnixMilli())
		return err
	}, func() {
		if _, ok := w.holds[of][k]; ok {
			return
		}
		if w.holds[of] == nil {
			w.holds[of] = map[holdKey]time.Time{}
		}
		w.holds[of][k] = now
		w.stateDirty = true
		w.logOf(of).Info("core.hold", "service held", "module", module, "reason", reason)
	}, of)
}

func (w *Warden) release(module string, of ipc.Service, reason string) {
	k := holdKey{module, reason}
	if _, ok := w.holds[of][k]; !ok {
		return
	}
	w.write("core.hold", "a hold could not be removed", func(tx *store.Tx) error {
		_, err := tx.Exec(`DELETE FROM holds WHERE service_kind = ? AND service_name = ? AND module = ? AND reason = ?`,
			of.Kind, of.Name, module, reason)
		return err
	}, func() {
		if _, ok := w.holds[of][k]; !ok {
			return
		}
		delete(w.holds[of], k)
		if len(w.holds[of]) == 0 {
			delete(w.holds, of)
			if len(w.waits[of]) > 0 {
				w.checkIdle(of) // a restart may have waited for the hold to end
			}
		}
		w.stateDirty = true
		w.logOf(of).Info("core.hold", "hold released", "module", module, "reason", reason)
	}, of)
}

func (w *Warden) dropHolds(of ipc.Service) {
	for k := range w.holds[of] {
		w.release(k.module, of, k.reason)
	}
}

func (w *Warden) loadHolds() error {
	return w.tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT service_kind, service_name, module, reason, since FROM holds`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var of ipc.Service
			var module, reason string
			var since int64
			if err := rows.Scan(&of.Kind, &of.Name, &module, &reason, &since); err != nil {
				return err
			}
			if w.holds[of] == nil {
				w.holds[of] = map[holdKey]time.Time{}
			}
			w.holds[of][holdKey{module, reason}] = time.UnixMilli(since).UTC()
		}
		return rows.Err()
	})
}

// allHolds is every hold on a service of the keeper's in its form, in a fixed order.
func (w *Warden) allHolds() []ipc.Hold {
	var out []ipc.Hold
	for _, of := range slices.SortedFunc(maps.Keys(w.holds), ipc.CompareServices) {
		for _, h := range w.Holds(of) {
			if w.servers.KeeperHolds(of) {
				out = append(out, ipc.Hold{Service: of, Module: h.Module, Reason: h.Reason})
			}
		}
	}
	return out
}

// Waits lists the service's waiting actions, oldest first.
func (w *Warden) Waits(of ipc.Service) []whenidle.Wait { return slices.Clone(w.waits[of]) }

func (w *Warden) whenIdle(of ipc.Service, a whenidle.Action) {
	if a.Now {
		// What the user asked for is carried out with it.
		a.OnPurpose = a.OnPurpose || slices.ContainsFunc(w.waits[of], func(x whenidle.Wait) bool { return x.Same(a) && x.OnPurpose })
		w.cancelWait(of, a.Kind, a.Module, a.Name)
		w.carryOut(of, a)
		return
	}
	for _, x := range w.waits[of] {
		if x.Same(a) {
			// Merged: it keeps waiting from when it first did, with the
			// newest reason and data.
			x.Reason, x.Data, x.OnPurpose = a.Reason, a.Data, x.OnPurpose || a.OnPurpose
			w.saveWait(x, func() {
				for i := range w.waits[of] {
					if w.waits[of][i].Same(a) {
						w.waits[of][i].Reason, w.waits[of][i].Data, w.waits[of][i].OnPurpose = x.Reason, x.Data, x.OnPurpose
					}
				}
				w.checkIdle(of)
			})
			return
		}
	}
	wt := whenidle.Wait{Service: of, Action: a, Since: clock.Calendar(w.clk.Now())} // told after days
	w.saveWait(wt, func() {
		for _, x := range w.waits[of] {
			if x.Same(a) {
				return
			}
		}
		w.waits[of] = append(w.waits[of], wt)
		w.logOf(of).Info("core.wait", "an action waits for the service to be idle", "kind", string(a.Kind),
			"module", a.Module, "reason", a.Reason)
		w.checkIdle(of)
	})
}

// checkIdle runs the service's waiting actions after the current message when
// it is idle already.
func (w *Warden) checkIdle(of ipc.Service) {
	if !w.facts.Busy(of) {
		w.post(func() { w.serviceIdle(of) })
	}
}

func (w *Warden) saveWait(wt whenidle.Wait, after func()) {
	w.write("core.wait", "a waiting action could not be recorded", func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO waits (service_kind, service_name, kind, module, name, reason, data, since, on_purpose) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (service_kind, service_name, kind, module, name) DO UPDATE
			SET reason = excluded.reason, data = excluded.data, on_purpose = excluded.on_purpose`,
			wt.Service.Kind, wt.Service.Name, string(wt.Kind), wt.Module, wt.Name, wt.Reason, string(wt.Data), wt.Since.UnixMilli(), wt.OnPurpose)
		return err
	}, after, wt.Service)
}

func (w *Warden) deleteWait(wt whenidle.Wait, after func()) {
	w.write("core.wait", "a waiting action could not be removed", func(tx *store.Tx) error {
		_, err := tx.Exec(`DELETE FROM waits WHERE service_kind = ? AND service_name = ? AND kind = ? AND module = ? AND name = ?`,
			wt.Service.Kind, wt.Service.Name, string(wt.Kind), wt.Module, wt.Name)
		return err
	}, after, wt.Service)
}

func (w *Warden) cancelWait(of ipc.Service, kind whenidle.ActionKind, module, name string) {
	for _, x := range w.waits[of] {
		if x.Kind == kind && x.Module == module && x.Name == name {
			w.deleteWait(x, func() {
				w.setWaits(of, slices.DeleteFunc(w.waits[of], func(y whenidle.Wait) bool {
					return y.Kind == kind && y.Module == module && y.Name == name
				}))
			})
		}
	}
}

func (w *Warden) setWaits(of ipc.Service, list []whenidle.Wait) {
	if len(list) == 0 {
		delete(w.waits, of)
		return
	}
	w.waits[of] = list
}

// serviceIdle carries out the service's waiting actions, oldest first, if it is
// still idle. A restart, or an apply with its restart, waits on while the
// service is held and runs: carried out, it would stop the service
// and the hold would keep it from starting again. It runs once the last hold
// ends, or once the held service has ended by itself (a restart then stops
// nothing, and the next start takes the newest spec). Just after the warden's
// start they also wait a while for a launch spec that cannot be built yet, and
// always for an input of it that is too old for a start (readFirst). Those of some modules
// also wait for the jobs that may not be cut short (RestartsAfterJobs). The restarts and
// applies due now, of every module, are carried out by one restart.
func (w *Warden) serviceIdle(of ipc.Service) {
	if w.exiting || w.facts.Busy(of) {
		return
	}
	if w.o.KeeperLink != nil && !w.keeper.said {
		return // kept in the database until the keeper takes messages
	}
	restarts := func(wt whenidle.Wait) bool { return wt.Kind == whenidle.Restart || wt.Kind == whenidle.Apply }
	// A switch of versions brings everything onto one version by itself, and
	// judges its first service meanwhile.
	later := w.heldRunning(of) || w.facts.Restarting() != nil
	if !later && slices.ContainsFunc(w.waits[of], restarts) && w.specSoon(of) {
		later = true
		w.at(w.clk.Now().Add(specLook), Act, "idle_spec", func() { w.checkIdle(of) })
	}
	if !later && slices.ContainsFunc(w.waits[of], restarts) {
		later = w.readFirst(func() { w.checkIdle(of) })
	}
	var run, keep []whenidle.Wait
	for _, wt := range w.waits[of] {
		if restarts(wt) && (later || w.jobs.Holds(wt.Module, wt.Name)) ||
			w.idleOfAll[wt.Module+"."+wt.Name] && w.facts.BusyOpened(of.Name) {
			keep = append(keep, wt)
		} else {
			run = append(run, wt)
		}
	}
	w.setWaits(of, keep)
	var together []whenidle.Action
	for _, wt := range run {
		w.deleteWait(wt, func() {})
		if restarts(wt) {
			together = append(together, wt.Action)
			continue
		}
		w.carryOut(of, wt.Action)
	}
	if len(together) > 0 {
		w.restart(of, together, false)
	}
}

// specLook is how often a waiting restart looks whether its service's launch
// spec can be built.
const specLook = time.Second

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

// heldRunning reports whether the service has a hold while it runs,
// or may run: one the keeper has not reported yet counts as running.
func (w *Warden) heldRunning(of ipc.Service) bool {
	if len(w.holds[of]) == 0 {
		return false
	}
	s, ok := w.facts.Service(of)
	return !ok || s.State == ipc.StateRunning
}

func (w *Warden) carryOut(of ipc.Service, a whenidle.Action) {
	switch a.Kind {
	case whenidle.Restart, whenidle.Apply:
		w.restartNow(of, a)
	case whenidle.Stop:
		w.logCarryOut(of, a)
		w.servers.StopOf(of)
	case whenidle.Callback:
		w.logCarryOut(of, a)
		w.callback(of, a)
	}
}

// restartNow carries out a restart or an apply asked for at once. Where an
// input of the launch specs is too old for a start, it is recorded as one that
// waits, so that it can be cancelled and outlives the warden, and is carried
// out once the input was read again, idle or not; where the service is held by
// then and runs, it waits on as serviceIdle has it.
func (w *Warden) restartNow(of ipc.Service, a whenidle.Action) {
	if !w.readFirst(func() { w.restartRead(of, a) }) {
		w.restart(of, []whenidle.Action{a}, true)
		return
	}
	a.Now = false
	w.whenIdle(of, a)
}

// restartRead carries out a restart or an apply that waited for the inputs of
// the launch specs, unless it is carried out or cancelled by now.
func (w *Warden) restartRead(of ipc.Service, a whenidle.Action) {
	i := slices.IndexFunc(w.waits[of], func(wt whenidle.Wait) bool { return wt.Same(a) })
	if i < 0 || w.exiting || w.heldRunning(of) {
		return
	}
	wt := w.waits[of][i]
	w.deleteWait(wt, func() {})
	w.setWaits(of, slices.Delete(slices.Clone(w.waits[of]), i, i+1))
	w.restart(of, []whenidle.Action{wt.Action}, true)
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

func (w *Warden) logCarryOut(of ipc.Service, a whenidle.Action) {
	w.logOf(of).Info("core.wait", "carrying out an action", "kind", string(a.Kind), "module", a.Module,
		"reason", a.Reason)
}

// callback runs the module's named callback of a; false when none is
// registered.
func (w *Warden) callback(of ipc.Service, a whenidle.Action) bool {
	fn := w.idleFns[a.Module+"."+a.Name]
	if fn == nil {
		w.logOf(of).Warn("core.wait", "unknown_callback", "a waiting action names no registered callback",
			"module", a.Module, "callback", a.Name)
		return false
	}
	w.handle("core.wait", a.Module+"."+a.Name, func() { fn(of, a.Data) })
	return true
}

// restart carries out restarts and applies of the service with one restart of
// it: every apply's callback first, then the newly built spec goes to
// the keeper, which replaces the service, or, with no new spec, a restart
// does. An apply alone whose callbacks leave the spec as it is restarts
// nothing. Just before, NotifyRestart names every action the restart carries
// out, when it starts a run: the service runs, or it may start. A restart
// asked for at once (now) takes along the service's waiting restarts and
// applies, of every module, so the service does not restart again at idle.
func (w *Warden) restart(of ipc.Service, acts []whenidle.Action, now bool) {
	done, restart := w.prepare(of, acts)
	s, reported := w.facts.Service(of)
	running := reported && s.State == ipc.StateRunning
	if now && len(done) > 0 && (restart || running && w.specWaits(of)) {
		var along []whenidle.Action
		var keep []whenidle.Wait
		for _, wt := range w.waits[of] {
			if (wt.Kind == whenidle.Restart || wt.Kind == whenidle.Apply) && !wt.Same(acts[0]) {
				w.deleteWait(wt, func() {})
				along = append(along, wt.Action)
			} else {
				keep = append(keep, wt)
			}
		}
		w.setWaits(of, keep)
		d, r := w.prepare(of, along)
		done, restart = append(done, d...), restart || r
	}
	if len(done) == 0 {
		return
	}
	swap := w.specWaits(of)
	if (restart || swap) && slices.ContainsFunc(done, func(a whenidle.Action) bool { return a.OnPurpose }) {
		w.book.OnPurpose(of)
	}
	enabled, _ := w.facts.Enabled(of.Name)
	if running && (restart || swap) || restart && len(w.holds[of]) == 0 && enabled {
		n := whenidle.Restarting{Service: of, Module: done[0].Module, Reason: done[0].Reason}
		for _, a := range done[1:] {
			n.Also = append(n.Also, whenidle.Restarting{Service: of, Module: a.Module, Reason: a.Reason})
		}
		w.notify(whenidle.NotifyRestart, n)
	}
	switch {
	case running && (restart || swap) && w.stopFirst(of):
	case swap:
		w.swapSpec(of) // the keeper replaces the service with the new spec
	case restart:
		w.servers.RestartOf(of)
	}
}

// prepare logs each action and runs each apply's callback; it returns the
// actions carried out and whether one of them is a restart.
func (w *Warden) prepare(of ipc.Service, acts []whenidle.Action) (done []whenidle.Action, restart bool) {
	for _, a := range acts {
		w.logCarryOut(of, a)
		switch {
		case a.Kind == whenidle.Restart:
			restart = true
		case !w.callback(of, a):
			continue
		}
		done = append(done, a)
	}
	return done, restart
}

func (w *Warden) loadWaits() error {
	return w.tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT service_kind, service_name, kind, module, name, reason, data, since, on_purpose FROM waits ORDER BY since, rowid`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var wt whenidle.Wait
			var kind, data string
			var since int64
			if err := rows.Scan(&wt.Service.Kind, &wt.Service.Name, &kind, &wt.Module, &wt.Name, &wt.Reason, &data, &since, &wt.OnPurpose); err != nil {
				return err
			}
			wt.Kind, wt.Since = whenidle.ActionKind(kind), time.UnixMilli(since).UTC()
			if data != "" {
				wt.Data = json.RawMessage(data)
			}
			w.waits[wt.Service] = append(w.waits[wt.Service], wt)
		}
		return rows.Err()
	})
}
