package core

import (
	"slices"

	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
)

// The servers of folders that another than the keeper holds (serverholder.Other). What
// it tells of them goes the way of what the keeper tells, so that nothing after the
// facts knows who holds a server.

// connectServers takes up what the holder beside the keeper has already.
func (w *Warden) connectServers() {
	if w.dbRefused() {
		return
	}
	for _, h := range w.servers.Connect(func(p ipc.ServiceProc) {
		w.post(func() { w.handle("core.server", p.Name, func() { w.toldServer(p) }) })
	}) {
		w.changed(w.facts.SetOf(facts.FactSpec, h.Spec.Service, h.Spec))
		if w.servers.Told(h.State) {
			w.book.HearBeside(w.serviceState(h.State), true)
		}
	}
}

func (w *Warden) toldServer(p ipc.ServiceProc) {
	if w.servers.Told(p) {
		w.book.HearBeside(w.serviceState(p), false)
	}
}

// wantServers has the servers of the holder beside the keeper follow the desired
// state: specs are those of the listed folders among them.
func (w *Warden) wantServers(specs []ipc.LaunchSpec) {
	var gone []string
	for _, of := range w.facts.Services(facts.FactSpec) {
		if !w.servers.KeeperHolds(of) && !slices.Contains(w.facts.Folders(), of.Name) {
			gone = append(gone, of.Name)
		}
	}
	slices.Sort(gone)
	if !w.servers.Want(specs, gone) {
		return
	}
	for _, s := range specs {
		w.changed(w.facts.SetOf(facts.FactSpec, s.Service, s))
	}
	for _, folder := range gone {
		w.changed(w.facts.UnsetOf(facts.FactSpec, ipc.Folder(folder)))
	}
}
