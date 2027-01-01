package online

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/store"
)

// putDay writes a folder's row of the day that holds t, with the times that
// were added up in the row before they were worked out from the state record.
func putDay(tx *store.Tx, folder string, t time.Time, loc *time.Location, former dayTime) error {
	d := dayOf(t, loc)
	_, err := tx.Exec(`INSERT INTO online_daily (folder, day, day_start, day_end, offline_ms, unobserved_ms) VALUES (?, ?, ?, ?, ?, ?)`,
		folder, d.Day, d.Start.UnixMilli(), d.End.UnixMilli(), former.offline, former.unobserved)
	return err
}

func (f *dayFixture) tx(fn func(tx *store.Tx) error) {
	f.t.Helper()
	if err := f.w.c.Tx(fn); err != nil {
		f.t.Fatal(err)
	}
}

// want checks one day's times to the second.
func (f *dayFixture) want(folder, day string, offline, unobserved time.Duration) {
	f.t.Helper()
	r := f.mustRow(folder, day)
	if r.OfflineSeconds != int64(offline/time.Second) || r.UnobservedSeconds != int64(unobserved/time.Second) {
		f.t.Errorf("%s: offline %ds, unobserved %ds; want %ds and %ds", day, r.OfflineSeconds, r.UnobservedSeconds,
			int64(offline/time.Second), int64(unobserved/time.Second))
	}
}

// sums adds up what folders states says of a folder between two times.
func (f *dayFixture) sums(folder string, from, to time.Time) (offline, unobserved time.Duration) {
	f.t.Helper()
	for _, s := range f.states(StatesArgs{Folder: folder}).States {
		a, b := s.From, f.h.Clock.Now()
		if s.Until != nil {
			b = *s.Until
		}
		if a.Before(from) {
			a = from
		}
		if b.After(to) {
			b = to
		}
		switch d := max(0, b.Sub(a)); s.State {
		case StateOnline, stateDisabled, stateRemoved:
		case stateUnobserved:
			unobserved += d
		default:
			offline += d
		}
	}
	return offline, unobserved
}

func TestADaysTimesAreThoseOfTheStateRecord(t *testing.T) {
	t.Parallel()
	f := newDayOn(t, coretest.Options{HostClock: true}, plus14) // 23:00 on 1 December, local
	f.online("a")
	f.h.Advance(40*time.Minute - signalInterval) // 23:40
	f.net.down = true
	f.reconnecting("a", "")
	f.h.Advance(40 * time.Minute) // 00:20
	f.net.down = false
	f.h.Advance(keyProbeInterval.Get(f.w.c.Settings()))
	f.online("a")
	f.h.Advance(minutes(30))
	f.sw.set("a", false)
	f.h.Advance(time.Hour)
	f.sw.set("a", true)
	f.h.Settle()
	f.online("a")
	f.h.Advance(minutes(10))
	f.h.Clock.Sleep(2 * time.Hour)
	f.h.Advance(minutes(10))

	midnight := time.Date(2026, 12, 2, 0, 0, 0, 0, plus14)
	first, second := f.mustRow("a", "2026-12-01"), f.mustRow("a", "2026-12-02")
	near(t, "offline of the first day", first.OfflineSeconds, 20*time.Minute, 2*time.Minute)
	near(t, "offline of the second day", second.OfflineSeconds, 20*time.Minute, 4*time.Minute)
	near(t, "unobserved of the second day", second.UnobservedSeconds, 2*time.Hour, 2*time.Minute)
	if first.UnobservedSeconds != 0 {
		t.Errorf("unobserved of the first day: %ds", first.UnobservedSeconds)
	}
	for _, d := range []struct {
		day      string
		from, to time.Time
	}{{"2026-12-01", midnight.AddDate(0, 0, -1), midnight}, {"2026-12-02", midnight, midnight.AddDate(0, 0, 1)}} {
		offline, unobserved := f.sums("a", d.from, d.to)
		f.want("a", d.day, offline, unobserved)
	}
	now := f.h.Clock.Now()
	for _, r := range core.ReportParts(f.w.c, reportdoc.Period{Since: now.Add(-24 * time.Hour), Until: now}).FolderDays.Rows {
		if r.Folder == "a" && r.OfflineSeconds != f.mustRow("a", r.Day).OfflineSeconds {
			t.Errorf("the report says %+v, the history %+v", r, f.mustRow("a", r.Day))
		}
	}
}

// Down from the evening before a day until the morning after it: the day
// counts whole, as long as the clock made it.
func TestADayOfTwentyThreeOrTwentyFiveHoursCountsAsLongAsItWas(t *testing.T) {
	t.Parallel()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	f := newDay(t, ny)
	for _, c := range []struct {
		folder string
		day    time.Time
		long   time.Duration
	}{
		{"spring", time.Date(2026, 3, 8, 0, 0, 0, 0, ny), 23 * time.Hour},
		{"autumn", time.Date(2025, 11, 2, 0, 0, 0, 0, ny), 25 * time.Hour},
	} {
		before, after := c.day.AddDate(0, 0, -1), c.day.AddDate(0, 0, 1)
		f.tx(func(tx *store.Tx) error {
			for _, d := range []time.Time{before, c.day, after} {
				if err := putDay(tx, c.folder, d, ny, dayTime{}); err != nil {
					return err
				}
			}
			return writeStates(tx, c.folder, []stateChange{{before, stateKept{State: StateOnline}},
				{before.Add(22 * time.Hour), stateKept{StateDown, reasonUnreachable}}, {after.Add(6 * time.Hour), stateKept{State: StateOnline}}})
		})
		f.want(c.folder, before.Format("2006-01-02"), 2*time.Hour, 0)
		f.want(c.folder, c.day.Format("2006-01-02"), c.long, 0)
		f.want(c.folder, after.Format("2006-01-02"), 6*time.Hour, 0)
	}
}

// A host that ran a release without the state record has days that only the
// row tells of, and one in the middle of which the record began.
func TestDaysFromBeforeTheStateRecordKeepTheTimesInTheirRow(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	day := func(n int) time.Time { return time.Date(2026, 10, n, 0, 0, 0, 0, time.UTC) }
	const minute = int64(time.Minute / time.Millisecond)
	f.tx(func(tx *store.Tx) error {
		for i, former := range []dayTime{{10 * minute, 20 * minute}, {30 * minute, 0}, {}, {5 * minute, 0}} {
			if err := putDay(tx, "old", day(i+1), time.UTC, former); err != nil {
				return err
			}
		}
		if err := putDay(tx, "older", day(1), time.UTC, dayTime{minute, 2 * minute}); err != nil {
			return err
		}
		online, down := stateKept{State: StateOnline}, stateKept{StateDown, "exit 1"}
		return writeStates(tx, "old", []stateChange{{day(2).Add(14 * time.Hour), online},
			{day(2).Add(15 * time.Hour), down}, {day(2).Add(15*time.Hour + minutes(4)), online},
			{day(3).Add(15 * time.Hour), down}, {day(3).Add(15*time.Hour + minutes(7)), online},
			// The version changed on this day: its row has the morning alone.
			{day(4).Add(9 * time.Hour), down}, {day(4).Add(9*time.Hour + minutes(5)), online},
			{day(4).Add(15 * time.Hour), down}, {day(4).Add(15*time.Hour + minutes(8)), online}})
	})
	f.want("old", "2026-10-01", 10*time.Minute, 20*time.Minute)
	f.want("old", "2026-10-02", 30*time.Minute, 0)
	f.want("old", "2026-10-03", 7*time.Minute, 0)
	f.want("old", "2026-10-04", 13*time.Minute, 0)
	f.want("older", "2026-10-01", time.Minute, 2*time.Minute) // a folder with no state record at all
}

func TestTheSweepLeavesTheTimesOfADayItKeeps(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(minutes(5))
	f.net.down = true
	f.h.Advance(minutes(6))
	f.net.down = false
	f.connect("a")
	f.h.Advance(minutes(5))
	before := f.mustRow("a", "2026-12-01")
	if before.OfflineSeconds < 240 {
		t.Fatalf("offline %ds", before.OfflineSeconds)
	}
	// The outage ended before the retention, the day it was in did not.
	f.sweepAt(f.h.Clock.Now().Add(90 * 24 * time.Hour))
	if after := f.mustRow("a", "2026-12-01"); after.OfflineSeconds != before.OfflineSeconds {
		t.Errorf("offline %ds before the sweep, %ds after it", before.OfflineSeconds, after.OfflineSeconds)
	}
}

func TestADayIsReadFromTheStateRecordWithoutTheRowsBesideIt(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	begin := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	f.tx(func(tx *store.Tx) error {
		if _, err := tx.Exec(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 7199)
			INSERT INTO online_states (folder, at, state) SELECT 'long', ?1 + i * 3600000, CASE i % 2 WHEN 0 THEN 'online' ELSE 'down' END FROM n`,
			begin.UnixMilli()); err != nil {
			return err
		}
		day := begin.AddDate(0, 0, 100)
		got, err := stretches(tx, "long", day.UnixMilli()+1, day.AddDate(0, 0, 1).UnixMilli())
		if err != nil {
			return err
		}
		if len(got) != 24 || got[0].from != day.UnixMilli() || got[23].until != day.AddDate(0, 0, 1).UnixMilli() {
			t.Errorf("%d stretches: %+v", len(got), got)
		}
		plan, err := planOf(tx, stretchesSQL, "long", 1, 2)
		for _, step := range plan {
			if strings.Contains(step, "online_states") && !strings.Contains(step, "(folder=? AND at") {
				t.Errorf("reads more than the day: %s", step)
			}
		}
		return err
	})
}

// planOf is how the database carries a statement out, step by step.
func planOf(tx *store.Tx, statement string, args ...any) (steps []string, err error) {
	rows, err := tx.Query(`EXPLAIN QUERY PLAN `+statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, unused int
		var step string
		if err := rows.Scan(&id, &parent, &unused, &step); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, rows.Err()
}

// For each row the sweep looks at, it does not go through the folder's others
// again: a long record would hold up the warden.
func TestTheSweepGoesThroughAFoldersStatesOnce(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.tx(func(tx *store.Tx) error {
		plan, err := planOf(tx, sweepStatesSQL, "long", 2, stateRemoved)
		if len(plan) == 0 {
			t.Error("no plan")
		}
		for _, step := range plan {
			if strings.Contains(step, "CORRELATED") || strings.Contains(step, "online_states") && !strings.Contains(step, "(folder=? AND at<?)") {
				t.Errorf("%s", step)
			}
		}
		return err
	})
}

// The states are kept for the oldest day a folder still has, not for that of
// another folder.
func TestTheSweepKeepsTheStatesOfAFoldersOwnOldestDay(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	day := func(n, hour int) time.Time { return time.Date(2026, 10, n, hour, 0, 0, 0, time.UTC) }
	f.tx(func(tx *store.Tx) error {
		for folder, days := range map[string][]int{"both": {1, 2}, "later": {2}} {
			for _, n := range days {
				if err := putDay(tx, folder, day(n, 0), time.UTC, dayTime{}); err != nil {
					return err
				}
			}
			if err := writeStates(tx, folder, []stateChange{{day(1, 0), stateKept{State: StateOnline}}, {day(1, 3), stateKept{StateDown, "exit 1"}},
				{day(1, 5), stateKept{State: StateOnline}}}); err != nil {
				return err
			}
		}
		return nil
	})
	f.sweepAt(day(1, 12).Add(90 * 24 * time.Hour))
	f.want("both", "2026-10-01", 2*time.Hour, 0)
	for folder, want := range map[string]string{"both": "online down/exit 1 online", "later": "online"} {
		if got := line(f.states(StatesArgs{Folder: folder})); got != want {
			t.Errorf("%s: %q, want %q", folder, got, want)
		}
	}
}

// Down now, and not for the rest of the day.
func TestAnOutageThatGoesOnCountsUpToNow(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC) // 09:00
	f.online("a")
	f.net.down = true
	f.reconnecting("a", "")
	f.h.Advance(minutes(8))
	f.wantState("a", StateDown, reasonUnreachable)
	near(t, "offline in the history", f.mustRow("a", "2026-12-01").OfflineSeconds, 8*time.Minute, time.Minute)
	now := f.h.Clock.Now()
	found := false
	for _, r := range core.ReportParts(f.w.c, reportdoc.Period{Since: now.Add(-time.Hour), Until: now}).FolderDays.Rows {
		if r.Folder == "a" {
			found = true
			near(t, "offline in the report", r.OfflineSeconds, 8*time.Minute, time.Minute)
		}
	}
	if !found {
		t.Error("the report has no day of the folder")
	}
}

func TestWhichStatesCountAsNotOnline(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	day := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		state               string
		offline, unobserved time.Duration
	}{
		{StateStarting, time.Hour, 0}, {StateDown, time.Hour, 0}, {StateNeedsAction, time.Hour, 0}, {stateMissing, time.Hour, 0},
		{StateOnline, 0, 0}, {stateDisabled, 0, 0}, {stateRemoved, 0, 0}, {stateUnobserved, 0, time.Hour},
	} {
		f.tx(func(tx *store.Tx) error {
			if err := putDay(tx, c.state, day, time.UTC, dayTime{}); err != nil {
				return err
			}
			return writeStates(tx, c.state, []stateChange{{day, stateKept{State: StateOnline}}, {day.Add(9 * time.Hour), stateKept{State: c.state}},
				{day.Add(10 * time.Hour), stateKept{State: StateOnline}}})
		})
		f.want(c.state, "2026-10-01", c.offline, c.unobserved)
	}
}

func TestTheDayInWhichTheRecordBeganHasTheTimesThatTellOfMore(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	day := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	const minute = int64(time.Minute / time.Millisecond)
	for _, c := range []struct {
		folder              string
		former              dayTime
		offline, unobserved time.Duration
	}{
		{"record", dayTime{5 * minute, 10 * minute}, 20 * time.Minute, 0},
		{"row", dayTime{5 * minute, 30 * minute}, 5 * time.Minute, 30 * time.Minute},
	} {
		f.tx(func(tx *store.Tx) error {
			if err := putDay(tx, c.folder, day, time.UTC, c.former); err != nil {
				return err
			}
			return writeStates(tx, c.folder, []stateChange{{day.Add(10 * time.Hour), stateKept{StateDown, "exit 1"}},
				{day.Add(10*time.Hour + minutes(20)), stateKept{State: StateOnline}}})
		})
		f.want(c.folder, "2026-10-01", c.offline, c.unobserved)
	}
}

func TestEveryDayTheHostSleptThroughHasItsRow(t *testing.T) {
	t.Parallel()
	f := newDayOn(t, coretest.Options{HostClock: true}, time.UTC) // 09:00 on 1 December
	f.online("a")
	f.h.Clock.Sleep(3 * 24 * time.Hour)
	f.h.Advance(minutes(2))
	f.want("a", "2026-12-02", 0, 24*time.Hour)
	f.want("a", "2026-12-03", 0, 24*time.Hour)
}

// The days of a host that moves to another time zone lie end to end: the day
// of the change is shorter or longer, and no hour is in two days or in none.
func TestAChangeOfTheTimeZoneLeavesNoTimeOutAndCountsNoneTwice(t *testing.T) {
	t.Parallel()
	west := time.FixedZone("west", -11*3600)
	for _, c := range []struct {
		name     string
		from, to *time.Location
		after    time.Duration // from 09:00 UTC on 1 December until the change
		days     []string
	}{
		{"east, the same day", time.UTC, plus14, 30 * time.Minute, []string{"2026-12-01", "2026-12-02", "2026-12-03"}},
		{"east, into the next day", time.UTC, plus14, 2 * time.Hour, []string{"2026-12-01", "2026-12-02", "2026-12-03"}},
		{"east, past a whole day", west, plus14, 2*time.Hour + 10*time.Minute, []string{"2026-11-30", "2026-12-01", "2026-12-02", "2026-12-03"}},
		{"west, the same day", plus14, time.UTC, 30 * time.Minute, []string{"2026-12-01", "2026-12-02"}},
		{"west, just after midnight", plus14, time.UTC, 65 * time.Minute, []string{"2026-12-01", "2026-12-02"}},
	} {
		f := newDay(t, c.from)
		f.net.down = true
		f.h.Advance(c.after)
		f.h.W.Close()
		f.m.loc = c.to
		f.h.Restart()
		f.h.Advance(minutes(5))
		check := func(when string) {
			t.Helper()
			// The folder was never online, so all of the time since its first state counts.
			states := f.states(StatesArgs{Folder: "a"}).States
			passed := f.h.Clock.Now().Sub(states[len(states)-1].From)
			if line := line(StatesReply{States: states}); strings.Contains(line, "online") {
				t.Fatalf("%s: %s", c.name, line)
			}
			var sum time.Duration
			days := f.history(HistoryArgs{Folder: "a"}).Days
			for _, d := range days {
				sum += time.Duration(d.OfflineSeconds+d.UnobservedSeconds) * time.Second
			}
			if off := passed - sum; off < 0 || off > 5*time.Second {
				t.Errorf("%s, %s: %s in the days, %s went by: %+v", c.name, when, sum, passed, days)
			}
		}
		check("after the change")
		f.h.W.Close()
		f.h.Clock.Advance(30 * time.Hour)
		f.h.Restart()
		f.h.Advance(minutes(2))
		check("a day later")
		var got []string
		for _, d := range f.history(HistoryArgs{Folder: "a"}).Days {
			got = append(got, d.Day)
		}
		slices.Reverse(got)
		if !slices.Equal(got, c.days) {
			t.Errorf("%s: days %v, want %v", c.name, got, c.days)
		}
	}
}

// formerCount adds the times up as the program did before it worked them out
// from the state record: at every look, by what held since the last one.
type formerCount struct {
	dayCount
	open          bool
	en, online    bool
	last, gapFrom time.Time
}

// How a stretch between two looks counts.
const (
	countsNot        = "not counted"
	countsOffline    = "offline"
	countsUnobserved = "unobserved"
)

func countAs(state string) string {
	switch state {
	case StateOnline, stateDisabled, stateRemoved, "":
		return countsNot
	case stateUnobserved:
		return countsUnobserved
	}
	return countsOffline
}

// dayCount adds times up by day.
type dayCount struct {
	loc  *time.Location
	days map[string]*dayTime
	day  daySpan // the last one added to
}

// add adds from..to to the days it lies in.
func (c *dayCount) add(from, to time.Time, as string) {
	spans := []daySpan{c.day}
	if from.Before(c.day.Start) || to.After(c.day.End) {
		spans = daySpans(from, to, c.loc)
	}
	for _, d := range spans {
		a, b := d.Start, d.End
		if a.Before(from) {
			a = from
		}
		if b.After(to) {
			b = to
		}
		if c.day = d; c.days[d.Day] == nil {
			c.days[d.Day] = &dayTime{}
		}
		switch ms := b.Sub(a).Milliseconds(); as {
		case countsOffline:
			c.days[d.Day].offline += ms
		case countsUnobserved:
			c.days[d.Day].unobserved += ms
		}
	}
}

// look counts the time since the last look and says as what.
func (o *formerCount) look(now time.Time, en, online bool) string {
	as := countsNot
	from := o.last
	switch {
	case o.open && o.en && now.Sub(o.last) > unseenAfter:
		as = countsUnobserved
	case o.open && o.en && !o.online:
		as = countsOffline
	case !o.gapFrom.IsZero() && en:
		as, from = countsUnobserved, o.gapFrom
	}
	if !from.IsZero() {
		o.add(from, now, as)
	}
	o.open, o.en, o.online, o.last, o.gapFrom = true, en, online, now, time.Time{}
	return as
}

// stop is the end of the warden, or with off of the record.
func (o *formerCount) stop(off bool) {
	o.gapFrom = time.Time{}
	if o.open && o.en && !off {
		o.gapFrom = o.last
	}
	o.open = false
}

// Why the state record counts a stretch between two looks otherwise than the
// former way did.
const (
	whyReplaced = "a warden replaced within three minutes is no time nobody watched"
	whyUnknown  = "a state not known yet, as after a warden's start, leaves the one from before"
	whyNextLook = "after a time nobody watched the state waits for the next look"
	whyDisabled = "a time nobody watched is one for a disabled folder too"
	whyMissing  = "a folder whose path is gone is not online, whatever its service says"
	whyOff      = "the time the record was off is a time nobody watched"
)

// aYear is a folder's year as the looks saw it, counted both ways.
type aYear struct {
	t       *testing.T
	now     time.Time
	en, off bool
	missing bool
	known   bool // the state is known again since the warden's start
	state   stateKept
	former  *formerCount
	kept    stateKept
	last    time.Time
	fresh   bool // no look has known the state yet since a time nobody watched but the first after it
	unknown bool // the last look did not know the state
	gone    bool // the warden was replaced since the last look
	rows    []stateChange
	want    dayCount // by the state record, look by look
	why     map[string]time.Duration
}

func (y *aYear) stateNow() stateKept {
	switch {
	case !y.en:
		return stateKept{State: stateDisabled}
	case y.missing:
		return stateKept{State: stateMissing}
	case !y.known:
		return stateKept{}
	}
	return y.state
}

// look is one look of the warden: both ways count the time since the last
// one, and where they differ the reason has to be a known one.
func (y *aYear) look() {
	if y.off {
		return
	}
	gap := y.now.Sub(y.last)
	was := y.former.look(y.now, y.en, y.known && y.state.State == StateOnline)
	unwatched := gap > unseenAfter && y.kept.State != "" && y.kept.State != stateUnobserved
	is := countAs(y.kept.State)
	if unwatched {
		is = countsUnobserved
	}
	y.want.add(y.last, y.now, is)
	if is != was && gap > 0 {
		why := ""
		switch {
		case y.kept.State == stateUnobserved && y.fresh:
			why = whyNextLook
		case y.gone && gap <= unseenAfter:
			why = whyReplaced
		case unwatched && was == countsNot:
			why = whyDisabled
		case y.kept.State == stateMissing:
			why = whyMissing
		case y.unknown:
			why = whyUnknown
		default:
			y.t.Fatalf("%s to %s: %s by the state record (%+v), %s before", y.last, y.now, is, y.kept, was)
		}
		y.why[why] += gap
	}
	add := stateRows(y.kept, y.stateNow(), y.last, y.now)
	if n := len(add); n > 0 {
		y.kept = add[n-1].stateKept
		y.rows = append(y.rows, add...)
	}
	y.unknown = y.stateNow().State == ""
	y.fresh, y.gone, y.last = gap > unseenAfter || y.fresh && !y.known, false, y.now
}

// turn switches the record off or on.
func (y *aYear) turn(off bool) {
	if off {
		// The former way left out what was since the last look.
		if as := countAs(y.kept.State); as != countsNot {
			y.why[whyOff] += y.now.Sub(y.last)
		}
		y.want.add(y.last, y.now, countAs(y.kept.State))
		y.former.stop(true)
		y.kept = stateKept{State: stateUnobserved}
		y.rows = append(y.rows, stateChange{y.now, y.kept})
	} else {
		y.want.add(y.last, y.now, countsUnobserved)
		y.why[whyOff] += y.now.Sub(y.last)
	}
	y.off, y.last, y.fresh, y.gone = off, y.now, !off, false
	y.look()
}

type atTime struct {
	at time.Time
	do func()
}

// happenings are the year's: outages at any hour, restarts, an hour disabled,
// sleeps, wardens replaced and away, a path that is gone and the record off.
func (y *aYear) happenings(from, to time.Time) []atTime {
	r := rand.New(rand.NewPCG(7, 11))
	var out []atTime
	for i, day := 0, from; day.Before(to); i, day = i+1, day.AddDate(0, 0, 1) {
		at := func(do func()) time.Time {
			t := day.Add(time.Duration(r.IntN(24*3600)) * time.Second)
			out = append(out, atTime{t, do})
			return t
		}
		later := func(t time.Time, do func()) { out = append(out, atTime{t, do}) }
		is := func(state, reason string) func() { return func() { y.state = stateKept{state, reason}; y.look() } }
		start := func() {
			y.known = false
			y.former.stop(y.off)
			y.gone = true
		}
		for range r.IntN(3) {
			t := at(is(StateDown, reasonUnreachable))
			later(t.Add(time.Duration(1+r.IntN(9000))*time.Second), is(StateOnline, ""))
		}
		later(at(is(StateStarting, "")).Add(20*time.Second), is(StateOnline, ""))
		if i%5 == 1 {
			t := at(func() { y.en = false; y.look() })
			later(t.Add(time.Hour), func() { y.en = true; y.state = stateKept{State: StateStarting}; y.look() })
			later(t.Add(time.Hour+20*time.Second), is(StateOnline, ""))
		}
		if i%3 == 2 {
			at(func() { y.now = y.now.Add(2 * time.Hour); y.look() })
		}
		if i%25 == 3 { // disabled, and the host asleep in it
			t := at(func() { y.en = false; y.look() })
			later(t.Add(10*time.Minute), func() { y.now = y.now.Add(3 * time.Hour); y.look() })
			later(t.Add(4*time.Hour), func() { y.en = true; y.look() })
		}
		if i%2 == 0 || i%7 == 5 {
			away := 20 * time.Second
			if i%7 == 5 {
				away = 5 * time.Hour
			}
			t := at(func() { start(); y.now = y.now.Add(away); y.look() })
			later(t.Add(away+5*time.Second), func() { y.known = true; y.look() })
		}
		if i%11 == 4 {
			later(at(func() { y.missing = true; y.look() }).Add(30*time.Minute), func() { y.missing = false; y.look() })
		}
		if i%30 == 6 {
			later(at(func() { y.turn(true) }).Add(time.Hour), func() { y.turn(false) })
		}
	}
	slices.SortStableFunc(out, func(a, b atTime) int { return cmp.Compare(a.at.UnixNano(), b.at.UnixNano()) })
	return out
}

// A year of looks, one a minute and one at every change: each day's times by
// the state record are compared with those the program added up before, and
// every difference is one of six that the record's own rules make. A day
// with none of them has the same times to the second.
func TestAYearOfDaysHasTheTimesOfBeforeButForWhatTheStateRecordSaysOtherwise(t *testing.T) {
	t.Parallel()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	from, to := time.Date(2025, 11, 1, 0, 0, 0, 0, ny), time.Date(2026, 11, 1, 0, 0, 0, 0, ny)
	y := &aYear{t: t, now: from, last: from, en: true, known: true, state: stateKept{State: StateOnline},
		former: &formerCount{dayCount: dayCount{loc: ny, days: map[string]*dayTime{}}},
		want:   dayCount{loc: ny, days: map[string]*dayTime{}}, why: map[string]time.Duration{}}
	y.look()
	todo := y.happenings(from, to)
	for tick := from; tick.Before(to); tick = tick.Add(time.Minute) {
		for len(todo) > 0 && !todo[0].at.After(tick) {
			if todo[0].at.After(y.now) {
				y.now = todo[0].at
			}
			todo[0].do()
			todo = todo[1:]
		}
		if tick.After(y.now) {
			y.now = tick
			y.look()
		}
	}
	y.look()

	f := newDay(t, ny)
	f.tx(func(tx *store.Tx) error {
		for day := from; day.Before(to); day = day.AddDate(0, 0, 1) {
			former := y.former.days[day.Format("2006-01-02")]
			if former == nil {
				former = &dayTime{}
			}
			if err := putDay(tx, "year", day, ny, *former); err != nil {
				return err
			}
		}
		// The record goes on after the year, so that its last state ends.
		return writeStates(tx, "year", append(y.rows, stateChange{y.now, stateKept{State: stateRemoved}}))
	})
	days := f.history(HistoryArgs{Folder: "year", Limit: ptr(0)}).Days
	if len(days) != 365 {
		t.Fatalf("%d days", len(days))
	}
	same := 0
	for _, d := range days {
		want, former := y.want.days[d.Day], y.former.days[d.Day]
		if d.OfflineSeconds != want.offline/1000 || d.UnobservedSeconds != want.unobserved/1000 {
			t.Errorf("%s: offline %ds, unobserved %ds; look by look %ds and %ds (%s)", d.Day, d.OfflineSeconds, d.UnobservedSeconds,
				want.offline/1000, want.unobserved/1000, fmt.Sprintf("before %+v", *former))
		}
		if *want == *former {
			same++
		}
	}
	for _, why := range []string{whyReplaced, whyUnknown, whyNextLook, whyDisabled, whyMissing, whyOff} {
		if y.why[why] == 0 {
			t.Errorf("no day tells of this: %s", why)
		}
		t.Logf("%8s  %s", y.why[why], why)
	}
	if same < 60 {
		t.Errorf("only %d days have the times of before", same)
	}
	t.Logf("%d of %d days are the same, %d rows in the state record", same, len(days), len(y.rows))
}

// Nobody watched for two days: each of them has a row, also when the folder
// is found disabled after them.
func TestEveryDayNobodyWatchedAnEnabledFolderHasItsRow(t *testing.T) {
	t.Parallel()
	for _, enabled := range []bool{true, false} {
		f := newDay(t, time.UTC) // 09:00 on 1 December
		f.online("a")
		f.h.Advance(minutes(5) - signalInterval)
		f.h.W.Close()
		f.h.Clock.AdvanceTo(time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC))
		f.sw.enabled["a"] = enabled
		f.h.Restart()
		f.h.Advance(time.Minute)
		f.want("a", "2026-12-02", 0, 24*time.Hour)
		f.want("a", "2026-12-03", 0, 24*time.Hour)
		near(t, "unobserved of the first day", f.mustRow("a", "2026-12-01").UnobservedSeconds, 14*time.Hour+55*time.Minute, time.Minute)
		near(t, "unobserved of the last day", f.mustRow("a", "2026-12-04").UnobservedSeconds, 6*time.Hour, 2*time.Minute)
	}
}
