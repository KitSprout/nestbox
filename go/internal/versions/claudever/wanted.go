package claudever

import (
	"slices"
	"strings"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/versions/claudever/rollout"
)

// wants is the request of another module for a version of at least a minimum.
type wants struct {
	core.ClaudeWanted
	begun  bool // a service was switched since
	checks int  // how often the channel was checked for it
	hurry  bool // the rollout does not wait for idle on its account alone
	// outage is since when the host's network is down while a version is tried;
	// zero while it is not.
	outage time.Time
}

// wantedChecks is how often the channel is checked for one request: once
// more after a rollout that was in the way.
const wantedChecks = 2

// want takes a version of at least the wanted minimum into use now, in either
// mode: a rollout or a download of one goes on without waiting for idle, else
// the channel is checked. One without a minimum takes the request back.
func (m *Module) want(d any) {
	w, ok := d.(core.ClaudeWanted)
	if !ok {
		return
	}
	m.dropWanted()
	if w.Minimum != "" {
		m.wanted = &wants{ClaudeWanted: w}
	}
	m.advance()
}

// hurryWanted has the rollout under way go on at once when its version is
// the one wanted, or stands in the way of it.
func (m *Module) hurryWanted() {
	w := m.wanted
	if w == nil || m.ro.Over() || m.ro.Now || lower(m.ro.Version, w.Minimum) && (w.checks == 0 || lower(m.chk.found, w.Minimum)) {
		return
	}
	m.ro.Now, w.hurry = true, true
	m.saveState()
}

// beginWanted tells, before the first service is switched, the one that
// wants the version.
func (m *Module) beginWanted() {
	if w := m.wanted; w != nil && !w.begun {
		if w.begun = true; w.Begin != nil {
			w.Begin()
		}
	}
}

// wantedLook tells the one that wants a version once it is there or cannot be
// had.
func (m *Module) wantedLook() {
	w := m.wanted
	switch {
	case w == nil || m.taking.Load():
	case !lower(m.active, w.Minimum):
		m.tellWanted("")
	case !m.ro.Over() && !lower(m.ro.Version, w.Minimum):
		m.whileTrying()
	case w.checks < wantedChecks && (w.checks == 0 || m.ro.Over() && m.inTheWay):
		w.checks++
		m.inTheWay = !m.ro.Over()
		if !m.check(true) {
			m.tellWanted("no newer version can be looked for")
		}
	case !m.ro.Over() && !lower(m.chk.found, w.Minimum): // the earlier version's rollout ends first
		m.whileTrying()
	default:
		m.tellWanted(m.whyNoneWanted())
	}
}

// whileTrying ends the request where the version being tried has failed, or gets
// no verdict for now: what would follow may take days, and goes on by itself.
func (m *Module) whileTrying() {
	why := m.failedNow()
	if why == "" {
		why = m.cannotTry()
	}
	if why == "" && rollout.Stuck(m.ro, m.observe()) {
		why = m.ro.Version + " cannot be tried now, since " + strings.Join(m.ro.Again, ", ") + " could not be restarted"
	}
	if why == "" && m.outageLasts() {
		why = m.ro.Version + " cannot be tried now, since nothing can be reached from this host"
	}
	if why != "" {
		m.tellWanted(why)
	}
}

// failedNow says that the version being tried has failed; "" while it has not.
// Its services go back once they are idle, and until then no other is tried.
func (m *Module) failedNow() string {
	if m.ro.Stage != rollout.Back {
		return ""
	}
	why := m.ro.Version + " did not work here"
	if lower(m.ro.Version, m.wanted.Minimum) {
		why += ", and " + m.chk.found + " is not tried before every service is back from it"
	}
	return why
}

// outageLasts says whether the host's network, without which no version is
// judged, has been down for as long as a service has to come online.
func (m *Module) outageLasts() bool {
	w, now := m.wanted, m.c.Now()
	switch {
	case !rollout.Outage(m.ro, m.observe()):
		w.outage = time.Time{}
	case w.outage.IsZero():
		w.outage = now
	default:
		return !now.Before(w.outage.Add(m.scaledOnlineWait()))
	}
	return false
}

func (m *Module) tellWanted(why string) {
	w := m.wanted
	m.dropWanted()
	w.Done(why)
}

// dropWanted ends the request; a rollout waits for idle again unless the user
// said otherwise.
func (m *Module) dropWanted() {
	if w := m.wanted; w != nil && w.hurry && !m.ro.Over() {
		m.ro.Now = false
		m.saveState()
	}
	m.wanted = nil
}

// cannotTry says why the version being tried gets no verdict: no folder can
// try it, or the one that does is held for another cause, the first or a later
// one that was switched already; "" while it can. A later one held before that
// is passed over.
func (m *Module) cannotTry() string {
	if m.ro.Stage != rollout.Canary && (m.ro.Stage != rollout.Rolling || m.ro.Moving == "" || m.ro.At.IsZero()) {
		return ""
	}
	var held []string // the folders that count, all held
	for _, f := range m.observe().Folders {
		switch {
		case f.Name == m.ro.Moving && f.HeldElsewhere:
			return m.ro.Version + " cannot be tried now, since " + f.Name + " is held (" + m.holdReasons(f.Name) + ")"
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
func (m *Module) holdReasons(folders ...string) string {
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

// whyNoneWanted is why the check for a wanted version left none in use.
func (m *Module) whyNoneWanted() string {
	found := m.chk.found
	v := m.vers[found]
	switch {
	case m.chk.outcome == outcomeFailed:
		return "a newer version could not be looked up"
	case lower(found, m.wanted.Minimum):
		return "the newest on the channel " + m.channelShown() + " is " + found
	case v != nil && v.State == rollout.StateHeld && v.Reason == reasonCapability:
		return found + " is not used: " + m.lacks(found)
	case v != nil && (v.State == rollout.StateBad || v.State == rollout.StateHeld):
		return found + " did not work here"
	}
	return found + " could not be taken"
}

// lower says whether version is known to be below minimum.
func lower(version, minimum string) bool {
	v, err := claudecli.ParseVersion(version)
	low, lowErr := claudecli.ParseVersion(minimum)
	return err == nil && lowErr == nil && v.Less(low)
}

// publishInUse tells the other modules which version a service is started
// with now.
func (m *Module) publishInUse() { m.c.Publish(facts.SetClaudeInUse(m.active)) }
