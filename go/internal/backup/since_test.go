package backup_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/store"
)

// night starts a warden at ten in the morning, with a destination set and at as
// its daily time. off stops the warden for as
// long as given and starts it again.
func night(t *testing.T, at string) (w *world, h *coretest.Harness, d string, off func(time.Duration)) {
	w, h = newWorld(t)
	d = dest(t, h)
	begin := h.Clock.Now().In(time.Local)
	h.AdvanceTo(time.Date(begin.Year(), begin.Month(), begin.Day()+1, 10, 0, 0, 0, time.Local))
	w.settings(h, nightly(d, at), "")
	return w, h, d, func(long time.Duration) {
		h.W.Close()
		h.Clock.Advance(long)
		h.Restart()
		h.Settle()
	}
}

func nightly(d, at string) string {
	return "[backup]\ndestination = \"" + d + "\"\nschedule = \"" + at + "\"\n"
}

func wantRuns(t *testing.T, d string, want int, when string) {
	t.Helper()
	if runs := runDirs(t, d); len(runs) != want {
		t.Fatalf("%s: %d backups, want %d: %v", when, len(runs), want, runs)
	}
}

func TestAHostThatIsOffAtTheScheduleTimeGetsItsFirstBackup(t *testing.T) {
	t.Parallel()
	_, h, d, off := night(t, "03:30")
	h.Advance(12 * time.Hour)
	wantRuns(t, d, 0, "on the day the destination was set")
	off(10 * time.Hour)
	wantRuns(t, d, 1, "at the first start after a missed time")
	h.Advance(time.Hour)
	off(time.Hour)
	wantRuns(t, d, 1, "at the next start of that day")
	h.Advance(12 * time.Hour)
	off(10 * time.Hour)
	wantRuns(t, d, 2, "at the start of the day after")
}

func TestAStartBeforeTheScheduleTimeMakesNoBackup(t *testing.T) {
	t.Parallel()
	_, h, d, off := night(t, "03:30")
	off(2 * time.Hour)
	off(14 * time.Hour) // 02:00
	wantRuns(t, d, 0, "before the time")
	h.Advance(2 * time.Hour)
	wantRuns(t, d, 1, "after it")
}

// What was changed counts from the change, whether the warden ran then or finds
// it when it starts.
func TestADestinationOrATimeThatWasChangedWaitsForTheNextTime(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(d, other string) (string, string){
		"the destination": func(_, other string) (string, string) { return other, "03:30" },
		"the time":        func(d, _ string) (string, string) { return d, "04:30" },
	} {
		for state, running := range map[string]bool{"while the warden runs": true, "while it is stopped": false} {
			t.Run(name+" "+state, func(t *testing.T) {
				t.Parallel()
				w, h, d, off := night(t, "03:30")
				other := filepath.Join(filepath.Dir(d), "other")
				must(t, os.MkdirAll(other, 0o700))
				h.Advance(24 * time.Hour)
				wantRuns(t, d, 1, name)
				to, at := change(d, other)
				before := len(runDirs(t, to))
				if running {
					h.Advance(12 * time.Hour) // 22:00
					w.settings(h, nightly(to, at), "")
					h.Advance(time.Hour)
					off(time.Hour) // midnight
					wantRuns(t, to, before, name+" changed in the evening, the warden started since")
					off(8 * time.Hour)
				} else {
					h.W.Close()
					h.Clock.Advance(22 * time.Hour) // 08:00, one missed
					write(t, h.Layout.HostSettings(), "schema = 2\n"+nightly(to, at))
					h.Restart()
					h.Settle()
					wantRuns(t, to, before, name+" changed while the warden was stopped")
					off(24 * time.Hour)
				}
				wantRuns(t, to, before+1, name+", at the start after the next time")
			})
		}
	}
}

func TestADestinationTakenAwayAndSetAgainCountsAsNewlySet(t *testing.T) {
	t.Parallel()
	w, h, d, off := night(t, "03:30")
	w.settings(h, "", "")
	h.Advance(12 * time.Hour)
	off(10 * time.Hour) // 08:00
	w.settings(h, nightly(d, "03:30"), "")
	wantRuns(t, d, 0, "set again after the time")
	off(time.Hour)
	wantRuns(t, d, 0, "at a start of that day")
	off(24 * time.Hour)
	wantRuns(t, d, 1, "at the start after the next time")
}

// A host of a version that did not store when the destination was set.
func TestAHostThatHasNotStoredWhenItsDestinationWasSet(t *testing.T) {
	t.Parallel()
	forget := func(t *testing.T, w *world) {
		t.Helper()
		must(t, w.c.Tx(func(tx *store.Tx) error {
			_, err := tx.Exec(`DELETE FROM backup_state`)
			return err
		}))
	}
	t.Run("with a backup there: what was missed since is made up", func(t *testing.T) {
		t.Parallel()
		w, h, d, off := night(t, "03:30")
		h.Advance(24 * time.Hour)
		wantRuns(t, d, 1, "before")
		forget(t, w)
		off(24 * time.Hour)
		wantRuns(t, d, 2, "at the start")
		off(time.Hour)
		wantRuns(t, d, 2, "at the next one")
	})
	t.Run("without one: from its start on", func(t *testing.T) {
		t.Parallel()
		w, _, d, off := night(t, "03:30")
		forget(t, w)
		off(24 * time.Hour)
		wantRuns(t, d, 0, "at the start")
		off(24 * time.Hour)
		wantRuns(t, d, 1, "at the start after the next time")
	})
}

func TestADestinationSetBeforeTheClockWasSetBackHoldsUpNoFirstBackup(t *testing.T) {
	t.Parallel()
	_, h, d, off := night(t, "03:30")
	h.W.Close()
	h.Clock.SetBack(240 * time.Hour)
	h.Restart()
	h.Settle()
	wantRuns(t, d, 0, "at the start after the change")
	off(24 * time.Hour)
	wantRuns(t, d, 1, "at the start after the next time")
}
