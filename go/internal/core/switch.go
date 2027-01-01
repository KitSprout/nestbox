package core

import (
	"bytes"
	"context"
	"encoding/json"

	"nestbox/internal/clock"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/switchlog"
)

// The warden's core and a switch of versions. The keeper drives the switch and
// writes its journal; the warden reads it at its start and at each switch_state,
// and at each health check while a switch is under way, and keeps it as a fact
// (facts.FactSwitch) for the modules.
//
// After a conversion the stored data goes back as it was when the new version
// does not start well, and what was written meanwhile is lost. Until the new
// version has passed, the warden therefore answers nobody: its socket is not
// open, so hooks leave their signals in the spool, which is not read either,
// and commands and tools say what the journal says.

// readSwitch reads the journal of the last switch. told is what the keeper says
// of the switch id, nil when it is read for another reason. What is told counts
// where the journal says less: it may be lost, unreadable, or without the end
// that could not be written down yet.
func (w *Warden) readSwitch(told *ipc.SwitchState, id string) {
	held := w.facts.Switch()
	j, err := switchlog.Read(w.o.Layout.SwitchJournal())
	if err != nil {
		w.log.WarnErr("core.switch", logx.Code(err, "journal_unreadable"), "the journal of the last switch of versions could not be read")
	}
	if told != nil {
		w.keeper.switchID = id
	}
	switch {
	case told != nil && (j == nil || j.ID != id && told.Result == nil):
		// The keeper drives a switch that the journal does not have.
		if held != nil && held.ID == id {
			j = held.Clone()
		} else {
			j = &switchlog.Journal{ID: id, To: told.To}
		}
		j.Begin(told.Stage, told.Since)
	case j == nil && (err != nil || held != nil && held.ID == w.keeper.switchID):
		return // what the keeper told stands
	case j == nil:
		if held != nil {
			w.changed(w.facts.Unset(facts.FactSwitch, ""))
		}
		return
	}
	switch {
	case j.Result != nil:
	case told != nil && told.Result != nil && j.ID == id:
		r := told.Result
		j.Result = &switchlog.Result{Outcome: r.Outcome, Stage: r.Stage, Code: r.Code, Detail: r.Detail, At: switchlog.At(r.At)}
	case held != nil && held.ID == j.ID && j.Kind != switchlog.KindClaude: // whose end its writer can take back
		j.Result = held.Result // told before
	}
	record := facts.SwitchRecord{Journal: j, Taken: j.Driver != nil || j.ID == w.keeper.switchID}
	if held == nil || w.facts.Switching() == nil && record.Taken || !sameJournal(held, j) {
		w.changed(w.facts.Set(facts.FactSwitch, "", record))
	}
}

// ReadSwitch reads the journal of a switch once more, for a module that has
// just written it.
func (s Services) ReadSwitch() { s.h.w.readSwitch(nil, "") }

// readSwitchAgain reads the journal of a switch that is under way as far as is
// known: install can end one by itself, and what the keeper told can be lost.
func (w *Warden) readSwitchAgain() {
	if w.facts.Switch().UnderWay() {
		w.readSwitch(nil, "")
		w.openSocket()
	}
}

func sameJournal(a, b *switchlog.Journal) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// notPassed says whether the stored data may still go back to what it was
// before a conversion.
func (w *Warden) notPassed() bool {
	j := w.facts.Switching()
	return j != nil && j.Stage == switchlog.StageStart && j.Converts()
}

// openSocket opens the local socket unless it is open or the new version has
// not passed yet.
func (w *Warden) openSocket() {
	if !w.o.Socket || w.sock != nil || w.closed || w.notPassed() {
		return
	}
	if w.o.BeforeSocket != nil && !w.dbRefused() {
		before := w.o.BeforeSocket
		w.o.BeforeSocket = nil
		before(w.set)
	}
	if err := w.serveSocket(); err != nil {
		w.log.Error("core.socket", logx.Code(err, "socket_failed"), "the local socket could not be opened")
	}
}

// unreadableIsNoStart tells the keeper, in the start of an update, that no first
// service will come online: this version does not read the data it finds.
func (w *Warden) unreadableIsNoStart(code string) {
	j := w.facts.Switching()
	if j == nil || j.Stage != switchlog.StageStart || j.Caller == switchlog.CallerInstall {
		return
	}
	w.sendKeeper(ipc.Message{Type: ipc.TypeSwitchCanary, Canary: &ipc.SwitchCanary{Reason: code}}, nil)
}

// firstModule and firstReason name, for the keeper alone, what keeps the other
// services waiting for the first one on a new version.
const (
	firstModule = "switch"
	firstReason = "first_service"
)

// StartFirst has the keeper start only this service until StartRest;
// one that runs is not stopped. No hold is recorded or shown for the others.
func (s Services) StartFirst(of ipc.Service) { s.startOnly(of, false) }

// StartAllBut has the keeper start every service but this one until StartRest; the
// zero service holds none back.
func (s Services) StartAllBut(last ipc.Service) { s.startOnly(last, true) }

func (s Services) startOnly(of ipc.Service, others bool) {
	s.h.w.keeper.first, s.h.w.keeper.others = of, others
	s.h.w.stateDirty = true
}

// StartRest lets the other services start too.
func (s Services) StartRest() { s.StartFirst(ipc.Service{}) }

// waitForFirst are the holds, for the keeper, of the services of specs that wait for
// the first one, or are the last themselves, and have no hold of their own.
func (w *Warden) waitForFirst(specs []ipc.LaunchSpec) []ipc.Hold {
	if w.keeper.first == (ipc.Service{}) {
		return nil
	}
	var out []ipc.Hold
	for _, s := range specs {
		if (s.Service == w.keeper.first) == w.keeper.others && !w.holds.Held(s.Service) {
			out = append(out, ipc.Hold{Service: s.Service, Module: firstModule, Reason: firstReason})
		}
	}
	return out
}

// lastAnswers lets out the answers already given, and that of a switch the
// keeper is still to acknowledge: it ends the warden right after it took the
// switch over. It waits for exitGrace at most.
func (w *Warden) lastAnswers() {
	ctx, cancel := clock.WithTimeout(context.Background(), w.clk, exitGrace)
	defer cancel()
	for w.keeper.handing > 0 {
		w.RunPending()
		if w.keeper.handing == 0 {
			break
		}
		select {
		case <-w.loop.Woken():
		case <-ctx.Done():
			return
		}
	}
	if w.sock != nil {
		w.sock.Written(ctx)
	}
}
