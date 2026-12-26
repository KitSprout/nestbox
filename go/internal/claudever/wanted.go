package claudever

import (
	"nestbox/internal/claudecli"
	"nestbox/internal/claudever/rollout"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
)

// want takes a version of at least the wanted minimum into use now: a rollout
// or a download under way goes on without waiting for idle, else the channel
// is checked once, in either mode.
func (m *Module) want(d any) {
	w, ok := d.(core.ClaudeWanted)
	if !ok {
		return
	}
	m.wanted, m.wantedChecked = &w, false
	m.advance()
}

// wantedLook tells the one that wants a version once it is there or cannot be
// had.
func (m *Module) wantedLook() {
	if m.wanted == nil {
		return
	}
	switch {
	case !lower(m.active, m.wanted.Minimum):
		m.tellWanted("")
	case !m.ro.Over() || m.taking.Load():
	case !m.wantedChecked:
		m.wantedChecked, m.takeNow = true, true
		if !m.check(true) {
			m.tellWanted("no newer version can be looked for")
		}
	default:
		m.tellWanted(m.whyNoneWanted())
	}
}

func (m *Module) tellWanted(why string) {
	w := m.wanted
	m.wanted = nil
	w.Done(why)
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
