package capabilities

import (
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/core/services"
	"nestbox/internal/decl"
	"nestbox/internal/store"
)

const (
	beat  = "session_heartbeat_sent" // comes while a session is open
	start = "bridge_registered"      // comes at a start
	look  = time.Minute
	day   = 24 * time.Hour
)

// ran lets a service run under the version for d, looked at every minute, with
// what each look tells.
func (e *env) ran(v string, d time.Duration, tell func(now time.Time) services.Texts) {
	e.T.Helper()
	for range int(d / look) {
		e.Advance(look)
		s := tell(e.Clock.Now())
		s.Version = v
		e.w.c.Notify(services.NotifyTexts, s)
		e.Settle()
	}
}

// writes is a look at which each of the texts was just written.
func writes(texts ...string) func(time.Time) services.Texts {
	return func(now time.Time) services.Texts {
		s := services.Texts{Online: true, Seen: claudetext.Matches{}}
		for _, t := range texts {
			s.Seen.Add(t, now)
		}
		return s
	}
}

// lacks is a look at which each of the texts was due and is not there.
func lacks(texts ...string) func(time.Time) services.Texts {
	return func(now time.Time) services.Texts {
		s := services.Texts{Online: true, Due: map[string]time.Time{}}
		for _, t := range texts {
			s.Due[t] = now
		}
		return s
	}
}

func (e *env) silentNow() []string {
	e.T.Helper()
	out := []string{}
	for _, l := range e.w.c.Status().Limits {
		if l.Name != "claude_text_silent" {
			e.T.Errorf("a limit %q", l.Name)
		}
		for _, p := range claudetext.Patterns {
			if p.Lost != "" && strings.Contains(l.Text, " "+p.Lost+" ") {
				out = append(out, p.Name)
			}
		}
	}
	return out
}

func (e *env) wantSilent(when string, want ...string) {
	e.T.Helper()
	if got := e.silentNow(); !slices.Equal(got, append([]string{}, want...)) {
		e.T.Errorf("%s: listed as silent %q, want %q", when, got, want)
	}
}

// begun is a host whose version before wrote the texts and whose version in use is newV.
func begun(t *testing.T, texts ...string) *env {
	t.Helper()
	e := newEnv(t, nil, usable(oldV), usable(newV))
	e.use(oldV)
	e.ran(oldV, look, writes(texts...))
	e.use(newV)
	return e
}

// A text that the version before wrote is listed after a day of running services
// without it, with what holds instead, and goes from the list when it comes again.
func TestATextThatNoLongerComesIsListedAfterADayAndGoesWhenItIsBack(t *testing.T) {
	t.Parallel()
	e := begun(t, beat)
	e.ran(newV, day, lacks(beat)) // the first look begins the count
	e.wantSilent("a look before a day")
	e.ran(newV, look, lacks(beat))
	e.wantSilent("a day", beat)
	const want = "Claude Code 2.1.351 has not written the line that a heartbeat of a session went out for a day; " +
		"the lines of the session's stream tell that it is connected."
	if got := e.w.c.Status().Limits; len(got) != 1 || got[0].Text != want {
		t.Errorf("told %+v\nwant %s", got, want)
	}
	e.use(oldV)
	e.wantSilent("back on the version before")
	e.use(newV)
	e.wantSilent("on the new one again", beat)
	e.ran(newV, look, writes(beat))
	e.wantSilent("it came again")
	e.ran(newV, day, lacks(beat))
	e.wantSilent("a look before another day")
	e.ran(newV, look, lacks(beat))
	e.wantSilent("another day", beat)
	if got := e.lost(); len(got) != 0 {
		t.Errorf("an event: %q", got)
	}
}

// The time counts only while services run connected under the version and with cause
// to write the text.
//
//gate:slow it runs days of looks, a minute apart
func TestOnlyTheTimeOfRunningServicesCounts(t *testing.T) {
	t.Parallel()
	const half = 13 * time.Hour
	offline := func(now time.Time) services.Texts { s := lacks(beat)(now); s.Online = false; return s }
	for what, between := range map[string]func(e *env){
		"the host asleep, off or without a service": func(e *env) { e.Advance(3 * day) },
		"looks five minutes apart": func(e *env) {
			for range 12 * 13 {
				e.Advance(5*time.Minute - look)
				e.ran(newV, look, lacks(beat))
			}
		},
		"the services not connected":         func(e *env) { e.ran(newV, half, offline) },
		"no session open":                    func(e *env) { e.ran(newV, half, writes(start)) },
		"the services on the version before": func(e *env) { e.ran(oldV, half, lacks(beat)) },
		"it came once":                       func(e *env) { e.ran(newV, look, writes(beat)) },
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			e := begun(t, beat)
			e.ran(newV, half, lacks(beat))
			between(e)
			e.ran(newV, day-half-time.Hour, lacks(beat))
			e.wantSilent(what + ", 23 hours")
			if what == "it came once" {
				e.ran(newV, 2*time.Hour, lacks(beat))
				e.wantSilent(what + ", 25 hours of which 12 since")
				return
			}
			e.ran(newV, 2*time.Hour, lacks(beat))
			e.wantSilent(what+", 25 hours", beat)
		})
	}
}

// A restart of the warden takes at most the time since the last writing from the count.
func TestTheCountGoesOnOverARestartOfTheWarden(t *testing.T) {
	t.Parallel()
	e := begun(t, beat, start)
	for range 4 {
		e.ran(newV, 5*time.Hour, lacks(beat, start))
		e.wantSilent("before a day")
		e.Restart()
		e.use(newV)
	}
	e.ran(newV, 3*time.Hour, lacks(beat, start))
	e.wantSilent("23 hours")
	e.ran(newV, 2*time.Hour+15*time.Minute, lacks(beat, start))
	e.wantSilent("25 hours and a quarter, of which 4 restarts took an hour at most", start, beat)
	e.Restart()
	e.use(newV)
	e.wantSilent("the next warden", start, beat)
	e.ran(newV, look, writes(beat, start))
	e.Restart()
	e.use(newV)
	e.wantSilent("the next warden after they came")
}

// Two services do not make two days of one, and one that writes the text speaks for
// the version.
func TestSeveralServicesShareTheTime(t *testing.T) {
	t.Parallel()
	e := begun(t, beat)
	both := func(second func(time.Time) services.Texts) func(time.Time) services.Texts {
		return func(now time.Time) services.Texts {
			s := second(now)
			s.Version = newV
			e.w.c.Notify(services.NotifyTexts, s)
			return lacks(beat)(now)
		}
	}
	e.ran(newV, 23*time.Hour, both(lacks(beat)))
	e.wantSilent("23 hours of two services")
	e.ran(newV, 2*time.Hour, both(lacks(beat)))
	e.wantSilent("25 hours of two services", beat)
	e.ran(newV, 2*day, both(writes(beat)))
	e.wantSilent("one of them writes it")
}

// A text that comes at a start is due from a start without it on, until another start
// brings it; a service that runs on after a start with it owes nothing.
//
//gate:slow it runs days of looks, a minute apart
func TestATextOfAStartIsDueOnlyAfterAStartWithoutIt(t *testing.T) {
	t.Parallel()
	e := begun(t, start)
	e.ran(newV, look, writes(start))
	e.ran(newV, 3*day, writes())
	e.wantSilent("a service that runs on")
	began := e.Clock.Now()
	of := func(since time.Time) func(time.Time) services.Texts {
		return func(time.Time) services.Texts {
			return services.Texts{Online: true, Due: map[string]time.Time{start: since}}
		}
	}
	e.ran(newV, 3*day, of(began.Add(-4*day)))
	e.wantSilent("a run without it that began before the one with it")
	e.ran(newV, 2*look, of(began))
	e.ran(newV, 12*time.Hour, writes())
	e.Restart()
	e.use(newV)
	e.ran(newV, 11*time.Hour, writes())
	e.wantSilent("23 hours after a run without it")
	e.ran(newV, 2*time.Hour, writes())
	e.wantSilent("25 hours after a run without it", start)
	e.ran(newV, look, writes(start))
	e.wantSilent("the next run wrote it")
	e.ran(newV, 2*day, of(began))
	e.wantSilent("the run without it goes on")
}

// A line that a session writes as it begins is due only as long as one is open that did
// not: a session that failed and was closed does not speak for the version.
func TestATextOfASessionIsNotDueOnceTheSessionIsClosed(t *testing.T) {
	t.Parallel()
	const streams = "stream_connected"
	e := begun(t, streams)
	e.ran(newV, look, writes(streams))
	e.ran(newV, time.Hour, lacks(streams))
	e.ran(newV, 3*day, writes(beat))
	e.wantSilent("one session failed, the others go on")
	e.ran(newV, 24*time.Hour, lacks(streams))
	e.wantSilent("a day of sessions without it", streams)
}

// A line that is gone for good is listed under the version that dropped it and not
// under each later one, also once that version is gone.
func TestALineThatIsGoneForGoodIsListedForOneVersion(t *testing.T) {
	t.Parallel()
	const third = "2.1.352"
	e := begun(t, beat)
	e.ran(newV, 25*time.Hour, lacks(beat))
	e.wantSilent("the version that dropped it", beat)
	e.tell(usable(oldV), usable(newV), usable(third))
	e.use(third)
	e.ran(third, 25*time.Hour, lacks(beat))
	e.wantSilent("the next one")
	e.tell(usable(third))
	e.Restart()
	e.use(third)
	e.ran(third, 25*time.Hour, lacks(beat))
	e.wantSilent("the next one, alone")
}

// What comes only on an occasion is kept and never listed, and nothing is where no
// version before wrote it.
//
//gate:slow it runs days of looks, a minute apart
func TestWhatIsNotListed(t *testing.T) {
	t.Parallel()
	var occasions []string
	for _, p := range claudetext.Patterns {
		if p.Comes == decl.ByOccasion {
			occasions = append(occasions, p.Name)
		}
	}
	e := begun(t, occasions...)
	e.ran(newV, 2*day, lacks(append(occasions, beat, start)...))
	e.wantSilent("occasions, and texts that no version wrote")
	if got := e.stored(); len(got) != len(occasions)+2 {
		t.Errorf("%d rows, want one for each occasion under the version before and two under the new one: %v", len(got), got)
	}
	e.ran(newV, look, writes(beat))
	e.ran(newV, 2*day, lacks(beat))
	e.wantSilent("only the version itself wrote it")
	e.use("")
	e.wantSilent("no version in use")

	e = newEnv(t, nil, usable(oldV), usable(newV))
	e.ran(newV, look, writes(beat))
	e.use(oldV)
	e.ran(oldV, 2*day, lacks(beat))
	e.wantSilent("a way back: only the later version wrote it")
	e.ran("2.1.340", look, writes(beat))
	for _, r := range e.stored() {
		if r.version == "2.1.340" {
			t.Errorf("a version that is not there is kept: %+v", r)
		}
	}
}

type storedText struct {
	version, text string
	matched, ran  int64
}

func (e *env) stored() (out []storedText) {
	e.T.Helper()
	if err := e.w.c.Tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT version, text, matched, ran FROM capabilities_texts ORDER BY version, text`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r storedText
			if err := rows.Scan(&r.version, &r.text, &r.matched, &r.ran); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	}); err != nil {
		e.T.Fatal(err)
	}
	return out
}

// While services run the table is written every quarter of an hour, and at once when a
// text is seen for the first time under a version or changes its place in the list.
func TestTheTextsAreWrittenSeldom(t *testing.T) {
	t.Parallel()
	e := begun(t, beat, start)
	writesOf := func(d time.Duration, tell func(time.Time) services.Texts) (n int) {
		before := e.stored()
		for range int(d / look) {
			e.ran(newV, look, tell)
			if now := e.stored(); !slices.Equal(now, before) {
				n, before = n+1, now
			}
		}
		return n
	}
	if n := writesOf(look, writes(beat, start)); n != 1 {
		t.Errorf("first seen: written %d times, want once", n)
	}
	if n := writesOf(4*time.Hour, writes(beat, start)); n != 16 {
		t.Errorf("written %d times in 4 hours in which the texts came at each look, want 16", n)
	}
	if n := writesOf(4*time.Hour, writes()); n > 1 {
		t.Errorf("written %d times in 4 hours in which nothing came and nothing was due", n)
	}
	e.ran(newV, 23*time.Hour, lacks(beat))
	if n := writesOf(2*time.Hour, lacks(beat)); n < 8 || n > 9 {
		t.Errorf("written %d times in the 2 hours in which it became silent, want 8, and once more at that at most", n)
	}
}

// A version that is gone leaves what it wrote as long as no later one wrote it, so that
// one that lived too short to show a text is not the version before of the next.
func TestAVersionThatIsGoneIsRememberedByWhatNoLaterOneWrote(t *testing.T) {
	t.Parallel()
	const third = "2.1.352"
	e := begun(t, beat, start)
	e.ran(newV, look, writes(start))
	e.ran(newV, time.Hour, lacks(beat))
	e.tell(usable(third))
	e.use(third)
	want := []string{oldV + " " + beat, newV + " " + start}
	var got []string
	for _, r := range e.stored() {
		got = append(got, r.version+" "+r.text)
	}
	if !slices.Equal(got, want) {
		t.Errorf("kept %q, want %q", got, want)
	}
	e.ran(third, look, writes(start))
	e.ran(third, 25*time.Hour, lacks(beat))
	e.wantSilent("the version before the last wrote it", beat)
	e.ran(third, look, writes(beat))
	e.tell(usable(third))
	for _, r := range e.stored() {
		if r.version != third {
			t.Errorf("%+v is still kept", r)
		}
	}
}

// A clock that was put back does not leave a text with a time to come, which no line
// would ever be newer than.
func TestATextSeenInTheFutureIsSeenAgain(t *testing.T) {
	t.Parallel()
	e := begun(t, beat)
	ahead := func(now time.Time) services.Texts { return writes(beat)(now.Add(365 * day)) }
	e.ran(newV, look, ahead)
	e.ran(newV, 23*time.Hour, lacks(beat))
	e.ran(newV, look, writes(beat))
	e.ran(newV, 2*time.Hour, lacks(beat))
	e.wantSilent("it came an hour ago")
}
