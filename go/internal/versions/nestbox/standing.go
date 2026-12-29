package nestbox

import (
	"nestbox/internal/core/coredecl"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

// before is what the user had asked for the running version's own update, which
// comes back when an update that stops all services ends without its switch.
type before struct {
	Forced string
	Opts   coredecl.UpdateArgs
	By     *switchlog.Asker
}

// stand keeps the update to v, which stops all services, in the database while it
// has not come to its switch, for a warden that is started
// again; begun says that a service was stopped for it. dropStanding ends that.
// It is dropped before the switch begins: the data put back after a switch that
// failed must not begin it again.
func (m *Part) stand(v string, asked switchlog.Asker, begun bool) {
	if !m.st.Standing {
		m.st.Before = nil
		if m.st.Forced != "" {
			m.st.Before = &before{m.st.Forced, m.st.Opts, m.st.By}
		}
	}
	m.st.Forced, m.st.Opts, m.st.By, m.st.Standing = v, coredecl.UpdateArgs{Now: begun}, &asked, true
	m.saveState()
}

// dropStanding ends the update that stands in the database and gives back what
// was asked for before it.
func (m *Part) dropStanding() {
	if !m.st.Standing {
		return
	}
	was := m.st.Before
	if was == nil {
		was = &before{}
	}
	m.st.Forced, m.st.Opts, m.st.By, m.st.Standing, m.st.Before = was.Forced, was.Opts, was.By, false, nil
	m.saveState()
}

// dropUnbegun ends, at the warden's start, an update asked for that had only
// waited, since a host that was off for long converts nothing at its start, and
// one to a version that runs by now, as after an install that came before it.
func (m *Part) dropUnbegun() {
	v := m.st.Forced
	if !m.st.Standing || m.st.Opts.Now && releases.Compare(v, m.c.Version()) > 0 {
		return
	}
	m.dropStanding()
	if releases.Compare(v, m.c.Version()) > 0 {
		m.dropped, m.droppedAt = v, m.st.LastCheck
	}
	m.c.Log().Info("nestbox.standing", "an update asked for was dropped at the warden's start", "version", v)
}
