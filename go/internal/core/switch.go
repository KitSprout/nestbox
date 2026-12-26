package core

import (
	"context"

	"nestbox/internal/clock"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/switchlog"
)

// The warden's core and a switch of versions. The keeper drives the switch and
// writes its journal; the warden reads it at its start and at each switch_state
// and keeps it as a fact (facts.FactSwitch) for the modules.
//
// After a conversion the stored data goes back as it was when the new version
// does not start well, and what was written meanwhile is lost. Until the new
// version has passed, the warden therefore answers nobody: its socket is not
// open, so hooks leave their signals in the spool, which is not read either,
// and commands and tools say what the journal says.

// readSwitch reads the journal of the last switch. told is what the keeper says
// of it, nil at the start: an end that could not be written down yet counts.
func (w *Warden) readSwitch(told *ipc.SwitchState) {
	j, err := switchlog.Read(w.o.Layout.SwitchJournal())
	if err != nil {
		w.log.WarnErr("core.switch", logx.Code(err, "journal_unreadable"), "the journal of the last switch of versions could not be read")
		return
	}
	if j == nil {
		return
	}
	if told != nil && told.Result != nil && j.Result == nil && j.To == told.To {
		r := told.Result
		j.Result = &switchlog.Result{Outcome: r.Outcome, Stage: r.Stage, Code: r.Code, Detail: r.Detail, At: switchlog.At(r.At)}
	}
	w.changed(w.facts.Set(facts.FactSwitch, "", j))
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

// StartFirst has the keeper start only this service, folder's, until StartRest;
// one that runs is not stopped. No hold is recorded or shown for the others.
func (s Services) StartFirst(folder string) {
	s.h.w.keeper.first = folder
	s.h.w.stateDirty = true
}

// StartRest lets the other services start too.
func (s Services) StartRest() { s.StartFirst("") }

// waitForFirst are the holds, for the keeper, of the services of specs that
// wait for the first one and have no hold of their own.
func (w *Warden) waitForFirst(specs []ipc.LaunchSpec) []ipc.Hold {
	if w.keeper.first == "" {
		return nil
	}
	var out []ipc.Hold
	for _, s := range specs {
		if s.Folder != w.keeper.first && len(w.holds[s.Folder]) == 0 {
			out = append(out, ipc.Hold{Folder: s.Folder, Module: firstModule, Reason: firstReason})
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
		case <-w.q.wake:
		case <-ctx.Done():
			return
		}
	}
	if w.sock != nil {
		w.sock.Written(ctx)
	}
}
