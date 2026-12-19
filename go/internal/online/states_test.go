package online

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/store"
)

func (f *dayFixture) states(args StatesArgs) StatesReply {
	f.t.Helper()
	r := f.h.Call(coretest.Terminal(), false, OpStates, args)
	if !r.OK {
		f.t.Fatalf("states: %+v", r.Error)
	}
	var out StatesReply
	f.h.Decode(r, &out)
	return out
}

// line writes a reply's stretches as "state/reason", newest first.
func line(r StatesReply) string {
	var out []string
	for _, s := range r.States {
		x := s.State
		if s.Reason != nil {
			x += "/" + *s.Reason
		}
		out = append(out, x)
	}
	return strings.Join(out, " ")
}

func TestTheStatesSayWhenAFolderWentOfflineAndCameBack(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(5 * time.Minute)
	f.net.down = true
	f.h.Advance(6 * time.Minute)
	f.wantState("a", StateDown, reasonUnreachable)
	f.net.down = false
	f.connect("a")
	f.h.Advance(2 * time.Minute)
	f.wantState("a", StateOnline, "")

	r := f.states(StatesArgs{Folder: "a"})
	if got := line(r); got != "online down/unreachable online starting" {
		t.Fatalf("states %q: %+v", got, r.States)
	}
	if r.Schema != 1 || r.Host == "" || r.Total != 4 || r.Truncated || !r.Recording.On {
		t.Errorf("the reply's head: %+v", r)
	}
	if r.States[0].Until != nil {
		t.Errorf("the state now has an end: %v", r.States[0].Until)
	}
	// Each stretch ends where the next begins, with no gap between.
	for i := 1; i < len(r.States); i++ {
		if u := r.States[i].Until; u == nil || !u.Equal(r.States[i-1].From) {
			t.Errorf("stretch %d ends %v, the next begins %v", i, u, r.States[i-1].From)
		}
	}
	if d := r.States[1].Until.Sub(r.States[1].From); d < 4*time.Minute || d > 8*time.Minute {
		t.Errorf("offline for %s", d)
	}
}

func TestTheStatesKeepATimeNobodyWatchedApart(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(5 * time.Minute)
	// A warden replaced at once leaves no trace.
	f.h.Restart()
	f.h.Advance(2 * time.Minute)
	if got := line(f.states(StatesArgs{Folder: "a"})); got != "online starting" {
		t.Fatalf("after a short restart: %q", got)
	}
	last := f.h.Clock.Now()
	f.h.Clock.Advance(2 * time.Hour) // the host slept
	f.h.Settle()
	f.h.Advance(time.Minute)
	r := f.states(StatesArgs{Folder: "a"})
	if got := line(r); got != "online unobserved online starting" {
		t.Fatalf("after a sleep: %q", got)
	}
	if d := r.States[1].From.Sub(last); d > time.Minute || d < -time.Minute {
		t.Errorf("unobserved from %v, want about %v", r.States[1].From, last)
	}
}

func TestTheStatesFollowDisableAndRemove(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(5 * time.Minute)
	f.sw.set("a", false)
	f.h.Advance(2 * time.Minute)
	if got := line(f.states(StatesArgs{Folder: "a"})); got != "disabled online starting" {
		t.Fatalf("disabled: %q", got)
	}
	f.sw.c.Publish(facts.RemoveFolder("a"))
	f.h.Advance(2 * time.Minute)
	if got := line(f.states(StatesArgs{Folder: "a"})); got != "removed disabled online starting" {
		t.Fatalf("removed: %q", got)
	}
	f.h.Restart() // the stand-in lists the folder again
	f.h.Advance(2 * time.Minute)
	if got := line(f.states(StatesArgs{Folder: "a"})); !strings.HasSuffix(got, " removed disabled online starting") {
		t.Fatalf("listed again: %q", got)
	}
}

func TestTheStatesAreFilteredByTimeFolderAndLimit(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(30 * time.Minute)
	// The stretch that holds the time asked for is in, however old.
	if got := line(f.states(StatesArgs{Folder: "a", Since: "10m"})); got != "online" {
		t.Errorf("since 10m: %q", got)
	}
	if r := f.states(StatesArgs{Folder: "a", Limit: ptr(1)}); len(r.States) != 1 || !r.Truncated || r.Total != 2 {
		t.Errorf("limit 1: %+v", r)
	}
	if r := f.states(StatesArgs{Folder: "none"}); r.States == nil || len(r.States) != 0 {
		t.Errorf("an unknown folder: %+v", r)
	}
	for _, a := range []StatesArgs{{Since: "then"}, {Until: "then"}, {Limit: ptr(-1)}} {
		if r := f.h.Call(coretest.Terminal(), false, OpStates, a); r.OK || r.Error.Code != api.CodeBadArgs {
			t.Errorf("%+v: %+v", a, r)
		}
	}
}

func TestTheStatesStopWithTheRecordAndOldOnesAreDeleted(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(5 * time.Minute)
	f.writeSettings("[folders]\nhistory = false\n")
	f.h.Advance(5 * time.Minute)
	if r := f.states(StatesArgs{Folder: "a"}); line(r) != "unobserved online starting" || r.Recording.On {
		t.Fatalf("off: %+v", r)
	}
	f.writeSettings("[folders]\nhistory = true\n")
	f.h.Advance(time.Minute)
	if got := line(f.states(StatesArgs{Folder: "a"})); got != "online unobserved online starting" {
		t.Fatalf("on again: %q", got)
	}
	// What ended before the retention goes; the state still held stays,
	// however long ago it began.
	f.sweepAt(f.h.Clock.Now().Add(91 * 24 * time.Hour))
	if r := f.states(StatesArgs{Folder: "a"}); line(r) != "online" || r.States[0].Until != nil {
		t.Fatalf("after the retention: %+v", r.States)
	}
}

// sane checks that one state, the first, is the one now, and that no stretch
// ends before it begins.
func (f *dayFixture) sane(what string) {
	f.t.Helper()
	open := 0
	for i, s := range f.states(StatesArgs{Folder: "a"}).States {
		if s.Until == nil {
			if open++; i != 0 {
				f.t.Errorf("%s: the state now is row %d", what, i)
			}
		} else if s.Until.Before(s.From) {
			f.t.Errorf("%s: %s from %v until %v", what, s.State, s.From, s.Until)
		}
	}
	if open != 1 {
		f.t.Errorf("%s: %d states now", what, open)
	}
}

func TestAClockSetBackLeavesNoStretchThatEndsBeforeItBegins(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(30 * time.Minute)
	// The rows were written by a clock an hour ahead of the one now.
	if err := f.w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE online_states SET at = at + 3600000`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.net.down = true
	f.h.Advance(5 * time.Minute)
	f.net.down = false
	f.connect("a")
	f.h.Advance(5 * time.Minute)
	if got := line(f.states(StatesArgs{Folder: "a"})); got != "online down/unreachable online starting" {
		t.Errorf("states %q", got)
	}
	f.sane("the clock set back")
}

func TestADisabledFolderHasTheTimeNobodyWatchedToo(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC, "a")
	f.h.Advance(5 * time.Minute)
	f.h.W.Close()
	f.h.Clock.Advance(48 * time.Hour)
	f.h.Restart()
	f.h.Advance(5 * time.Minute)
	if got := line(f.states(StatesArgs{Folder: "a"})); got != "disabled unobserved disabled" {
		t.Fatalf("states %q", got)
	}
	f.sane("stopped for two days")
}

func TestAFolderRemovedWhileTheRecordIsOffEndsItsRecord(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(5 * time.Minute)
	f.writeSettings("[folders]\nhistory = false\n")
	f.h.Advance(2 * time.Minute)
	f.sw.c.Publish(facts.RemoveFolder("a"))
	f.h.Advance(5 * time.Minute)
	if got := line(f.states(StatesArgs{Folder: "a"})); got != "removed unobserved online starting" {
		t.Fatalf("states %q", got)
	}
	f.sweepAt(f.h.Clock.Now().Add(500 * 24 * time.Hour))
	if r := f.states(StatesArgs{Folder: "a"}); len(r.States) != 0 {
		t.Fatalf("after the retention: %+v", r.States)
	}
}

func TestARecordTurnedOffWhileNestboxWasStoppedEndsAtTheLastLook(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		disabled []string
		want     string
	}{
		{nil, "unobserved online starting"},
		{[]string{"a"}, "unobserved disabled"},
	} {
		f := newDay(t, time.UTC, c.disabled...)
		if c.disabled == nil {
			f.online("a")
		}
		f.h.Advance(5 * time.Minute)
		last := f.h.Clock.Now()
		f.h.W.Close()
		if err := os.MkdirAll(filepath.Dir(f.h.Layout.HostSettings()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.h.Layout.HostSettings(), []byte("schema = 1\n[folders]\nhistory = false\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f.sw.reread = true
		f.h.Clock.Advance(48 * time.Hour)
		f.h.Restart()
		f.h.Advance(5 * time.Minute)
		r := f.states(StatesArgs{Folder: "a"})
		if got := line(r); got != c.want || r.Recording.On {
			t.Errorf("states %q, want %q (recording %v)", got, c.want, r.Recording.On)
			continue
		}
		if d := r.States[0].From.Sub(last); d > time.Minute || d < -time.Minute {
			t.Errorf("%s: unobserved from %v, want about %v", c.want, r.States[0].From, last)
		}
	}
}

func TestAWakeWithNoNetworkIsNotOnline(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(5 * time.Minute)
	f.net.down = true
	f.h.Clock.Advance(2 * time.Hour)
	f.h.Settle()
	f.h.Advance(5 * time.Minute)
	if got := line(f.states(StatesArgs{Folder: "a"})); got != "down/unreachable unobserved online starting" {
		t.Fatalf("states %q", got)
	}
	f.sane("a wake")
}

func TestAWardenReplacedWhileAFolderIsDownAddsNoRow(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(5 * time.Minute)
	f.net.down = true
	f.h.Advance(5 * time.Minute)
	before := line(f.states(StatesArgs{Folder: "a"}))
	f.h.Restart()
	f.h.Advance(2 * time.Minute)
	if got := line(f.states(StatesArgs{Folder: "a"})); got != before || !strings.HasPrefix(got, "down/") {
		t.Fatalf("before %q, after %q", before, got)
	}
}

func TestAMissingPathIsNamedAsStatusNamesIt(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(5 * time.Minute)
	f.sw.c.Publish(facts.SetPathPresent("a", false))
	f.h.Advance(2 * time.Minute)
	if got := line(f.states(StatesArgs{Folder: "a"})); got != "missing online starting" {
		t.Fatalf("states %q", got)
	}
}
