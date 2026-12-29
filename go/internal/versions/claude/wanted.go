package claude

import (
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

// wants is the request of nestbox's part for a version of at least a minimum.
type wants struct {
	minimum string
	by      *switchlog.Asker // who asked for what needs it
	// begin is called once, right before the first service is switched for it;
	// nothing has stopped until then. done is called once: with "" when services
	// are started with such a version, or with why there is none for now: a
	// version that failed, a switched folder that is held for another cause than
	// the version, or a network that stays down. What was begun goes on by itself.
	begin func()
	done  func(why string)

	begun  bool // a service was switched since
	checks int  // how often the channel was checked for it
	hurry  bool // the rollout does not wait for idle on its account alone
}

// wantedChecks is how often the channel is checked for one request: once
// more after a rollout that was in the way.
const wantedChecks = 2

// Want takes a version of at least minimum into use now, in either mode and for
// the one that by names: a rollout or a download of one goes on without waiting
// for idle, else the channel is checked. begin and done are called in the loop,
// never before the current message is handled. Another request takes the place of
// this one, of which nothing is told any more.
func (m *Part) Want(minimum string, by *switchlog.Asker, begin func(), done func(why string)) {
	m.ask(&wants{minimum: minimum, by: by, begin: begin, done: done})
}

// WantNone takes the last request back.
func (m *Part) WantNone() { m.ask(nil) }

func (m *Part) ask(w *wants) {
	m.c.At(m.c.Now(), core.Act, "claude.wanted", func() {
		m.dropWanted()
		m.wanted = w
		if w != nil && len(m.ro.Switched) > 0 && !lower(m.ro.Version, w.minimum) {
			m.beginWanted() // it came first
		}
		m.advance()
	})
}

// hurryWanted has the rollout under way go on at once when its version is
// the one wanted, or stands in the way of it.
func (m *Part) hurryWanted() {
	w := m.wanted
	if w == nil || m.ro.Over() || m.ro.Now || lower(m.ro.Version, w.minimum) && (w.checks == 0 || lower(m.chk.found, w.minimum)) {
		return
	}
	m.ro.Now, w.hurry = true, true
	if m.ro.By == nil {
		m.ro.By = w.by
	}
	m.record()
	m.saveState()
}

// beginWanted tells, before the first service is switched, the one that
// wants the version.
func (m *Part) beginWanted() {
	if w := m.wanted; w != nil && !w.begun {
		w.begun = true
		w.begin()
	}
}

// Interrupted are the folders in whose turn the version under way was switched to.
func (m *Part) Interrupted() []string {
	if m.ro.Over() {
		return nil
	}
	return m.cut
}

// wantedLook tells the one that wants a version once it is there or cannot be
// had.
func (m *Part) wantedLook() {
	m.noteOutage()
	w := m.wanted
	switch {
	case w == nil || m.taking.Load():
	case !lower(m.active, w.minimum):
		m.tellWanted("")
	case !m.ro.Over() && !lower(m.ro.Version, w.minimum):
		m.whileTrying()
	case w.checks < wantedChecks && (w.checks == 0 || m.ro.Over() && m.inTheWay):
		w.checks++
		m.inTheWay = !m.ro.Over()
		if m.takeBy == nil {
			m.takeBy = w.by
		}
		if !m.check(true) {
			m.tellWanted("no newer version can be looked for")
		}
	case !m.ro.Over() && !lower(m.chk.found, w.minimum): // the earlier version's rollout ends first
		m.whileTrying()
	default:
		m.tellWanted(m.whyNoneWanted())
	}
}

// whileTrying ends the request where the version being tried has failed, or gets
// no verdict for now: what would follow may take days, and goes on by itself.
func (m *Part) whileTrying() {
	why := m.failedNow()
	if why == "" {
		why = m.Stuck()
	}
	if why != "" {
		m.tellWanted(why)
	}
}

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

// failedNow says that the version being tried has failed; "" while it has not.
// Its services go back once they are idle, and until then no other is tried.
func (m *Part) failedNow() string {
	if m.ro.Stage != rollout.Back {
		return ""
	}
	why := m.ro.Version + " did not work here"
	if lower(m.ro.Version, m.wanted.minimum) {
		why += ", and " + m.chk.found + " is not tried before every service is back from it"
	}
	return why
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

func (m *Part) tellWanted(why string) {
	w := m.wanted
	m.dropWanted()
	w.done(why)
}

// dropWanted ends the request; a rollout waits for idle again unless the user
// said otherwise.
func (m *Part) dropWanted() {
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

// whyNoneWanted is why the check for a wanted version left none in use.
func (m *Part) whyNoneWanted() string {
	found := m.chk.found
	v := m.vers[found]
	switch {
	case m.chk.outcome == api.OutcomeCheckFailed && !m.chk.notFetched:
		return "a newer version could not be looked up"
	case lower(found, m.wanted.minimum):
		return "the newest on the channel " + m.channelShown() + " is " + found
	case v != nil && v.State == items.Held && v.Reason == reasonCapability:
		return found + " is not used: " + m.lacks(found)
	case v != nil && v.State == items.Refused:
		return m.setAside(found, v).Text()
	case v != nil && (v.State == items.Bad || v.State == items.Held):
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
func (m *Part) publishInUse() { m.c.Publish(facts.SetClaudeInUse(m.active)) }
