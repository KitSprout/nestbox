package background

import (
	"testing"
	"time"

	"nestbox/internal/claudecli"
)

// Of the processes that have a session's short id, only one that can have come of its
// opening is it, and only where that is one.
func TestTheProcessOfASessionIsOneThatItsOpeningCanHaveStarted(t *testing.T) {
	t.Parallel()
	began := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	r := Row{Began: began}
	at := func(pid int, after time.Duration) claudecli.BackgroundSession {
		return claudecli.BackgroundSession{PID: pid, Start: began.Add(after)}
	}
	for _, c := range []struct {
		name  string
		found []claudecli.BackgroundSession
		want  int // the process, 0 for none
	}{
		{"none", nil, 0},
		{"at once", []claudecli.BackgroundSession{at(7, time.Second)}, 7},
		{"kept ready by the supervisor", []claudecli.BackgroundSession{at(7, -time.Hour)}, 7},
		{"gone on with by hand later", []claudecli.BackgroundSession{at(8, time.Hour)}, 0},
		{"it, and one by hand", []claudecli.BackgroundSession{at(7, time.Second), at(8, time.Hour)}, 7},
		{"two that can be it", []claudecli.BackgroundSession{at(7, time.Second), at(8, 2*time.Second)}, 0},
	} {
		if s, ok := r.Of(c.found, began.Add(2*time.Hour)); ok != (c.want != 0) || s.PID != c.want {
			t.Errorf("%s: %d %v", c.name, s.PID, ok)
		}
	}
	// While it is waited for, one that seems to have begun later is it: the clock was set.
	if s, ok := r.Of([]claudecli.BackgroundSession{at(7, time.Hour)}, began.Add(time.Second)); !ok || s.PID != 7 {
		t.Errorf("the clock set forward meanwhile: %d %v", s.PID, ok)
	}
}
