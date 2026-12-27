package selfupdate

import (
	"testing"
	"time"

	"nestbox/internal/core"
)

// Linux gives a process's start up to a second too early, more after the clock
// was set forward: by the start alone an idle folder would be restarted again
// and again. After each restart the new process is told with a start that lies
// before the update.
func TestAnUpdateRestartsAServiceOnceHoweverEarlyItsStartIsGiven(t *testing.T) {
	t.Parallel()
	for _, early := range []time.Duration{0, 300 * time.Millisecond, 990 * time.Millisecond, 5 * time.Second} {
		e := updated(t, setup{})
		e.m.st.UpdatedAt = e.Clock.Now()
		e.health("1.0.0", "1.0.0", nil)
		for range 5 {
			e.Advance(30 * time.Millisecond)
			for _, s := range e.Keeper.Services() {
				s.Start = e.Clock.Now().Add(-early)
				e.Keeper.Report(s)
			}
			e.Settle()
		}
		e.wantRestarts("starts given "+early.String()+" too early", "a", core.EntryFolder)
	}
}
