// Package holds is what keeps a service from being started, and what waits for a service
// to be idle: both are stored, outlive the warden, and are carried out here.
package holds

import (
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// Warden is what the desk needs of the warden.
type Warden interface {
	Now() time.Time
	LogOf(of ipc.Service) *logx.Logger
	At(t time.Time, name string, f func())
	Post(f func())
	// Run runs a module's callback, named module.callback.
	Run(name string, f func())
	Tx(fn func(*store.Tx) error) error
	// Write runs one write about the service and then, once it is committed, after; also
	// where it failed, so that what was asked for holds all the same.
	Write(op, what string, fn func(*store.Tx) error, after func(), of ipc.Service)
	Facts() *facts.Facts
	// Changed says that the keeper's desired state is another now.
	Changed()
	// Exiting reports whether the warden was asked to end, KeeperTakes whether the
	// keeper takes messages by now.
	Exiting() bool
	KeeperTakes() bool
	// InJob reports whether a job runs that the module's action may not cut short.
	InJob(module, name string) bool
	// SpecSoon reports whether the service's launch spec cannot be built yet and is
	// still waited for, SpecReady whether it can be, SpecWaits whether a newly built one
	// waits for the next restart, which SwapSpec carries out with it: it replaces a service
	// that runs, and with start it starts one that waits out its restart delay.
	SpecSoon(of ipc.Service) bool
	SpecReady(of ipc.Service) bool
	SpecWaits(of ipc.Service) bool
	SwapSpec(of ipc.Service, start bool)
	// ReadFirst reports whether an input of the launch specs is too old for a start and
	// is read again now; then runs, in a message of its own, once every such input was.
	ReadFirst(then func()) bool
	// StopFirst makes a restart a stop and a start where a module has something to do
	// in between; false where none has.
	StopFirst(of ipc.Service) bool
	Stop(of ipc.Service)
	Restart(of ipc.Service)
	// OnPurpose says that the user has the service start.
	OnPurpose(of ipc.Service)
	// Restarting tells the modules of a restart that is about to be carried out.
	Restarting(r whenidle.Restarting)
}

// Desk keeps what holds a service from being started and what waits for it to be idle,
// and carries the waiting actions out.
type Desk struct {
	w     Warden
	holds map[ipc.Service]map[holdKey]time.Time
	waits map[ipc.Service][]whenidle.Wait
	fns   map[string]func(ipc.Service, []byte) // the modules' callbacks, by module.callback
	ofAll map[string]bool                      // those of them that wait for the sessions nestbox opened too
}

// New is a desk with nothing on it; Load reads what is stored.
func New(w Warden) *Desk {
	return &Desk{w: w, holds: map[ipc.Service]map[holdKey]time.Time{}, waits: map[ipc.Service][]whenidle.Wait{}, fns: map[string]func(ipc.Service, []byte){}, ofAll: map[string]bool{}}
}

// Load reads the holds and the waiting actions of the warden before.
func (d *Desk) Load() error {
	if err := d.loadHolds(); err != nil {
		return err
	}
	return d.loadWaits()
}

// OnIdle registers the module's callback of the name, given as module.callback.
func (d *Desk) OnIdle(name string, fn func(of ipc.Service, data []byte)) { d.fns[name] = fn }

// OfAll has the callback wait for the sessions of the folder that nestbox opened too.
func (d *Desk) OfAll(name string) { d.ofAll[name] = true }

type holdKey struct{ module, reason string }

// Hold is one reason that keeps a service from being started.
type Hold struct {
	Service        ipc.Service
	Module, Reason string
	Since          time.Time
}

// Of lists the service's holds, oldest first.
func (d *Desk) Of(of ipc.Service) []Hold {
	var out []Hold
	for k, since := range d.holds[of] {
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

// Own are the module's holds on the services of a kind, in no order.
func (d *Desk) Own(module, kind string) []Hold {
	var out []Hold
	for of := range d.holds {
		if of.Kind == kind {
			out = append(out, slices.DeleteFunc(d.Of(of), func(h Hold) bool { return h.Module != module })...)
		}
	}
	return out
}

// Held reports whether anything holds the service.
func (d *Desk) Held(of ipc.Service) bool { return len(d.holds[of]) > 0 }

// Hold adds a reason of the module, Release removes it, Drop removes every one.
func (d *Desk) Hold(module string, of ipc.Service, reason string) {
	k := holdKey{module, reason}
	if _, ok := d.holds[of][k]; ok {
		return
	}
	now := d.w.Now()
	d.w.Write("core.hold", "a hold could not be recorded", func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT OR IGNORE INTO holds (service_kind, service_name, module, reason, since) VALUES (?, ?, ?, ?, ?)`,
			of.Kind, of.Name, module, reason, now.UnixMilli())
		return err
	}, func() {
		if _, ok := d.holds[of][k]; ok {
			return
		}
		if d.holds[of] == nil {
			d.holds[of] = map[holdKey]time.Time{}
		}
		d.holds[of][k] = now
		d.w.Changed()
		d.w.LogOf(of).Info("core.hold", "service held", "module", module, "reason", reason)
	}, of)
}

func (d *Desk) Release(module string, of ipc.Service, reason string) {
	k := holdKey{module, reason}
	if _, ok := d.holds[of][k]; !ok {
		return
	}
	d.w.Write("core.hold", "a hold could not be removed", func(tx *store.Tx) error {
		_, err := tx.Exec(`DELETE FROM holds WHERE service_kind = ? AND service_name = ? AND module = ? AND reason = ?`,
			of.Kind, of.Name, module, reason)
		return err
	}, func() {
		if _, ok := d.holds[of][k]; !ok {
			return
		}
		delete(d.holds[of], k)
		if len(d.holds[of]) == 0 {
			delete(d.holds, of)
			if len(d.waits[of]) > 0 {
				d.CheckIdle(of) // a restart may have waited for the hold to end
			}
		}
		d.w.Changed()
		d.w.LogOf(of).Info("core.hold", "hold released", "module", module, "reason", reason)
	}, of)
}

func (d *Desk) Drop(of ipc.Service) {
	for k := range d.holds[of] {
		d.Release(k.module, of, k.reason)
	}
}

func (d *Desk) loadHolds() error {
	return d.w.Tx(func(tx *store.Tx) error {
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
			if d.holds[of] == nil {
				d.holds[of] = map[holdKey]time.Time{}
			}
			d.holds[of][holdKey{module, reason}] = time.UnixMilli(since).UTC()
		}
		return rows.Err()
	})
}

// All is every hold on a service of those that are meant, in the keeper's form and a
// fixed order.
func (d *Desk) All(meant func(ipc.Service) bool) []ipc.Hold {
	var out []ipc.Hold
	for _, of := range slices.SortedFunc(maps.Keys(d.holds), ipc.CompareServices) {
		for _, h := range d.Of(of) {
			if meant(of) {
				out = append(out, ipc.Hold{Service: of, Module: h.Module, Reason: h.Reason})
			}
		}
	}
	return out
}

// Waits lists the service's waiting actions, oldest first.
func (d *Desk) Waits(of ipc.Service) []whenidle.Wait { return slices.Clone(d.waits[of]) }

// Waiting reports whether anything waits for the service.
func (d *Desk) Waiting(of ipc.Service) bool { return len(d.waits[of]) > 0 }

// WhenIdle has the action carried out once the service is idle, or at once with a.Now.
func (d *Desk) WhenIdle(of ipc.Service, a whenidle.Action) {
	if a.Now {
		// What the user asked for is carried out with it.
		a.OnPurpose = a.OnPurpose || slices.ContainsFunc(d.waits[of], func(x whenidle.Wait) bool { return x.Same(a) && x.OnPurpose })
		d.CancelWait(of, a.Kind, a.Module, a.Name)
		d.carryOut(of, a)
		return
	}
	for _, x := range d.waits[of] {
		if x.Same(a) {
			// Merged: it keeps waiting from when it first did, with the
			// newest reason and data.
			x.Reason, x.Data, x.OnPurpose = a.Reason, a.Data, x.OnPurpose || a.OnPurpose
			d.saveWait(x, func() {
				for i := range d.waits[of] {
					if d.waits[of][i].Same(a) {
						d.waits[of][i].Reason, d.waits[of][i].Data, d.waits[of][i].OnPurpose = x.Reason, x.Data, x.OnPurpose
					}
				}
				d.CheckIdle(of)
			})
			return
		}
	}
	wt := whenidle.Wait{Service: of, Action: a, Since: clock.Calendar(d.w.Now())} // told after days
	d.saveWait(wt, func() {
		for _, x := range d.waits[of] {
			if x.Same(a) {
				return
			}
		}
		d.waits[of] = append(d.waits[of], wt)
		d.w.LogOf(of).Info("core.wait", "an action waits for the service to be idle", "kind", string(a.Kind),
			"module", a.Module, "reason", a.Reason)
		d.CheckIdle(of)
	})
}

// CheckIdle runs the service's waiting actions after the current message when
// it is idle already.
func (d *Desk) CheckIdle(of ipc.Service) {
	if !d.w.Facts().Busy(of) {
		d.w.Post(func() { d.Idle(of) })
	}
}

// CheckAll is CheckIdle for every service that something waits for.
func (d *Desk) CheckAll() {
	for of := range d.waits {
		d.CheckIdle(of)
	}
}

func (d *Desk) saveWait(wt whenidle.Wait, after func()) {
	d.w.Write("core.wait", "a waiting action could not be recorded", func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO waits (service_kind, service_name, kind, module, name, reason, data, since, on_purpose) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (service_kind, service_name, kind, module, name) DO UPDATE
			SET reason = excluded.reason, data = excluded.data, on_purpose = excluded.on_purpose`,
			wt.Service.Kind, wt.Service.Name, string(wt.Kind), wt.Module, wt.Name, wt.Reason, string(wt.Data), wt.Since.UnixMilli(), wt.OnPurpose)
		return err
	}, after, wt.Service)
}

func (d *Desk) deleteWait(wt whenidle.Wait, after func()) {
	d.w.Write("core.wait", "a waiting action could not be removed", func(tx *store.Tx) error {
		_, err := tx.Exec(`DELETE FROM waits WHERE service_kind = ? AND service_name = ? AND kind = ? AND module = ? AND name = ?`,
			wt.Service.Kind, wt.Service.Name, string(wt.Kind), wt.Module, wt.Name)
		return err
	}, after, wt.Service)
}

// CancelWait drops the module's waiting actions of the kind and name.
func (d *Desk) CancelWait(of ipc.Service, kind whenidle.ActionKind, module, name string) {
	for _, x := range d.waits[of] {
		if x.Kind == kind && x.Module == module && x.Name == name {
			d.deleteWait(x, func() {
				d.setWaits(of, slices.DeleteFunc(d.waits[of], func(y whenidle.Wait) bool {
					return y.Kind == kind && y.Module == module && y.Name == name
				}))
			})
		}
	}
}

func (d *Desk) setWaits(of ipc.Service, list []whenidle.Wait) {
	if len(list) == 0 {
		delete(d.waits, of)
		return
	}
	d.waits[of] = list
}

// Idle carries out the service's waiting actions, oldest first, if it is
// still idle. A restart, or an apply with its restart, waits on while the
// service is held and runs: carried out, it would stop the service
// and the hold would keep it from starting again. It runs once the last hold
// ends, or once the held service has ended by itself (a restart then stops
// nothing, and the next start takes the newest spec). Just after the warden's
// start they also wait a while for a launch spec that cannot be built yet, and
// always for an input of it that is too old for a start (HoldsWarden.ReadFirst). Those of some modules
// also wait for the jobs that may not be cut short (RestartsAfterJobs). The restarts and
// applies due now, of every module, are carried out by one restart.
func (d *Desk) Idle(of ipc.Service) {
	if d.w.Exiting() || d.w.Facts().Busy(of) {
		return
	}
	if !d.w.KeeperTakes() {
		return // kept in the database until the keeper takes messages
	}
	restarts := func(wt whenidle.Wait) bool { return wt.Kind == whenidle.Restart || wt.Kind == whenidle.Apply }
	// A switch of versions brings everything onto one version by itself, and
	// judges its first service meanwhile.
	later := d.heldRunning(of) || d.w.Facts().Restarting() != nil
	if !later && slices.ContainsFunc(d.waits[of], restarts) && d.w.SpecSoon(of) {
		later = true
		d.w.At(d.w.Now().Add(specLook), "idle_spec", func() { d.CheckIdle(of) })
	}
	if !later && slices.ContainsFunc(d.waits[of], restarts) {
		later = d.w.ReadFirst(func() { d.CheckIdle(of) })
	}
	var run, keep []whenidle.Wait
	for _, wt := range d.waits[of] {
		if restarts(wt) && (later || d.w.InJob(wt.Module, wt.Name)) ||
			d.ofAll[wt.Module+"."+wt.Name] && d.w.Facts().BusyOpened(of.Name) {
			keep = append(keep, wt)
		} else {
			run = append(run, wt)
		}
	}
	d.setWaits(of, keep)
	var together []whenidle.Action
	for _, wt := range run {
		d.deleteWait(wt, func() {})
		if restarts(wt) {
			together = append(together, wt.Action)
			continue
		}
		d.carryOut(of, wt.Action)
	}
	if len(together) > 0 {
		d.restart(of, together, false)
	}
}

// specLook is how often a waiting restart looks whether its service's launch
// spec can be built.
const specLook = time.Second

// heldRunning reports whether the service has a hold while it runs,
// or may run: one the keeper has not reported yet counts as running.
func (d *Desk) heldRunning(of ipc.Service) bool {
	if len(d.holds[of]) == 0 {
		return false
	}
	s, ok := d.w.Facts().Service(of)
	return !ok || s.State == ipc.StateRunning
}

func (d *Desk) carryOut(of ipc.Service, a whenidle.Action) {
	switch a.Kind {
	case whenidle.Restart, whenidle.Apply:
		d.restartNow(of, a)
	case whenidle.Stop:
		d.logCarryOut(of, a)
		d.w.Stop(of)
	case whenidle.Callback:
		d.logCarryOut(of, a)
		d.callback(of, a)
	}
}

// restartNow carries out a restart or an apply asked for at once. Where an
// input of the launch specs is too old for a start, it is recorded as one that
// waits, so that it can be cancelled and outlives the warden, and is carried
// out once the input was read again, idle or not; where the service is held by
// then and runs, it waits on as Idle has it.
func (d *Desk) restartNow(of ipc.Service, a whenidle.Action) {
	if !d.w.ReadFirst(func() { d.restartRead(of, a) }) {
		d.restart(of, []whenidle.Action{a}, true)
		return
	}
	a.Now = false
	d.WhenIdle(of, a)
}

// restartRead carries out a restart or an apply that waited for the inputs of
// the launch specs, unless it is carried out or cancelled by now.
func (d *Desk) restartRead(of ipc.Service, a whenidle.Action) {
	i := slices.IndexFunc(d.waits[of], func(wt whenidle.Wait) bool { return wt.Same(a) })
	if i < 0 || d.w.Exiting() || d.heldRunning(of) {
		return
	}
	wt := d.waits[of][i]
	d.deleteWait(wt, func() {})
	d.setWaits(of, slices.Delete(slices.Clone(d.waits[of]), i, i+1))
	d.restart(of, []whenidle.Action{wt.Action}, true)
}

func (d *Desk) logCarryOut(of ipc.Service, a whenidle.Action) {
	d.w.LogOf(of).Info("core.wait", "carrying out an action", "kind", string(a.Kind), "module", a.Module,
		"reason", a.Reason)
}

// callback runs the module's named callback of a; false when none is
// registered.
func (d *Desk) callback(of ipc.Service, a whenidle.Action) bool {
	fn := d.fns[a.Module+"."+a.Name]
	if fn == nil {
		d.w.LogOf(of).Warn("core.wait", "unknown_callback", "a waiting action names no registered callback",
			"module", a.Module, "callback", a.Name)
		return false
	}
	d.w.Run(a.Module+"."+a.Name, func() { fn(of, a.Data) })
	return true
}

// restart carries out restarts and applies of the service with one restart of
// it: every apply's callback first, then the newly built spec goes to
// the keeper, which replaces the service, or, with no new spec, a restart
// does. An apply alone whose callbacks leave the spec as it is restarts
// nothing, but for one that the user asked for of a service that ended by itself and
// waits for its next start: the keeper has the new spec by then, and the wait ends.
// Just before, NotifyRestart names every action the restart carries
// out, when it starts a run: the service runs, or it may start. A restart
// asked for at once (now) takes along the service's waiting restarts and
// applies, of every module, so the service does not restart again at idle.
func (d *Desk) restart(of ipc.Service, acts []whenidle.Action, now bool) {
	done, restart := d.prepare(of, acts)
	s, reported := d.w.Facts().Service(of)
	running, delayed := reported && s.State == ipc.StateRunning, reported && s.State == ipc.StateBackoff
	enabled, _ := d.w.Facts().Enabled(of.Name)
	restart = restart || delayed && enabled && !d.Held(of) && slices.ContainsFunc(done, func(a whenidle.Action) bool { return a.OnPurpose }) &&
		d.w.SpecReady(of)
	if now && len(done) > 0 && (restart || running && d.w.SpecWaits(of)) {
		var along []whenidle.Action
		var keep []whenidle.Wait
		for _, wt := range d.waits[of] {
			if (wt.Kind == whenidle.Restart || wt.Kind == whenidle.Apply) && !wt.Same(acts[0]) {
				d.deleteWait(wt, func() {})
				along = append(along, wt.Action)
			} else {
				keep = append(keep, wt)
			}
		}
		d.setWaits(of, keep)
		more, r := d.prepare(of, along)
		done, restart = append(done, more...), restart || r
	}
	if len(done) == 0 {
		return
	}
	swap := d.w.SpecWaits(of)
	if (restart || swap) && slices.ContainsFunc(done, func(a whenidle.Action) bool { return a.OnPurpose }) {
		d.w.OnPurpose(of)
	}
	if running && (restart || swap) || restart && len(d.holds[of]) == 0 && enabled {
		n := whenidle.Restarting{Service: of, Module: done[0].Module, Reason: done[0].Reason}
		for _, a := range done[1:] {
			n.Also = append(n.Also, whenidle.Restarting{Service: of, Module: a.Module, Reason: a.Reason})
		}
		d.w.Restarting(n)
	}
	switch {
	case running && (restart || swap) && d.w.StopFirst(of):
	case swap:
		d.w.SwapSpec(of, restart && delayed) // the keeper replaces the service with the new spec
	case restart:
		d.w.Restart(of)
	}
}

// prepare logs each action and runs each apply's callback; it returns the
// actions carried out and whether one of them is a restart.
func (d *Desk) prepare(of ipc.Service, acts []whenidle.Action) (done []whenidle.Action, restart bool) {
	for _, a := range acts {
		d.logCarryOut(of, a)
		switch {
		case a.Kind == whenidle.Restart:
			restart = true
		case !d.callback(of, a):
			continue
		}
		done = append(done, a)
	}
	return done, restart
}

func (d *Desk) loadWaits() error {
	return d.w.Tx(func(tx *store.Tx) error {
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
			d.waits[wt.Service] = append(d.waits[wt.Service], wt)
		}
		return rows.Err()
	})
}
