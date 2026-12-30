package reports_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extform"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

const day = 24 * time.Hour

func TestTheFirstReportComesAtOnceWithTheWeekBeforeAndThenOneEveryInterval(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	begin := w.Clock.Now() // nine o'clock
	w.choose("ship", true, time.Hour)
	r := w.last("ship")
	if len(w.given["ship"]) != 1 || r.Schema != 1 || r.Kind != "report" || r.Since != at(begin.Add(-7*day)) || r.Until != at(begin) || *r.Every != "1h" {
		t.Fatalf("the first: %d, %+v", len(w.given["ship"]), r)
	}
	if h := r.Host; len(h.ID) < 16 || h.Name != "box" || h.System == "" || h.User == "" || h.Nestbox == "" || *h.ClaudeCode != "2.1.352" || *h.Login.ID != "home" {
		t.Fatalf("the host: %+v", h)
	}
	// The logins are those the other parts and the host name.
	if len(r.Logins.Rows) != 2 || r.Logins.Rows[0].Login != "home" || r.Logins.Rows[1].Login != "work" {
		t.Fatalf("the logins: %+v", r.Logins)
	}
	if p := r.Logins.Rows; p[0].Plan == nil || *p[0].Plan != "Claude Ultra" || p[1].Plan != nil {
		t.Fatalf("their plans, from the readings: %+v", p)
	}
	// The hour that ended at nine is not over for long enough.
	tk := r.Tokens.Rows
	if len(tk) != 7*24-1 || tk[0].Hour != at(begin.Add(-7*day)) || *tk[0].Login != "work" || tk[len(tk)-1].Hour != at(begin.Add(-2*time.Hour)) {
		t.Fatalf("%d rows of tokens, from %s to %s", len(tk), tk[0].Hour, tk[len(tk)-1].Hour)
	}
	w.Advance(30 * time.Minute)
	if len(w.given["ship"]) != 1 {
		t.Fatal("one came within the interval")
	}
	w.Advance(3 * time.Hour)
	if n := len(w.given["ship"]); n != 4 {
		t.Fatalf("%d after three more hours", n)
	}
	seen := map[string]int{}
	until := ""
	for i, r := range w.given["ship"] {
		if i > 0 && r.Since != until {
			t.Errorf("report %d begins at %s, the one before ended at %s", i+1, r.Since, until)
		}
		until = r.Until
		if r.Host.ID != w.given["ship"][0].Host.ID {
			t.Error("the installation has another id")
		}
		for _, k := range r.Tokens.Rows {
			seen[k.Hour]++
		}
	}
	for h, n := range seen {
		if n != 1 {
			t.Errorf("the hour %s was given %d times", h, n)
		}
	}
	if n := w.note("ship"); n.LastAt == nil || n.NextAt == nil || !n.NextAt.Equal(begin.Add(4*time.Hour)) || w.state("ship") != "ok " {
		t.Fatalf("the list: %+v, %s", n, w.state("ship"))
	}
}

func TestAReportNotTakenIsTriedAgainAndTheNextCoversAllSince(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, time.Hour)
	taken := w.last("ship").Until
	w.ends = away
	w.Advance(time.Hour)
	if got := w.state("ship"); got != "problem its report was not taken: no route; tried again at "+w.Clock.Now().Add(time.Minute).Local().Format("2006-01-02 15:04") {
		t.Fatalf("the state: %q", got)
	}
	for i, wait := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, time.Hour} {
		n := len(w.given["ship"])
		w.Advance(wait - 30*time.Second)
		if len(w.given["ship"]) != n {
			t.Fatalf("try %d came early", i+2)
		}
		w.Advance(time.Minute - 30*time.Second)
		if len(w.given["ship"]) != n+1 {
			t.Fatalf("try %d did not come after %s", i+2, wait)
		}
	}
	// A week later status has long marked it, and one report brings it all.
	w.Clock.Sleep(6 * day)
	w.Advance(3 * time.Hour)
	if l := w.late(); !slices.Equal(l, []string{"ship"}) {
		t.Fatalf("status: %v", l)
	}
	// The record of another that does not read leaves what is known of this one.
	if err := coretest.ChangeExtension(w.Layout, "torn", func(r *extform.Row) { r.Unread = "its record x cannot be read" }); err != nil {
		t.Fatal(err)
	}
	core.Extensions(w.c).Changed("torn")
	w.Settle()
	if l := w.late(); !slices.Equal(l, []string{"ship"}) {
		t.Fatalf("beside one whose record does not read: %v", l)
	}
	w.ends = func(string) extform.Outcome { return extform.Outcome{End: extform.Done} }
	n := len(w.given["ship"])
	w.changed("ship") // an address corrected with set: tried at once
	if r := w.last("ship"); len(w.given["ship"]) != n+1 || r.Since != taken {
		t.Fatalf("after a week: %d more, from %s, want from %s", len(w.given["ship"])-n, r.Since, taken)
	}
	if len(w.late()) != 0 || w.state("ship") != "ok " {
		t.Fatalf("after it was taken: %v %s", w.late(), w.state("ship"))
	}
	// The interval goes on as if none had failed: on the full hour.
	if n := w.note("ship"); n.NextAt.Minute() != 0 || n.NextAt.Sub(w.Clock.Now()) > time.Hour {
		t.Fatalf("the next one: %s, now %s", n.NextAt, w.Clock.Now())
	}
}

func TestAReportCountsAsLateOnceItIsADayOverdue(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, time.Hour)
	w.ends = away
	w.Advance(time.Hour) // it is due
	w.Advance(day - time.Minute)
	if l := w.late(); len(l) != 0 {
		t.Errorf("overdue for less than a day: %v", l)
	}
	w.Advance(2 * time.Minute)
	if l := w.late(); !slices.Equal(l, []string{"ship"}) {
		t.Errorf("overdue for a day: %v", l)
	}
}

// One whose manifest gains a report in place hands nothing over until that is chosen.
func TestAnExtensionThatGainsAReportIsGivenNoneUntilItIsChosen(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dir := filepath.Join(w.Layout.Home, "log")
	write := func(report string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(extdir.Head("log", "1.0.0", "b")+`,
			"commands": [{"name": "list", "kind": "query", "brief": "b", "run": ["sh"]}]`+report+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
		w.changed("log")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := coretest.SaveExtension(w.Layout, "log", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir}}); err != nil {
		t.Fatal(err)
	}
	write("")
	write(`, "report": {"every": "1h", "run": ["sh"]}`)
	w.Advance(2 * day)
	if n := len(w.given["log"]); n != 0 || len(w.late()) != 0 {
		t.Errorf("%d given, late %v", n, w.late())
	}
	w.choose("log", true, time.Hour)
	if n := len(w.given["log"]); n != 1 {
		t.Errorf("%d given once it was chosen", n)
	}
}

func TestASleepIsMadeUpByOneReportSoonAfterWaking(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, time.Hour)
	taken := w.last("ship").Until
	w.Advance(10 * time.Minute)
	w.Clock.Sleep(2 * day)
	w.Advance(2 * time.Minute)
	if r := w.last("ship"); len(w.given["ship"]) != 2 || r.Since != taken {
		t.Fatalf("%d reports, the last from %s", len(w.given["ship"]), r.Since)
	}
}

func TestARestartGoesOnWhereTheLastReportTakenEnded(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, time.Hour)
	first := w.last("ship")
	w.Restart()
	w.Settle()
	if len(w.given["ship"]) != 1 {
		t.Fatal("a restart gave another report within the interval")
	}
	w.Advance(time.Hour)
	if r := w.last("ship"); len(w.given["ship"]) != 2 || r.Since != first.Until || r.Host.ID != first.Host.ID {
		t.Fatalf("after a restart: %+v", r)
	}
}

func TestTokensThatCouldNotBeCountedComeLaterAndThoseOfACountTurnedOffDoNot(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, time.Hour)
	w.Advance(10 * time.Minute) // ten past nine
	w.countErr = errForm
	w.Advance(2 * time.Hour)
	if p := w.last("ship").Tokens; p.State != reportdoc.Unavailable || *p.Reason != "form_unknown" || len(p.Rows) != 0 {
		t.Fatalf("in another form: %+v", p)
	}
	w.countErr = nil
	w.Advance(time.Hour) // the report of twelve: the hours from eight to ten
	if p := w.last("ship").Tokens; p.State != reportdoc.OK || len(p.Rows) != 3 {
		t.Fatalf("read again: %+v", p)
	}
	w.settings("[report]\ntokens = false\n")
	n := len(w.counts)
	w.Advance(3 * time.Hour)
	if p := w.last("ship").Tokens; p.State != reportdoc.Off || len(p.Rows) != 0 || len(w.counts) != n {
		t.Fatalf("turned off: %+v, counted %d times", p, len(w.counts)-n)
	}
	w.settings("[report]\ntokens = true\n")
	w.Advance(time.Hour)
	if p := w.last("ship").Tokens; p.State != reportdoc.OK || len(p.Rows) != 1 {
		t.Fatalf("turned on again: %+v", p)
	}
}

func TestTurnedOffNoProgramRunsAndTurnedOnAgainItBeginsAWeekBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, time.Hour)
	w.ends = away
	w.Advance(time.Hour)
	w.choose("ship", false, time.Hour)
	n := len(w.given["ship"])
	w.Advance(3 * day)
	if len(w.given["ship"]) != n || w.state("ship") != "ok " || len(w.late()) != 0 {
		t.Fatalf("turned off: %d more, %s, %v", len(w.given["ship"])-n, w.state("ship"), w.late())
	}
	w.ends = func(string) extform.Outcome { return extform.Outcome{End: extform.Done} }
	w.choose("ship", true, 6*time.Hour)
	if r := w.last("ship"); len(w.given["ship"]) != n+1 || r.Since != at(w.Clock.Now().Add(-7*day)) || *r.Every != "6h" {
		t.Fatalf("turned on again: %+v", r)
	}
}

// local is a time of the day the tests begin on, or of a later one, by the host's clock.
func local(w *world, days, hour, minute int) time.Time {
	y, m, d := w.Clock.Now().In(time.Local).Date()
	return time.Date(y, m, d+days, hour, minute, 0, 0, time.Local)
}

// untils are when the reports given since were made, by the host's clock.
func (w *world) untils(since int) (out []string) {
	for _, r := range w.given["ship"][since:] {
		t, err := time.Parse(time.RFC3339, r.Until)
		if err != nil {
			w.t.Fatal(err)
		}
		out = append(out, t.In(time.Local).Format("02 15:04"))
	}
	return out
}

func TestAnIntervalThatDividesADayComesAtItsMultiplesFromMidnight(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.AdvanceTo(local(w, 1, 9, 17))
	w.choose("ship", true, 6*time.Hour)
	w.AdvanceTo(local(w, 1, 1, 0))
	if got, want := w.untils(0), []string{"02 09:17", "02 12:00", "02 18:00", "03 00:00"}; !slices.Equal(got, want) {
		t.Fatalf("every six hours: %v, want %v", got, want)
	}
	// One that was not taken moves none of the next.
	w.ends = away
	w.AdvanceTo(local(w, 0, 6, 3))
	n := len(w.given["ship"])
	w.ends = func(string) extform.Outcome { return extform.Outcome{End: extform.Done} }
	w.AdvanceTo(local(w, 0, 13, 0))
	if got, want := w.untils(n), []string{"03 06:06", "03 12:00"}; !slices.Equal(got, want) {
		t.Fatalf("after one that was not taken: %v, want %v", got, want)
	}
	// Missed ones are made up by one, and the next comes at its time.
	n = len(w.given["ship"])
	w.Clock.Sleep(27 * time.Hour)
	w.AdvanceTo(local(w, 0, 18, 30))
	if got := w.untils(n); len(got) != 2 || got[1] != "04 18:00" {
		t.Fatalf("after a sleep of a day: %v", got)
	}
	w.Restart()
	w.AdvanceTo(local(w, 1, 0, 30))
	if got := w.untils(n + 2); !slices.Equal(got, []string{"05 00:00"}) {
		t.Fatalf("after a restart: %v", got)
	}
}

// Seven hours are no part of a day: they are counted from the last time one was due, also
// where that one was taken later.
func TestAnIntervalThatDividesNoDayCountsFromTheLastOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.AdvanceTo(local(w, 1, 9, 17))
	w.choose("ship", true, 7*time.Hour)
	w.ends = away
	w.AdvanceTo(local(w, 0, 16, 17).Add(30 * time.Second))
	w.ends = func(string) extform.Outcome { return extform.Outcome{End: extform.Done} }
	n := len(w.given["ship"])
	w.AdvanceTo(local(w, 1, 7, 0))
	if got, want := w.untils(n), []string{"02 16:18", "02 23:17", "03 06:17"}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

func TestAnotherIntervalCountsFromTheChangeOn(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.AdvanceTo(local(w, 1, 9, 17))
	w.choose("ship", true, day)
	w.AdvanceTo(local(w, 0, 14, 30))
	w.choose("ship", true, 2*time.Hour) // ten, twelve and two have passed
	w.AdvanceTo(local(w, 0, 15, 0))
	w.Restart()
	w.AdvanceTo(local(w, 0, 16, 30))
	w.choose("ship", true, 5*time.Hour)
	w.AdvanceTo(local(w, 0, 22, 0))
	if got, want := w.untils(0), []string{"02 09:17", "02 16:00", "02 21:30"}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

// An installation that comes from 0.4.1 has counted an hour from the last report: the next
// is at the full hour, from where the last one ended.
func TestAReportGoesOnFromTheProgressOfAnEarlierVersion(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.AdvanceTo(local(w, 1, 9, 17))
	w.choose("ship", true, time.Hour)
	first := w.last("ship").Until
	// As that version kept it once the one of 10:17 was taken.
	if err := w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE reports_progress SET due = ?, until = ?, tokens = ?, tries = 0`,
			local(w, 0, 10, 17).UnixMilli(), local(w, 0, 10, 17).UnixMilli(), local(w, 0, 10, 0).UnixMilli())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.AdvanceTo(local(w, 0, 9, 40))
	w.Clock.Sleep(45 * time.Minute)
	w.Restart()
	w.AdvanceTo(local(w, 0, 12, 30))
	given := w.given["ship"][1:]
	if got, want := w.untils(1), []string{"02 11:00", "02 12:00"}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
	if given[0].Since != at(local(w, 0, 10, 17)) || given[1].Since != given[0].Until || first >= given[0].Since {
		t.Fatalf("from %s and %s", given[0].Since, given[1].Since)
	}
}

func TestAnAccountNotKnownYetIsAskedForOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.orgs = nil
	w.choose("ship", true, time.Hour)
	if r := w.last("ship"); w.loginAsk != 1 || r.Tokens.State != reportdoc.OK || r.Tokens.Rows[0].Login != nil {
		t.Fatalf("asked %d times, %+v", w.loginAsk, r.Tokens.Rows[0])
	}
}

func TestTheReportCanBeSeenAndSentAgainWithoutMovingAnything(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, time.Hour)
	next := w.note("ship").NextAt
	var r reportdoc.Report
	w.Decode(w.Call(coretest.Terminal(), true, extform.OpReport, extform.ReportArgs{}), &r)
	if len(w.given["ship"]) != 1 || r.Every != nil || r.Since != at(w.Clock.Now().Add(-day)) || len(r.Tokens.Rows) != 23 {
		t.Fatalf("shown: %d given, since %s, %d hours", len(w.given["ship"]), r.Since, len(r.Tokens.Rows))
	}
	since := at(w.Clock.Now().Add(-3 * day))
	w.ends = away
	var tried extform.ReportTried
	w.Decode(w.Call(coretest.Terminal(), true, extform.OpReportSend, extform.ReportSendArgs{Extension: "ship", Since: since}), &tried)
	if tried.Taken || tried.Reason != "no route" || w.last("ship").Since != since || *w.last("ship").Every != "1h" {
		t.Fatalf("sent: %+v, %+v", tried, w.last("ship"))
	}
	if w.state("ship") != "ok " || !w.note("ship").NextAt.Equal(*next) {
		t.Fatalf("sending it changed its state: %s", w.state("ship"))
	}
	w.choose("ship", false, time.Hour)
	for _, name := range []string{"ship", "nobody"} {
		if r := w.Call(coretest.Terminal(), true, extform.OpReportSend, extform.ReportSendArgs{Extension: name}); r.OK || r.Error.Exit != api.ExitError {
			t.Fatalf("%s, whose report is not on: %+v", name, r)
		}
	}
	if r := w.Call(coretest.Terminal(), true, extform.OpReport, extform.ReportArgs{Since: "soon"}); r.OK || r.Error.Exit != api.ExitUsage {
		t.Fatalf("a time that is none: %+v", r)
	}
}

func TestTheOutcomeOfTheTryAfterAChangeIsAnswered(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.ends = away
	w.choose("ship", true, time.Hour)
	var tried extform.ReportTried
	ask := func() {
		w.Decode(w.Call(coretest.Terminal(), true, extform.OpReportTried, extform.ReportTriedArgs{Extension: "ship"}), &tried)
	}
	if ask(); tried.Taken || tried.Reason != "no route" || !tried.NextAt.Equal(w.Clock.Now().Add(time.Minute).Round(0)) {
		t.Fatalf("not taken: %+v", tried)
	}
	w.ends = func(string) extform.Outcome { return extform.Outcome{End: extform.Done} }
	w.changed("ship")
	if tried = (extform.ReportTried{}); true {
		ask()
	}
	if !tried.Taken || tried.Reason != "" {
		t.Fatalf("taken: %+v", tried)
	}
}

// Nobody tells of a change by hand: the next report and one asked for go by the files.
func TestAnExtensionRemovedOrTurnedOffByHandIsGivenNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, time.Hour)
	w.choose("log", true, time.Hour)
	if err := coretest.RemoveExtension(w.Layout, "ship"); err != nil {
		t.Fatal(err)
	}
	if err := coretest.SaveExtension(w.Layout, "log", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: filepath.Join(w.Layout.Home, "log")},
		Report: &manifest.ReportChoice{Every: time.Hour}}); err != nil {
		t.Fatal(err)
	}
	if r := w.Call(coretest.Terminal(), true, extform.OpReportSend, extform.ReportSendArgs{Extension: "log"}); r.OK || r.Error.Code != "report_off" {
		t.Errorf("one asked for after it was turned off: %+v", r)
	}
	w.Advance(3 * time.Hour)
	if len(w.given["ship"]) != 1 || len(w.given["log"]) != 1 {
		t.Errorf("%d and %d given", len(w.given["ship"]), len(w.given["log"]))
	}
}

func TestARemovedExtensionIsForgotten(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, time.Hour)
	if err := coretest.RemoveExtension(w.Layout, "ship"); err != nil {
		t.Fatal(err)
	}
	w.changed("ship")
	w.Advance(3 * time.Hour)
	if len(w.given["ship"]) != 1 {
		t.Fatalf("%d given to a removed extension", len(w.given["ship"]))
	}
	w.choose("ship", true, time.Hour)
	if r := w.last("ship"); r.Since != at(w.Clock.Now().Add(-7*day)) {
		t.Fatalf("added again: from %s", r.Since)
	}
}

func TestAClockThatRanAheadHoldsUpNoReportAndLosesNoHour(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, 6*time.Hour)
	real := w.Clock.Now()
	w.Clock.Sleep(20 * day) // the clock jumps ahead, a report is given, and the clock is put right
	w.Advance(2 * time.Minute)
	if len(w.given["ship"]) != 2 {
		t.Fatalf("%d while it was ahead", len(w.given["ship"]))
	}
	w.Clock.SetBack(20 * day)
	w.Advance(2 * time.Hour)
	r := w.last("ship")
	if len(w.given["ship"]) != 3 || r.Until > at(real.Add(3*time.Hour)) || r.Since > at(real) || len(w.late()) != 0 {
		t.Fatalf("%d given, the last from %s to %s", len(w.given["ship"]), r.Since, r.Until)
	}
	if h := r.Tokens.Rows[0].Hour; h > at(real) {
		t.Fatalf("the hours begin at %s, the clock was right at %s", h, at(real))
	}
	w.Advance(6 * time.Hour)
	if n := len(w.given["ship"]); n != 4 {
		t.Fatalf("%d after another interval", n)
	}
}

func TestAnExtensionWhoseManifestAsksForNoReportAnyMoreIsNoProblem(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, time.Hour)
	first := w.last("ship")
	w.ends = func(string) extform.Outcome {
		return extform.Outcome{End: extform.Refused, Reason: "none asked for"}
	}
	w.Advance(2 * day)
	if n := len(w.given["ship"]); w.state("ship") != "ok " || len(w.late()) != 0 || n > 50 {
		t.Fatalf("%s, %v, tried %d times", w.state("ship"), w.late(), n)
	}
	w.ends = func(string) extform.Outcome { return extform.Outcome{End: extform.Done} }
	w.Advance(time.Hour)
	if r := w.last("ship"); r.Since != first.Until {
		t.Fatalf("asked for again: from %s, want %s", r.Since, first.Until)
	}
}

func TestAccountsThatCouldNotBeReadDoNotPassForNone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.accountsErr = "db_read"
	w.choose("ship", true, time.Hour)
	if r := w.last("ship"); r.Logins.State != reportdoc.Unavailable || *r.Logins.Reason != "db_read" || r.Tokens.State != reportdoc.Unavailable {
		t.Fatalf("logins %+v, tokens %+v", r.Logins, r.Tokens)
	}
	w.accountsErr = ""
	w.Advance(time.Hour)
	if r := w.last("ship"); r.Logins.State != reportdoc.OK || len(r.Tokens.Rows) != 7*24 {
		t.Fatalf("read again: %s, %d rows of tokens", r.Logins.State, len(r.Tokens.Rows))
	}
}

func TestALiveReportComesWithEachReadingAndHasTheHourUnderWay(t *testing.T) {
	t.Parallel()
	w := newWorld(t) // nine o'clock
	w.live = true
	w.choose("ship", true, time.Hour)
	if r := w.last("ship"); *r.Every != "live" {
		t.Fatalf("the first: %+v", r.Every)
	}
	w.Advance(25 * time.Minute)
	n := len(w.given["ship"])
	w.read()
	r := w.last("ship")
	if len(w.given["ship"]) != n+1 || r.Until != at(w.Clock.Now()) {
		t.Fatalf("%d after a reading, until %s", len(w.given["ship"])-n, r.Until)
	}
	if k := r.Tokens.Rows; len(k) == 0 || k[len(k)-1].Hour != at(w.Clock.Now().Truncate(time.Hour)) {
		t.Fatalf("the hour under way is not in it: %+v", k)
	}
	// It comes again while it runs, and once more when it is over and whole.
	hour := at(w.Clock.Now().Truncate(time.Hour))
	seen := 0
	for range 6 {
		w.Advance(10 * time.Minute)
		w.read()
		for _, k := range w.last("ship").Tokens.Rows {
			if k.Hour == hour {
				seen++
			}
		}
	}
	if seen != 5 { // 9:35, 9:45, 9:55, 10:05 and, whole, 10:15; at 10:25 no more
		t.Fatalf("the hour came %d times more", seen)
	}
	// Without a reading one still comes, an hour after the last.
	n = len(w.given["ship"])
	w.Advance(59 * time.Minute)
	if len(w.given["ship"]) != n {
		t.Fatal("one came with no reading")
	}
	w.Advance(time.Minute)
	if len(w.given["ship"]) != n+1 {
		t.Fatalf("%d an hour after the last", len(w.given["ship"])-n)
	}
}

func TestAReadingTriesALiveReportThatWasNotTakenAndLeavesOneAtAnIntervalAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("slow", true, time.Hour)
	w.live = true
	w.choose("ship", true, time.Hour)
	w.ends = away
	w.Advance(10 * time.Minute)
	w.read()
	w.Advance(30 * time.Minute) // the waits have grown to an hour
	n, slow := len(w.given["ship"]), len(w.given["slow"])
	w.ends = func(string) extform.Outcome { return extform.Outcome{End: extform.Done} }
	w.read()
	if len(w.given["ship"]) != n+1 || len(w.given["slow"]) != slow || w.state("ship") != "ok " {
		t.Fatalf("ship %d more, slow %d more, %s", len(w.given["ship"])-n, len(w.given["slow"])-slow, w.state("ship"))
	}
}

func TestReadingsAskedForOneAfterAnotherBringALiveReportEveryFiveMinutesAtMost(t *testing.T) {
	t.Parallel()
	for name, away := range map[string]bool{"taken": false, "away": true} {
		w := newWorld(t)
		w.live = true
		w.choose("ship", true, time.Hour)
		w.Advance(20 * time.Minute)
		if away {
			w.ends = func(string) extform.Outcome { return extform.Outcome{End: extform.Later, Reason: "no route"} }
		}
		n := len(w.given["ship"])
		for range 40 { // twenty minutes
			w.read()
			w.Advance(30 * time.Second)
		}
		// Of one that is not taken the usual waits of 1 and 5 minutes come first.
		if got := len(w.given["ship"]) - n; got < 4 || got > 6 {
			t.Errorf("%s: %d in twenty minutes", name, got)
		}
	}
}

func TestATryThatFailedWhileTheClockRanAheadIsRepeatedOnceItIsRight(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, time.Hour)
	w.Advance(10 * time.Minute)
	w.ends = away
	w.Clock.Sleep(20 * day)
	w.Advance(2 * time.Minute)
	w.Clock.SetBack(20 * day)
	n := len(w.given["ship"])
	w.Advance(2 * time.Hour)
	if len(w.given["ship"]) == n {
		t.Fatalf("no try in two hours after the clock was put right; state %s", w.state("ship"))
	}
}
