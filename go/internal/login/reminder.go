package login

import (
	"fmt"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/events"
)

const day = 24 * time.Hour

// WithReminder gives who reminds the user before the login ends in nestbox's place, ""
// for nobody; tests give a stand-in.
func WithReminder(name func() string) Option { return func(m *Module) { m.reminder = name } }

// remindedBy is who reminds the user before the login ends, "" for nestbox itself. It
// is the one place that says so: Claude Code may come to do it, and nestbox then gives
// no reminder. The event of the reminder is opened, updated and closed in this file
// alone.
func (m *Module) remindedBy() string {
	if m.reminder == nil {
		return ""
	}
	return m.reminder()
}

// remindNow gives the one reminder of the login's end its stage now and arms the next;
// where another reminds, one that is open is closed.
func (m *Module) remindNow() {
	if m.remind != nil {
		m.remind.Stop()
		m.remind = nil
	}
	if m.remindedBy() != "" {
		if m.stage >= 0 || m.isOpen(codeExpiring) {
			m.endReminder()
		}
		return
	}
	if m.state != StateValid {
		return
	}
	stage, next := dueReminder(m.auth.Earlier, m.c.Now(), keyRemindDays.Get(m.c.Settings()))
	switch {
	case stage >= 0 && stage != m.stage:
		m.stage = stage
		earlier, later := windowText(m.auth.Earlier), windowText(m.auth.Later)
		m.c.Emit(codeExpiring, events.Occurrence{
			Fields: map[string]string{"host": m.c.Host(), "earlier": earlier, "later": later,
				"days": fmt.Sprint(stage)}})
	case stage < 0 && m.auth.Earlier != nil:
		if m.stage >= 0 || m.isOpen(codeExpiring) {
			m.c.Resolve(codeExpiring, "", "")
		}
		m.stage = -1
	}
	if !next.IsZero() {
		m.remind = m.c.At(next, core.Report, "login.remind", m.remindNow)
	}
}

// endReminder closes the reminder.
func (m *Module) endReminder() {
	m.c.Resolve(codeExpiring, "", "")
	m.stage = -1
}

// dueReminder judges the login's one reminder at now: stage is the number of
// days of the reminder in force (the smallest of days whose moment before
// the earlier end has passed), or -1 when none is due; next is the moment of
// the next stage, zero when none follows. An unknown earlier end gives no
// reminder.
func dueReminder(earlier *time.Time, now time.Time, days []int) (stage int, next time.Time) {
	stage = -1
	if earlier == nil || len(days) == 0 {
		return stage, time.Time{}
	}
	ds := slices.Clone(days)
	slices.Sort(ds)
	ds = slices.Compact(ds)
	// From the most days to the fewest: the last one passed is in force,
	// the first one not yet passed is next.
	for i := len(ds) - 1; i >= 0; i-- {
		at := earlier.Add(-time.Duration(ds[i]) * day)
		if now.Before(at) {
			return stage, at
		}
		stage = ds[i]
	}
	return stage, time.Time{}
}
