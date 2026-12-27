package selfupdate

import (
	"encoding/json"

	"nestbox/internal/core/coredecl"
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

// dropStanding ends an update that stands in the database, as one left by an
// install that came before it, and gives back what was asked for before it.
func (m *Module) dropStanding() {
	if m.st.ForcedBy == "" {
		return
	}
	var by standingBy
	err := json.Unmarshal([]byte(m.st.ForcedBy), &by)
	if err != nil {
		m.c.Log().WarnErr("selfupdate.standing", err, "who asked for an update cannot be read")
	}
	m.c.Log().Info("selfupdate.standing", "an update asked for was dropped at the warden's start", "version", m.st.Forced)
	m.st.Forced, m.st.Opts, m.st.ForcedBy = "", coredecl.UpdateArgs{}, ""
	if err == nil && by.Before != nil {
		m.st.Forced, m.st.Opts = by.Before.Forced, by.Before.Opts
	}
	m.saveState()
}
