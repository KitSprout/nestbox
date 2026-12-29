package claude

import (
	"slices"
	"strings"
	"time"

	"nestbox/internal/versions/claude/rollout"
)

// Stuck says why the version being tried gets no verdict for now, which may take days; ""
// where none is tried or nothing stands against it.
func (m *Part) Stuck() string {
	switch {
	case m.ro.Over() || m.ro.Stage == rollout.Back:
		return ""
	case m.cannotTry() != "":
		return m.cannotTry()
	case rollout.Stuck(m.ro, m.observe()):
		return m.ro.Version + " cannot be tried now, since " + strings.Join(m.ro.Again, ", ") + " could not be restarted"
	case m.outageLasts():
		return m.ro.Version + " cannot be tried now, since nothing can be reached from this host"
	}
	return ""
}

// noteOutage keeps since when the host's network, without which no version is judged, is
// down while one is tried.
func (m *Part) noteOutage() {
	switch {
	case !rollout.Outage(m.ro, m.observe()):
		m.outage = time.Time{}
	case m.outage.IsZero():
		m.outage = m.c.Now()
	}
}

// outageLasts says whether it has been down for as long as a service has to come online.
func (m *Part) outageLasts() bool {
	return !m.outage.IsZero() && !m.c.Now().Before(m.outage.Add(m.scaledOnlineWait()))
}

// cannotTry says why the version being tried gets no verdict: no folder can
// try it, or the one that does is held for another cause, the first or a later
// one that was switched already; "" while it can. A later one held before that
// is passed over.
func (m *Part) cannotTry() string {
	folders := m.observe().Folders
	for _, f := range folders {
		if m.judging(f.Name) && f.HeldElsewhere {
			return m.ro.Version + " cannot be tried now, since " + f.Name + " is held (" + m.holdReasons(f.Name) + ")"
		}
	}
	if m.ro.Stage != rollout.Canary {
		return ""
	}
	var held []string // the folders that count, all held
	for _, f := range folders {
		switch {
		case m.ro.Moving != "" && f.Name != m.ro.Moving:
		case m.ro.Moving == "" && f.Held:
			held = append(held, f.Name)
		default:
			return ""
		}
	}
	if len(held) == 0 {
		return ""
	}
	return "no folder can try " + m.ro.Version + " now, since every one is held (" + m.holdReasons(held...) + ")"
}

// holdReasons are the causes of the folders' holds, each once.
func (m *Part) holdReasons(folders ...string) string {
	var out []string
	for _, f := range folders {
		for _, h := range m.heldForRollout(f) {
			if !slices.Contains(out, h.Reason) {
				out = append(out, h.Reason)
			}
		}
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}
