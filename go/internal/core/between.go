package core

import (
	"nestbox/internal/ipc"
)

// A restart that has something to do while the service is stopped. The keeper restarts a
// service in one step, so such a restart is a stop, with the service held for the keeper
// alone, and a start by the desired state once it has ended. A module does its part when
// its launch spec goes to the keeper (SpecDraft.Taken). Nothing of this is stored: a
// warden that ends in between leaves a service that the next one has started.

// BetweenRuns contributes whether something is to be done for a folder between the end of
// its service and the next start, and what is done before the keeper is asked for a start
// by itself, with the spec that it holds.
func BetweenRuns(wants func(folder string) bool, start func(folder string)) Part {
	return Part{func(h *handle) { h.w.between = append(h.w.between, betweenPart{wants, start}) }}
}

type betweenPart struct {
	wants func(folder string) bool
	start func(folder string)
}

// beforeStart has the modules do their part before a start of a service that does not run.
func (w *Warden) beforeStart(of ipc.Service) {
	folder, ok := of.Folder()
	if !ok || w.serviceRuns(of) {
		return
	}
	for _, p := range w.between {
		w.handle("core.between", folder, func() { p.start(folder) })
	}
}

const (
	betweenModule = "core"
	betweenReason = "between_runs"
)

// stopFirst makes a restart of the service, which runs, a stop and a start, where a
// module has something to do in between; false where none has.
func (w *Warden) stopFirst(of ipc.Service) bool {
	folder, ok := of.Folder()
	if !ok || !w.servers.KeeperHolds(of) || w.keeper.between[of] != 0 {
		return ok && w.keeper.between[of] != 0
	}
	wants := false
	for _, p := range w.between {
		w.handle("core.between", folder, func() { wants = wants || p.wants(folder) })
	}
	if !wants {
		return false
	}
	if w.keeper.between == nil {
		w.keeper.between = map[ipc.Service]betweenRuns{}
	}
	w.keeper.between[of] = toStop
	w.stateDirty = true
	return true
}

// betweenRuns is how far such a restart is.
type betweenRuns int

const (
	toStop   betweenRuns = iota + 1 // the keeper is to hold it, and then to stop it
	stopping                        // it was asked to
)

// heldBetween are the holds, for the keeper, of the services that are between two runs.
func (w *Warden) heldBetween(specs []ipc.LaunchSpec) (out []ipc.Hold) {
	for _, s := range specs {
		if w.keeper.between[s.Service] != 0 {
			out = append(out, ipc.Hold{Service: s.Service, Module: betweenModule, Reason: betweenReason})
		}
	}
	return out
}

// stopHeld stops the services that the keeper holds by now, so that none starts again.
func (w *Warden) stopHeld() {
	for of, at := range w.keeper.between {
		if at == toStop {
			w.keeper.between[of] = stopping
			w.servers.StopOf(of)
		}
	}
}

// endBetween lets a service start again that has stopped.
func (w *Warden) endBetween(s ipc.ServiceProc) {
	if w.keeper.between[s.Service] == stopping && !w.serviceRuns(s.Service) {
		delete(w.keeper.between, s.Service)
		w.stateDirty = true
	}
}
