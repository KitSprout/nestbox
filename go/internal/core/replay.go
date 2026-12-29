package core

import (
	"time"

	"nestbox/internal/core/facts"
	"nestbox/internal/core/socket"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/proc"
)

// trackHeld keeps the map of held services current on every change of a
// service's process state.
func (w *Warden) trackHeld(h *handle) {
	empty := map[int]heldService{}
	w.held.Store(&empty)
	h.On(OnService(facts.FactService, decl.HoldsSessions, Observe, func(facts.Change) {
		m := map[int]heldService{}
		for _, f := range w.facts.Folders() {
			if s, ok := w.facts.Service(ipc.Folder(f)); ok && s.PID > 0 && s.State == ipc.StateRunning {
				m[s.PID] = heldService{folder: f, start: s.Start, run: s.Run}
			}
		}
		w.held.Store(&m)
	}))
}

// heldService reads the held service of pid; safe from any goroutine.
func (w *Warden) heldService(pid int) (heldService, bool) {
	m := w.held.Load()
	if m == nil {
		return heldService{}, false
	}
	s, ok := (*m)[pid]
	return s, ok
}

// heldFolder is the folder of the held service pid that started at start, a
// start named run (what either side does not know is not compared); safe from
// any goroutine.
func (w *Warden) heldFolder(pid int, start time.Time, run string) (string, bool) {
	s, ok := w.heldService(pid)
	known := s.run != "" && run != "" || !s.start.IsZero() && !start.IsZero()
	if !ok || known && !(proc.Info{Start: s.start, Run: s.run}).Is(start, run) {
		return "", false
	}
	return s.folder, true
}

// ReplayResult says what became of a spooled signal.
type ReplayResult int

const (
	ReplayPlaced   ReplayResult = iota + 1 // handed to the event's subscribers
	ReplayRepeated                         // its id was already taken; dropped
	ReplayUnplaced                         // no held service above its session; dropped
	ReplayLater                            // it may be of a session that nestbox is opening; to be kept and tried later
	ReplayNotReady                         // the keeper has not said which services it holds, or a new version has not passed; try later
)

// ReplaySignal places a spooled signal by its recorded ancestors (a
// session whose parent is a service the keeper holds now, started at the
// recorded time), drops it when its id was already taken, and hands it to
// the event's subscribers as a hook signal of that session at its
// recorded time. It runs in the loop.
func (w *Warden) ReplaySignal(sp socket.Spooled) ReplayResult {
	if w.o.KeeperLink != nil && !w.servicesKnown.Load() || w.notPassed() {
		return ReplayNotReady
	}
	folder, session := socket.PlaceSpooled(sp.Ancestors, w.heldFolder)
	own, background := socket.PlaceOpened(sp.Ancestors, w.opened)
	if background {
		folder, session = own.Folder, own.ID
	}
	if folder == "" {
		if opening, _ := w.opened.Opening(""); opening {
			return ReplayLater
		}
		return ReplayUnplaced
	}
	if !w.signalIDs.Take(sp.ID) {
		return ReplayRepeated
	}
	s := Signal{Event: sp.Event, ID: sp.ID, Folder: folder, Session: session, Background: background, At: sp.At, Payload: sp.Payload}
	for _, sub := range w.signalSubs[sp.Event] {
		w.handle("core.signal", sub.module, func() { sub.fn(s) })
	}
	return ReplayPlaced
}

func (h *handle) ReplaySignal(s socket.Spooled) ReplayResult { return h.w.ReplaySignal(s) }

func (h *handle) SpooledIn(s socket.Spooled) (folder, session string) {
	return socket.PlaceSpooled(s.Ancestors, h.w.heldFolder)
}
