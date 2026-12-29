package files

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/claudetext"
)

// Whether a service's log has the line of a session's end is told by the run that
// writes it now: by a line since it began, or by a session that it named and that is
// gone for a while without one.
func TestALogTellsWhetherItHasTheLinesOfEnds(t *testing.T) {
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "service-debug.log")
	write := func(at time.Time, msg string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(at.Format("2006-01-02T15:04:05.000Z") + " [DEBUG] [bridge:session] " + msg + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	begins := func(at time.Time, id string) {
		write(at, "Transcript log: /x/bridge-transcript-"+id+".jsonl")
	}
	ends := func(at time.Time, id string) {
		write(at, "sessionId=s workId="+id+" exited status=completed duration=9s")
	}
	log := &ServiceLog{Path: path, Since: start}
	want := func(when string, at time.Time, want claudetext.Has) {
		t.Helper()
		if _, err := log.Update(); err != nil {
			t.Fatal(err)
		}
		if got := log.TellsEnds(at); got != want {
			t.Errorf("%s: %d, want %d", when, got, want)
		}
	}
	at := func(s int) time.Time { return start.Add(time.Duration(s) * time.Second) }

	log.Follow(start)
	begins(at(1), "a")
	want("a session runs", at(2), claudetext.HasUntold)
	log.Gone("a", at(10))
	log.Gone("b", at(10)) // the log never named it
	want("just gone", at(10), claudetext.HasUntold)
	want("a moment before the time is over", at(10).Add(goneWait-time.Second), claudetext.HasUntold)
	want("gone without a line", at(10).Add(goneWait), claudetext.HasNot)

	log.Runs("a")
	want("taken up again", at(10).Add(goneWait), claudetext.HasUntold)
	log.Gone("a", at(20))

	// The service was started anew: what the one before left says nothing.
	log.Follow(at(200))
	want("a new run", at(400), claudetext.HasUntold)
	ends(at(150), "a") // written before, read only now
	begins(at(160), "c")
	want("before they count", at(400), claudetext.HasUntold)
	log.Gone("c", at(210))
	want("lines of the run before", at(400), claudetext.HasUntold)
	begins(at(410), "d")
	log.Gone("d", at(420))
	ends(at(421), "d")
	want("the line of an end", at(500), claudetext.HasIt)
	log.Follow(at(200))
	want("the same run", at(501), claudetext.HasIt)
}
