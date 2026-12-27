package core

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/ipc"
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

// Services is a module's control of the folders' services: holds that keep a
// service from being started, actions that wait for its folder to be idle,
// the launch specs and messages to the keeper.
type Services struct{ h *handle }

func (h *handle) Services() Services { return Services{h} }

// Hold adds a reason of the module that keeps the folder's service from being
// started; Release removes it. Both persist and reach the keeper's desired
// state.
func (s Services) Hold(folder, reason string)    { s.h.w.hold(s.h.module, folder, reason) }
func (s Services) Release(folder, reason string) { s.h.w.release(s.h.module, folder, reason) }

// Holds and Waits read a folder's holds and waiting actions, every module's,
// oldest first.
func (s Services) Holds(folder string) []Hold          { return s.h.w.Holds(folder) }
func (s Services) Waits(folder string) []whenidle.Wait { return s.h.w.Waits(folder) }

// WhenIdle carries out a once the folder is idle, or at once with a.Now. A
// Restart or Apply also waits while the folder is held and its service runs
// (a hold restarts nothing). Waiting actions survive a warden restart.
func (s Services) WhenIdle(folder string, a whenidle.Action) {
	a.Module = s.h.module
	s.h.w.whenIdle(folder, a)
}

// CancelWait drops the module's waiting actions of a kind (and name, for a
// callback) on the folder.
func (s Services) CancelWait(folder string, kind whenidle.ActionKind, name string) {
	s.h.w.cancelWait(folder, kind, s.h.module, name)
}

// InvalidateSpecs says an input of the launch specs changed, so they are
// assembled again and sent to the keeper when they differ.
func (s Services) InvalidateSpecs() { s.h.w.stateDirty = true }

// SpecWaits reports whether a newly built launch spec of the folder waits for
// its service's next restart: a restart now would start the service with it.
func (s Services) SpecWaits(folder string) bool { return s.h.w.specWaits(folder) }

// Keeper sends a message to the keeper; done, when not nil, gets its answer
// (ack or output).
func (s Services) Keeper(m ipc.Message, done func(ipc.Message)) { s.h.w.sendKeeper(m, done) }

type holdKey struct{ module, reason string }

// Hold is one reason that keeps a folder's service from being started.
type Hold struct {
	Folder, Module, Reason string
	Since                  time.Time
}

// Holds lists the folder's holds, oldest first.
func (w *Warden) Holds(folder string) []Hold {
	var out []Hold
	for k, since := range w.holds[folder] {
		out = append(out, Hold{Folder: folder, Module: k.module, Reason: k.reason, Since: since})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Since.Equal(out[j].Since) {
			return out[i].Since.Before(out[j].Since)
		}
		return out[i].Module+out[i].Reason < out[j].Module+out[j].Reason
	})
	return out
}

func (w *Warden) hold(module, folder, reason string) {
	k := holdKey{module, reason}
	if _, ok := w.holds[folder][k]; ok {
		return
	}
	now := w.clk.Now()
	w.write("core.hold", "a hold could not be recorded", func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT OR IGNORE INTO holds (folder, module, reason, since) VALUES (?, ?, ?, ?)`,
			folder, module, reason, now.UnixMilli())
		return err
	}, func() {
		if _, ok := w.holds[folder][k]; ok {
			return
		}
		if w.holds[folder] == nil {
			w.holds[folder] = map[holdKey]time.Time{}
		}
		w.holds[folder][k] = now
		w.stateDirty = true
		w.log.Info("core.hold", "folder held", "folder", folder, "module", module, "reason", reason)
	}, "folder", folder)
}

func (w *Warden) release(module, folder, reason string) {
	k := holdKey{module, reason}
	if _, ok := w.holds[folder][k]; !ok {
		return
	}
	w.write("core.hold", "a hold could not be removed", func(tx *store.Tx) error {
		_, err := tx.Exec(`DELETE FROM holds WHERE folder = ? AND module = ? AND reason = ?`, folder, module, reason)
		return err
	}, func() {
		if _, ok := w.holds[folder][k]; !ok {
			return
		}
		delete(w.holds[folder], k)
		if len(w.holds[folder]) == 0 {
			delete(w.holds, folder)
			if len(w.waits[folder]) > 0 {
				w.checkIdle(folder) // a restart may have waited for the hold to end
			}
		}
		w.stateDirty = true
		w.log.Info("core.hold", "hold released", "folder", folder, "module", module, "reason", reason)
	}, "folder", folder)
}

func (w *Warden) dropHolds(folder string) {
	for k := range w.holds[folder] {
		w.release(k.module, folder, k.reason)
	}
}

func (w *Warden) loadHolds() error {
	return w.tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT folder, module, reason, since FROM holds`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var folder, module, reason string
			var since int64
			if err := rows.Scan(&folder, &module, &reason, &since); err != nil {
				return err
			}
			if w.holds[folder] == nil {
				w.holds[folder] = map[holdKey]time.Time{}
			}
			w.holds[folder][holdKey{module, reason}] = time.UnixMilli(since).UTC()
		}
		return rows.Err()
	})
}

// allHolds is every hold in the keeper's form, in a fixed order.
func (w *Warden) allHolds() []ipc.Hold {
	var out []ipc.Hold
	var folders []string
	for f := range w.holds {
		folders = append(folders, f)
	}
	sort.Strings(folders)
	for _, f := range folders {
		for _, h := range w.Holds(f) {
			out = append(out, ipc.Hold{Service: ipc.Folder(f), Module: h.Module, Reason: h.Reason})
		}
	}
	return out
}

// Waits lists the folder's waiting actions, oldest first.
func (w *Warden) Waits(folder string) []whenidle.Wait { return slices.Clone(w.waits[folder]) }

func (w *Warden) whenIdle(folder string, a whenidle.Action) {
	if a.Now {
		w.cancelWait(folder, a.Kind, a.Module, a.Name)
		w.carryOut(folder, a)
		return
	}
	for _, x := range w.waits[folder] {
		if x.Same(a) {
			// Merged: it keeps waiting from when it first did, with the
			// newest reason and data.
			x.Reason, x.Data = a.Reason, a.Data
			w.saveWait(x, func() {
				for i := range w.waits[folder] {
					if w.waits[folder][i].Same(a) {
						w.waits[folder][i].Reason, w.waits[folder][i].Data = a.Reason, a.Data
					}
				}
				w.checkIdle(folder)
			})
			return
		}
	}
	wt := whenidle.Wait{Folder: folder, Action: a, Since: clock.Calendar(w.clk.Now())} // told after days
	w.saveWait(wt, func() {
		for _, x := range w.waits[folder] {
			if x.Same(a) {
				return
			}
		}
		w.waits[folder] = append(w.waits[folder], wt)
		w.log.Info("core.wait", "an action waits for the folder to be idle", "folder", folder, "kind", string(a.Kind),
			"module", a.Module, "reason", a.Reason)
		w.checkIdle(folder)
	})
}

// checkIdle runs the folder's waiting actions after the current message when
// it is idle already.
func (w *Warden) checkIdle(folder string) {
	if !w.facts.Busy(folder) {
		w.post(func() { w.folderIdle(folder) })
	}
}

func (w *Warden) saveWait(wt whenidle.Wait, after func()) {
	w.write("core.wait", "a waiting action could not be recorded", func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO waits (folder, kind, module, name, reason, data, since) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (folder, kind, module, name) DO UPDATE SET reason = excluded.reason, data = excluded.data`,
			wt.Folder, string(wt.Kind), wt.Module, wt.Name, wt.Reason, string(wt.Data), wt.Since.UnixMilli())
		return err
	}, after, "folder", wt.Folder)
}

func (w *Warden) deleteWait(wt whenidle.Wait, after func()) {
	w.write("core.wait", "a waiting action could not be removed", func(tx *store.Tx) error {
		_, err := tx.Exec(`DELETE FROM waits WHERE folder = ? AND kind = ? AND module = ? AND name = ?`,
			wt.Folder, string(wt.Kind), wt.Module, wt.Name)
		return err
	}, after, "folder", wt.Folder)
}

func (w *Warden) cancelWait(folder string, kind whenidle.ActionKind, module, name string) {
	for _, x := range w.waits[folder] {
		if x.Kind == kind && x.Module == module && x.Name == name {
			w.deleteWait(x, func() {
				w.setWaits(folder, slices.DeleteFunc(w.waits[folder], func(y whenidle.Wait) bool {
					return y.Kind == kind && y.Module == module && y.Name == name
				}))
			})
		}
	}
}

func (w *Warden) setWaits(folder string, list []whenidle.Wait) {
	if len(list) == 0 {
		delete(w.waits, folder)
		return
	}
	w.waits[folder] = list
}

// folderIdle carries out the folder's waiting actions, oldest first, if it is
// still idle. A restart, or an apply with its restart, waits on while the
// folder is held and its service runs: carried out, it would stop the service
// and the hold would keep it from starting again. It runs once the last hold
// ends, or once the held service has ended by itself (a restart then stops
// nothing, and the next start takes the newest spec). Just after the warden's
// start they also wait a while for a launch spec that cannot be built yet, and
// always for an input of it that is too old for a start (readFirst). The restarts and
// applies due now, of every module, are carried out by one restart.
func (w *Warden) folderIdle(folder string) {
	if w.exiting || w.facts.Busy(folder) {
		return
	}
	if w.o.KeeperLink != nil && !w.keeper.said {
		return // kept in the database until the keeper takes messages
	}
	restarts := func(wt whenidle.Wait) bool { return wt.Kind == whenidle.Restart || wt.Kind == whenidle.Apply }
	// A switch of versions brings everything onto one version by itself, and
	// judges its first service meanwhile.
	later := w.heldRunning(folder) || w.facts.Restarting() != nil
	if !later && slices.ContainsFunc(w.waits[folder], restarts) && w.specSoon(folder) {
		later = true
		w.at(w.clk.Now().Add(specLook), Act, "idle_spec", func() { w.checkIdle(folder) })
	}
	if !later && slices.ContainsFunc(w.waits[folder], restarts) {
		later = w.readFirst(func() { w.checkIdle(folder) })
	}
	var run, keep []whenidle.Wait
	for _, wt := range w.waits[folder] {
		if later && restarts(wt) {
			keep = append(keep, wt)
		} else {
			run = append(run, wt)
		}
	}
	w.setWaits(folder, keep)
	var together []whenidle.Action
	for _, wt := range run {
		w.deleteWait(wt, func() {})
		if restarts(wt) {
			together = append(together, wt.Action)
			continue
		}
		w.carryOut(folder, wt.Action)
	}
	if len(together) > 0 {
		w.restart(folder, together, false)
	}
}

// specLook is how often a waiting restart looks whether its folder's launch
// spec can be built.
const specLook = time.Second

// specSoon reports whether the folder's launch spec cannot be built yet and
// this warden has not waited long for it: a restart now would start the
// service with the spec it runs already, and the new one need another.
func (w *Warden) specSoon(folder string) bool {
	if !w.clk.Now().Before(w.keeper.specsBy) {
		return false
	}
	_, why := w.buildSpec(folder)
	return why != "" && why != noExecutable
}

// heldRunning reports whether the folder has a hold while its service runs,
// or may run: one the keeper has not reported yet counts as running.
func (w *Warden) heldRunning(folder string) bool {
	if len(w.holds[folder]) == 0 {
		return false
	}
	s, ok := w.facts.Service(folder)
	return !ok || s.State == ipc.StateRunning
}

func (w *Warden) carryOut(folder string, a whenidle.Action) {
	switch a.Kind {
	case whenidle.Restart, whenidle.Apply:
		w.restartNow(folder, a)
	case whenidle.Stop:
		w.logCarryOut(folder, a)
		w.sendKeeper(ipc.Message{Type: ipc.TypeStop, Service: ipc.Folder(folder), Mode: ipc.StopGraceful}, nil)
	case whenidle.Callback:
		w.logCarryOut(folder, a)
		w.callback(folder, a)
	}
}

// restartNow carries out a restart or an apply asked for at once. Where an
// input of the launch specs is too old for a start, it is recorded as one that
// waits, so that it can be cancelled and outlives the warden, and is carried
// out once the input was read again, idle or not; where the folder is held by
// then and its service runs, it waits on as folderIdle has it.
func (w *Warden) restartNow(folder string, a whenidle.Action) {
	if !w.readFirst(func() { w.restartRead(folder, a) }) {
		w.restart(folder, []whenidle.Action{a}, true)
		return
	}
	a.Now = false
	w.whenIdle(folder, a)
}

// restartRead carries out a restart or an apply that waited for the inputs of
// the launch specs, unless it is carried out or cancelled by now.
func (w *Warden) restartRead(folder string, a whenidle.Action) {
	i := slices.IndexFunc(w.waits[folder], func(wt whenidle.Wait) bool { return wt.Same(a) })
	if i < 0 || w.exiting || w.heldRunning(folder) {
		return
	}
	wt := w.waits[folder][i]
	w.deleteWait(wt, func() {})
	w.setWaits(folder, slices.Delete(slices.Clone(w.waits[folder]), i, i+1))
	w.restart(folder, []whenidle.Action{wt.Action}, true)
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

func (w *Warden) logCarryOut(folder string, a whenidle.Action) {
	w.log.Info("core.wait", "carrying out an action", "folder", folder, "kind", string(a.Kind), "module", a.Module,
		"reason", a.Reason)
}

// callback runs the module's named callback of a; false when none is
// registered.
func (w *Warden) callback(folder string, a whenidle.Action) bool {
	fn := w.idleFns[a.Module+"."+a.Name]
	if fn == nil {
		w.log.Warn("core.wait", "unknown_callback", "a waiting action names no registered callback",
			"folder", folder, "module", a.Module, "name", a.Name)
		return false
	}
	w.handle("core.wait", a.Module+"."+a.Name, func() { fn(folder, a.Data) })
	return true
}

// restart carries out restarts and applies of the folder with one restart of
// its service: every apply's callback first, then the newly built spec goes to
// the keeper, which replaces the service, or, with no new spec, a restart
// does. An apply alone whose callbacks leave the spec as it is restarts
// nothing. Just before, NotifyRestart names every action the restart carries
// out, when it starts a run: the service runs, or it may start. A restart
// asked for at once (now) takes along the folder's waiting restarts and
// applies, of every module, so the service does not restart again at idle.
func (w *Warden) restart(folder string, acts []whenidle.Action, now bool) {
	done, restart := w.prepare(folder, acts)
	s, reported := w.facts.Service(folder)
	running := reported && s.State == ipc.StateRunning
	if now && len(done) > 0 && (restart || running && w.specWaits(folder)) {
		var along []whenidle.Action
		var keep []whenidle.Wait
		for _, wt := range w.waits[folder] {
			if (wt.Kind == whenidle.Restart || wt.Kind == whenidle.Apply) && !wt.Same(acts[0]) {
				w.deleteWait(wt, func() {})
				along = append(along, wt.Action)
			} else {
				keep = append(keep, wt)
			}
		}
		w.setWaits(folder, keep)
		d, r := w.prepare(folder, along)
		done, restart = append(done, d...), restart || r
	}
	if len(done) == 0 {
		return
	}
	swap := w.specWaits(folder)
	enabled, _ := w.facts.Enabled(folder)
	if running && (restart || swap) || restart && len(w.holds[folder]) == 0 && enabled {
		n := whenidle.Restarting{Folder: folder, Module: done[0].Module, Reason: done[0].Reason}
		for _, a := range done[1:] {
			n.Also = append(n.Also, whenidle.Restarting{Folder: folder, Module: a.Module, Reason: a.Reason})
		}
		w.notify(whenidle.NotifyRestart, n)
	}
	switch {
	case swap:
		w.swapSpec(folder) // the keeper replaces the service with the new spec
	case restart:
		w.sendKeeper(ipc.Message{Type: ipc.TypeRestart, Service: ipc.Folder(folder)}, nil)
	}
}

// prepare logs each action and runs each apply's callback; it returns the
// actions carried out and whether one of them is a restart.
func (w *Warden) prepare(folder string, acts []whenidle.Action) (done []whenidle.Action, restart bool) {
	for _, a := range acts {
		w.logCarryOut(folder, a)
		switch {
		case a.Kind == whenidle.Restart:
			restart = true
		case !w.callback(folder, a):
			continue
		}
		done = append(done, a)
	}
	return done, restart
}

func (w *Warden) loadWaits() error {
	return w.tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT folder, kind, module, name, reason, data, since FROM waits ORDER BY since, rowid`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var wt whenidle.Wait
			var kind, data string
			var since int64
			if err := rows.Scan(&wt.Folder, &kind, &wt.Module, &wt.Name, &wt.Reason, &data, &since); err != nil {
				return err
			}
			wt.Kind, wt.Since = whenidle.ActionKind(kind), time.UnixMilli(since).UTC()
			if data != "" {
				wt.Data = json.RawMessage(data)
			}
			w.waits[wt.Folder] = append(w.waits[wt.Folder], wt)
		}
		return rows.Err()
	})
}
