package selfupdate

import (
	"encoding/json"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

// standingBy is what the database keeps, as JSON, of an update asked for that
// stops all services, while it has not come to its switch: who asked, and what
// the user had asked for the running version's own update, which comes back
// when that one ends. Its members are named one by one: a type that writes its
// own JSON, embedded here, would leave Before out.
type standingBy struct {
	Type    string  `json:"type"` // as in the journal's asked_by, the last three of a session
	Folder  string  `json:"folder,omitempty"`
	Session string  `json:"session,omitempty"`
	Address string  `json:"address,omitempty"`
	Before  *before `json:"before,omitempty"`
}

type before struct {
	Forced string              `json:"forced"`
	Opts   coredecl.UpdateArgs `json:"opts"`
}

func (b standingBy) asker() switchlog.Asker {
	return switchlog.Asker{Type: b.Type, Folder: b.Folder, Session: b.Session, Address: b.Address}
}

func (m *Module) standing() standingBy {
	var by standingBy
	if err := json.Unmarshal([]byte(m.st.ForcedBy), &by); err != nil {
		m.c.Log().WarnErr("selfupdate.standing", err, "who asked for an update cannot be read")
		return standingBy{Type: switchlog.AskedByTerminal}
	}
	return by
}

// stand keeps the update to v in the database, for a warden that is started
// again; begun says that a service was stopped for it. dropStanding ends that.
// It is dropped before the switch begins: the data put back after a switch that
// failed must not begin it again.
func (m *Module) stand(v string, asked switchlog.Asker, begun bool) {
	by := standingBy{Type: asked.Type, Folder: asked.Folder, Session: asked.Session, Address: asked.Address}
	if m.st.ForcedBy != "" {
		by.Before = m.standing().Before
	} else if m.st.Forced != "" {
		by.Before = &before{m.st.Forced, m.st.Opts}
	}
	b, _ := json.Marshal(by) // texts always encode
	m.st.Forced, m.st.Opts, m.st.ForcedBy = v, coredecl.UpdateArgs{Now: begun}, string(b)
	m.saveState()
}

// dropStanding ends the update that stands in the database and gives back what
// was asked for before it.
func (m *Module) dropStanding() {
	if m.st.ForcedBy == "" {
		return
	}
	was := m.standing().Before
	m.st.Forced, m.st.Opts, m.st.ForcedBy = "", coredecl.UpdateArgs{}, ""
	if was != nil {
		m.st.Forced, m.st.Opts = was.Forced, was.Opts
	}
	m.saveState()
}

// dropUnbegun ends, at the warden's start, an update asked for that had only
// waited, since a host that was off for long converts nothing at its start, and
// one to a version that runs by now, as after an install that came before it.
func (m *Module) dropUnbegun() {
	v := m.st.Forced
	if m.st.ForcedBy == "" || m.st.Opts.Now && releases.Compare(v, m.c.Version()) > 0 {
		return
	}
	m.dropStanding()
	if releases.Compare(v, m.c.Version()) > 0 {
		m.dropped, m.droppedAt = v, m.st.LastCheck
	}
	m.c.Log().Info("selfupdate.standing", "an update asked for was dropped at the warden's start", "version", v)
}
