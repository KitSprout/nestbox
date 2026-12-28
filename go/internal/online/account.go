package online

import (
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
)

// account is what the module keeps of the account a running service was started under.
// The account itself is a fact (facts.FactStartedUnder), which the module writes.
type account struct {
	recorded string    // what an earlier warden recorded of the run it saw
	since    time.Time // when this warden saw the run begin, or took it up
	waits    bool      // the first read of the login after that has not come yet
}

// askAccount asks for the read of the login that says which account the service, seen
// to begin just now, was started under. A server goes on under that account whoever
// logs in later, so only the first read that began after the start counts.
func (m *Module) askAccount(folder string) {
	m.c.Publish(facts.SetStartedUnder(ipc.Folder(folder), ""))
	m.state(folder).account = account{since: m.c.Now(), waits: true}
	m.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: folder, Reason: core.ServiceStarted})
}

// takeUpAccount takes the account recorded of a run that goes on, and asks where the
// warden before ended while the read was still to come. One of which nothing is
// recorded stays unknown until the next start: the login may have changed since.
func (m *Module) takeUpAccount(folder string) {
	if a := m.state(folder).account; a.waits {
		m.askAccount(folder)
	} else {
		m.c.Publish(facts.SetStartedUnder(ipc.Folder(folder), a.recorded))
	}
}

// forgetAccount forgets the account of a service that ended.
func (m *Module) forgetAccount(folder string) {
	m.state(folder).account = account{}
	m.c.Publish(facts.SetStartedUnder(ipc.Folder(folder), ""))
}

// onLoginRead gives the services that wait for it the account that a read of the login
// named. A read that began before a service was seen to begin says nothing of it, nor
// does one that failed. One that names no account settles that it is not known: a later
// one may be of another login.
func (m *Module) onLoginRead(data any) {
	r, ok := data.(core.LoginRead)
	if !ok || !r.Worked {
		return
	}
	for folder, s := range m.f {
		if !s.account.waits || r.Began.Before(s.account.since) {
			continue
		}
		s.account.waits = false
		m.c.Publish(facts.SetStartedUnder(ipc.Folder(folder), r.Organization))
		m.save(folder)
	}
}
