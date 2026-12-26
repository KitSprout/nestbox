package selfupdate

import (
	"errors"
	"io/fs"
	"os"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// A switch of versions, driven by the keeper by its journal: the warden hands
// on the one that install has prepared, judges the first service on the new
// version (first.go) and tells how it ended. What the journal says is a fact of
// the core's (facts.FactSwitch).

// opSwitchBegin hands a prepared switch to the keeper; install alone asks for
// it, in a terminal or in a session.
const opSwitchBegin = "switch_begin"

// SwitchArgs are the arguments of switch_begin.
type SwitchArgs struct {
	Journal string `json:"journal"` // the absolute path of the journal
}

// SwitchReply is its answer, which holds nothing: that it is given says that
// the keeper took the switch over.
type SwitchReply struct{}

// The jobs that may not be cut short, by the names an answer gives them.
const (
	jobLoginRenewal = "login_renewal"
	jobUsageRead    = "usage_read"
)

// blockers are the names of the jobs by the module that runs them, where the
// two differ.
var blockers = map[string]string{"login": jobLoginRenewal}

// jobUnderWay names a job that the end of this warden would cut short, "" for
// none. A switch that the journal names is the keeper's to refuse.
func (m *Module) jobUnderWay() string {
	f := m.c.Facts()
	for _, by := range f.RestartBlockers() {
		if job := blockers[by]; job != "" {
			return job
		}
		return by
	}
	if m.readsUsage {
		return jobUsageRead
	}
	k := f.Keeper()
	onTrial := k.KnownGoodWarden != "" && k.KnownGoodWarden != m.c.Version() || k.Trial != nil && k.Trial.Version == k.Version
	if f.Switching() == nil && (onTrial || m.keeperAsked) {
		return core.JobSwitch
	}
	return ""
}

// switchBegin hands the journal's switch to the keeper and answers what the
// keeper answered. It judges nothing: install has checked the host.
func (m *Module) switchBegin(call *core.Call) {
	var a SwitchArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if job := m.jobUnderWay(); job != "" {
		call.Wait(job)
		return
	}
	call.Later()
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeSwitch, CID: call.CID, Journal: a.Journal}, func(r ipc.Message) {
		switch {
		case r.Error == "" && r.Code == "":
			call.Reply(nil)
		case r.Code == "": // a keeper of before the message
			call.Fail(&api.Error{Code: api.CodeUnknownOp, Exit: api.ExitError, Message: "The running keeper does not know a switch of versions: " + r.Error + "."})
		default:
			call.Fail(&api.Error{Code: r.Code, Exit: api.ExitError, Message: r.Error})
		}
	})
}

// switchChanged follows the journal: the end of a switch is told once, and what
// waited for it goes on.
func (m *Module) switchChanged() {
	m.lookAtFirst()
	if m.inStart() == nil {
		m.c.Services().StartRest() // whatever came of the first service
	}
	if j := m.c.Facts().Switch(); j != nil && j.Result != nil && j.Kind != switchlog.KindClaude {
		m.switchEnded(j)
	}
}

func (m *Module) switchEnded(j *switchlog.Journal) {
	r := j.Result
	if r.Outcome == switchlog.OutcomeDone {
		if v := m.c.Version(); j.To == v && j.From != v && j.From != "" && m.st.PreviousBin != j.From {
			m.st.PreviousBin = j.From // the keeper moved the link
			m.saveState()
			m.c.Notify(core.NotifySweep, nil)
		}
		return
	}
	install := j.Caller == switchlog.CallerInstall
	returned := r.Outcome == switchlog.OutcomeReturned
	// An install that stays or was refused says so itself, and what the user
	// ended is no failure.
	if !returned && install || r.Code == switchlog.CodeCancelled || m.wasTold(j.ID) {
		return
	}
	m.c.Log().Info("selfupdate.switch", "a switch to another nestbox version did not succeed", "version", j.To, "outcome", r.Outcome,
		"stage", r.Stage, "why", r.Code, "detail", r.Detail)
	form := formSwitch
	switch {
	case install:
	case r.Code == switchlog.CodeCutOff:
		form = formCutOff
	case r.Code == switchlog.CodeNoSpace || r.Code == switchlog.CodeNotRecorded:
		form = formDisk
	}
	err := m.c.Tx(func(*store.Tx) error {
		if !install && r.AgainstVersion() && (returned || tried(r.Stage)) && releases.ValidVersion(j.To) && j.To != m.c.Version() {
			m.setVersion(j.To, stateBad, r.Code, "")
		}
		if j.To == m.st.Forced {
			m.endOpts()
		}
		m.c.Emit(codeRolledBack, events.Occurrence{Key: j.ID, Form: form,
			Fields: map[string]string{"version": j.To, "stage": r.Stage, "code": r.Code, "detail": r.Detail}})
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("selfupdate.switch", err, "the end of a switch could not be recorded; the next warden tells it")
		return
	}
	m.markTold(j.ID)
}

// tried says whether a switch that failed in stage had run anything of the new
// version: before that nothing speaks against it.
func tried(stage string) bool {
	switch stage {
	case switchlog.StageWarden, switchlog.StageServices, switchlog.StageConvert, switchlog.StageStart:
		return true
	}
	return false
}

// wasTold says whether the end of the switch id was told already, by this
// warden or an earlier one; markTold notes it. The note is a file of its own
// that holds the id.
func (m *Module) wasTold(id string) bool {
	b, err := os.ReadFile(m.c.Layout().SwitchTold())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		m.c.Log().WarnErr("selfupdate.switch", err, "it could not be read whether the end of the last switch was told")
	}
	return m.told == id || string(b) == id
}

func (m *Module) markTold(id string) {
	m.told = id
	if err := fsx.WriteFile(m.c.Layout().SwitchTold(), []byte(id), layout.FileMode); err != nil {
		m.c.Log().WarnErr("selfupdate.switch", err, "it could not be noted that the end of the switch was told; the next warden tells it again")
	}
}
