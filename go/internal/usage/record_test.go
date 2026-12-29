package usage_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/store"
	"nestbox/internal/usage"
)

func TestARecordedReadComesEveryIntervalAndAFailureKeepsItsReason(t *testing.T) {
	w, h := newWorld(t)
	w.record(h, "10m")
	if w.count() != 1 {
		t.Fatalf("recording on reads at once: %d", w.count())
	}
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonTimeout})
	h.Advance(10 * time.Minute)
	w.SetUsage(good(50))
	h.Advance(10 * time.Minute)
	if w.count() != 3 {
		t.Fatalf("one read per interval: %d", w.count())
	}
	rec := history(t, h, usage.HistoryArgs{})
	if len(rec.Records) != 3 || !rec.Recording.On || rec.Recording.Interval != "10m" || rec.Recording.Retention != "2160h" ||
		rec.Recording.SessionReadsPerHour != "off" {
		t.Fatalf("%+v", rec)
	}
	newest, middle := rec.Records[0], rec.Records[1]
	if newest.Trigger != "record" || newest.State != "ok" || *newest.Quotas[0].Percent != 50 {
		t.Fatalf("newest first: %+v", newest)
	}
	if middle.State != "unavailable" || *middle.Reason != "timeout" || len(middle.Quotas) != 0 {
		t.Fatalf("a failure is recorded with its reason: %+v", middle)
	}
	if newest.Login == nil || *newest.Login != "01234567" {
		t.Fatalf("login %v", newest.Login)
	}
}

func TestADirectReadThatReadsIsRecordedAsDirectAndAReusedOneAddsNothing(t *testing.T) {
	w, h := newWorld(t)
	w.record(h, "10m")
	h.Advance(3 * time.Minute)
	query(t, h)
	query(t, h) // reused
	rec := history(t, h, usage.HistoryArgs{})
	if len(rec.Records) != 2 || rec.Records[0].Trigger != "direct" || rec.Records[1].Trigger != "record" {
		t.Fatalf("%+v", rec.Records)
	}
	// The interval is counted from the last recorded read, not from the direct one.
	h.Advance(7 * time.Minute)
	if got := history(t, h, usage.HistoryArgs{}); len(got.Records) != 3 {
		t.Fatalf("%d records", len(got.Records))
	}
}

func TestTurningRecordingOffAddsNothingKeepsOldRecordsAndLeavesDirectQueries(t *testing.T) {
	w, h := newWorld(t)
	w.record(h, "10m")
	h.Advance(10 * time.Minute)
	w.settings(h, "[usage]\nrecord = false\n")
	h.Advance(2 * time.Hour)
	if w.count() != 2 {
		t.Fatalf("reads %d: none while recording is off", w.count())
	}
	query(t, h)
	rec := history(t, h, usage.HistoryArgs{})
	if len(rec.Records) != 2 || rec.Recording.On || w.count() != 3 {
		t.Fatalf("old records stay, a direct query still reads and is not recorded: %+v reads %d", rec, w.count())
	}
}

func TestARecordingIntervalBelowTheFloorIsRefused(t *testing.T) {
	w, h := newWorld(t)
	path := h.Layout.HostSettings()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	must(t, os.WriteFile(path, []byte("schema = 2\n[usage]\ninterval = \"4m\"\n"), 0o600))
	if _, err := w.c.SettingsFiles().Reload(); err == nil || !strings.Contains(err.Error(), "usage.interval") {
		t.Fatalf("a recording interval under five minutes is refused: %v", err)
	}
}

func TestRecordingKeepsItsScheduleAcrossAWardenRestart(t *testing.T) {
	w, h := newWorld(t)
	w.record(h, "10m")
	h.Advance(4 * time.Minute)
	h.Restart()
	if w.count() != 1 {
		t.Fatalf("a restart four minutes after a read does not read again: %d", w.count())
	}
	h.Advance(5 * time.Minute)
	if w.count() != 1 {
		t.Fatalf("not yet due: %d", w.count())
	}
	h.Advance(time.Minute)
	if w.count() != 2 {
		t.Fatalf("due ten minutes after the last record: %d", w.count())
	}
	if got := history(t, h, usage.HistoryArgs{}); len(got.Records) != 2 {
		t.Fatalf("records survive the restart: %d", len(got.Records))
	}
}

func TestARecordedReadThatCannotStartIsRecordedWithItsReason(t *testing.T) {
	w, h := newWorld(t)
	w.c.Publish(facts.SetLogin(false))
	w.record(h, "10m")
	rec := history(t, h, usage.HistoryArgs{})
	if w.count() != 0 || len(rec.Records) != 1 || *rec.Records[0].Reason != "login_invalid" || rec.Records[0].Trigger != "record" {
		t.Fatalf("reads %d, records %+v", w.count(), rec.Records)
	}
}

func TestARecordingReadThatComesDuringADirectReadFollowsIt(t *testing.T) {
	w, h := newWorld(t)
	w.record(h, "10m")
	h.Advance(9*time.Minute + 59*time.Second)
	// A direct query and the interval's read fall at the same moment.
	req, _ := newRequest(t, usage.OpUsage)
	h.W.Request(coretestTerminal(), req, func(apiResponse) {})
	h.Advance(time.Second)
	rec := history(t, h, usage.HistoryArgs{})
	kinds := map[string]int{}
	for _, r := range rec.Records {
		kinds[r.Trigger]++
	}
	if kinds["record"] != 2 || kinds["direct"] != 1 {
		t.Fatalf("%v", kinds)
	}
}

func TestStatusGivesTheRecordingStateAndTheLastRecordTime(t *testing.T) {
	w, h := newWorld(t)
	got := statusField(t, w)
	if got["on"] != false || got["interval"] != "10m" || got["last_record_at"] != nil {
		t.Fatalf("%v", got)
	}
	w.record(h, "15m")
	h.Advance(time.Minute)
	got = statusField(t, w)
	if got["on"] != true || got["interval"] != "15m" || got["last_record_at"] == nil {
		t.Fatalf("%v", got)
	}
	h.Restart()
	if got := statusField(t, w); got["last_record_at"] == nil {
		t.Fatalf("the last record time is read back after a restart: %v", got)
	}
}

func TestUsageIsNeverReadToRefreshTheStatusOrWithRecordingOff(t *testing.T) {
	w, h := newWorld(t)
	h.Advance(3 * time.Hour)
	_ = w.c.Status()
	h.Advance(time.Hour)
	if w.count() != 0 {
		t.Fatalf("reads %d: usage is read only for a direct query and while recording", w.count())
	}
}

func TestTheMarkedLimitsOfReadingUsageAreDeclared(t *testing.T) {
	w, _ := newWorld(t)
	have := map[string]bool{}
	for _, l := range w.c.Limits() {
		have[l.Name] = true
	}
	for _, name := range []string{"usage_experimental", "usage_figures_old", "usage_read_starts_claude", "usage_whole_account", "usage_gaps_while_down"} {
		if !have[name] {
			t.Fatalf("limit %s is not declared: %v", name, have)
		}
	}
}

func TestTheSweepDeletesReadsOlderThanTheRetentionAndKeepsTheRest(t *testing.T) {
	w, h := newWorld(t)
	w.settings(h, "[usage]\nrecord = true\ninterval = \"10m\"\nretention = \"1h\"\n")
	h.Advance(3 * time.Hour)
	before := len(history(t, h, usage.HistoryArgs{}).Records)
	if before < 18 {
		t.Fatalf("%d records before the sweep", before)
	}
	w.c.Notify(core.NotifySweep, core.Sweep{At: h.Clock.Now()})
	h.Settle()
	got := history(t, h, usage.HistoryArgs{}).Records
	if len(got) == 0 || len(got) > 7 {
		t.Fatalf("%d records after the sweep, want the last hour's", len(got))
	}
	// The quotas of the deleted reads went with them.
	var n int
	err := w.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM usage_quotas`).Scan(&n)
	})
	if err != nil || n != len(got) {
		t.Fatalf("%d quotas for %d reads (%v)", n, len(got), err)
	}
}

func TestTheSweepKeepsEveryReadWhileTheRetentionIsOff(t *testing.T) {
	w, h := newWorld(t)
	w.settings(h, "[usage]\nrecord = true\ninterval = \"10m\"\nretention = \"off\"\n")
	h.Advance(3 * time.Hour)
	before := len(history(t, h, usage.HistoryArgs{}).Records)
	w.c.Notify(core.NotifySweep, core.Sweep{At: h.Clock.Now()})
	h.Settle()
	if after := len(history(t, h, usage.HistoryArgs{}).Records); after != before {
		t.Fatalf("%d records before, %d after", before, after)
	}
}

// While the backend cannot be reached Claude Code is not started: the timed
// record and a read on request say so with their own reason, and a read
// starts again once the backend answers.
func TestNoReadStartsWhileTheBackendCannotBeReached(t *testing.T) {
	w, h := newWorld(t)
	w.c.Publish(facts.SetNetwork(false))
	w.record(h, "10m")
	rec := history(t, h, usage.HistoryArgs{})
	if w.count() != 0 || len(rec.Records) != 1 || *rec.Records[0].Reason != "unreachable" {
		t.Fatalf("reads %d, records %+v", w.count(), rec.Records)
	}
	if l := query(t, h).Logins[0]; l.Reason == nil || *l.Reason != "unreachable" || w.count() != 0 {
		t.Fatalf("a read on request %+v, reads %d", l, w.count())
	}
	w.c.Publish(facts.SetNetwork(true))
	h.Advance(10 * time.Minute)
	if w.count() != 1 {
		t.Fatalf("no read once the backend answers: %d", w.count())
	}
}

func TestRecordingIsOnByDefaultAndWaitsForTheLaunchSpec(t *testing.T) {
	w, h := newWorldWith(t, "")
	rec := history(t, h, usage.HistoryArgs{})
	if !rec.Recording.On || w.count() != 1 || len(rec.Records) != 1 || rec.Records[0].State != "ok" {
		t.Fatalf("recording is on by default and its first read waits for the spec: reads %d, %+v", w.count(), rec)
	}
	h.Advance(10 * time.Minute)
	if w.count() != 2 {
		t.Fatalf("reads %d", w.count())
	}
}

func TestAHostThatSetRecordingOffKeepsItOff(t *testing.T) {
	w, h := newWorldWith(t, "[usage]\nrecord = false\n")
	h.Advance(time.Hour)
	if rec := history(t, h, usage.HistoryArgs{}); rec.Recording.On || w.count() != 0 || len(rec.Records) != 0 {
		t.Fatalf("reads %d, %+v", w.count(), rec)
	}
}

// A host whose usage cannot be read keeps one record of why, not one every
// interval; a change of the reason, or a good read, is recorded again.
func TestARepeatedRecordedFailureIsRecordedOnceUntilTheOutcomeChanges(t *testing.T) {
	w, h := newWorld(t)
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonNotAvailable})
	w.record(h, "10m")
	h.Advance(time.Hour)
	reasons := func() []string {
		var out []string
		for _, r := range history(t, h, usage.HistoryArgs{}).Records {
			if r.Reason == nil {
				out = append(out, r.State)
			} else {
				out = append(out, *r.Reason)
			}
		}
		return out
	}
	if got := reasons(); w.count() != 7 || len(got) != 1 || got[0] != "not_available" {
		t.Fatalf("reads %d, records %v", w.count(), got)
	}
	h.Restart()
	h.Advance(10 * time.Minute)
	if got := reasons(); len(got) != 1 {
		t.Fatalf("a restart remembers the recorded failure: %v", got)
	}
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonTimeout})
	h.Advance(20 * time.Minute)
	w.SetUsage(good(30))
	h.Advance(10 * time.Minute)
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonNotAvailable})
	h.Advance(20 * time.Minute)
	if got := strings.Join(reasons(), ","); got != "not_available,ok,timeout,not_available" {
		t.Fatalf("records newest first: %s", got)
	}
}

func TestARepeatedRecordedFailureIsLoggedOnce(t *testing.T) {
	w, h := newWorld(t)
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonTimeout})
	w.record(h, "10m")
	h.Advance(time.Hour)
	if n := len(h.Logs.Find("", "usage.read", "timeout", "")); n != 1 {
		t.Fatalf("%d log lines for seven failed reads of the same reason", n)
	}
}

// Once the sweep has deleted the recorded failure, the same failure is
// recorded again, so the history keeps why reading fails.
func TestARepeatedFailureIsRecordedAgainOnceTheSweepDeletedIt(t *testing.T) {
	w, h := newWorld(t)
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonNotAvailable})
	w.settings(h, "[usage]\nrecord = true\ninterval = \"10m\"\nretention = \"1h\"\n")
	h.Advance(2 * time.Hour)
	if n := len(history(t, h, usage.HistoryArgs{}).Records); n != 1 {
		t.Fatalf("%d records before the sweep", n)
	}
	w.c.Notify(core.NotifySweep, core.Sweep{At: h.Clock.Now()})
	h.Settle()
	if n := len(history(t, h, usage.HistoryArgs{}).Records); n != 0 {
		t.Fatalf("%d records after the sweep", n)
	}
	h.Advance(10 * time.Minute)
	got := history(t, h, usage.HistoryArgs{}).Records
	if len(got) != 1 || got[0].Reason == nil || *got[0].Reason != "not_available" {
		t.Fatalf("the failure recorded again: %+v", got)
	}
}

func TestAHostThatSleepsIsReadByTheCalendar(t *testing.T) {
	// A laptop awake eight hours a day, read once a day.
	_, h := newWorldOn(t, "[usage]\ninterval = \"24h\"\n", coretest.Options{HostClock: true})
	for range 12 {
		h.Advance(8 * time.Hour)
		h.Clock.Sleep(16 * time.Hour)
	}
	h.Advance(time.Minute)
	if r := history(t, h, usage.HistoryArgs{Limit: 50}); len(r.Records) != 13 {
		t.Fatalf("%d readings in twelve days, want the first and one a day", len(r.Records))
	}
}

func TestAClockSetBackHoldsUpNoReading(t *testing.T) {
	_, h := newWorldOn(t, "[usage]\ninterval = \"10m\"\n", coretest.Options{HostClock: true})
	h.Advance(5 * time.Minute)
	h.Clock.SetBack(8 * time.Hour)
	h.Advance(time.Hour)
	if r := history(t, h, usage.HistoryArgs{Limit: 50}); len(r.Records) != 7 {
		t.Fatalf("%d readings, want the first and six in the hour after the clock was set back", len(r.Records))
	}
}

// A read tells whether the version gives the usage in the form known, and nothing
// where the answer does not say.
func TestAReadShowsWhetherTheVersionGivesTheUsage(t *testing.T) {
	t.Parallel()
	for has, want := range map[claudetext.Has][]core.CapabilitySeen{
		claudetext.HasUntold: nil,
		claudetext.HasIt:     {{Version: "2.1.360", Capability: "usage_request", There: true}},
		claudetext.HasNot:    {{Version: "2.1.360", Capability: "usage_request"}},
	} {
		w, h := newWorldOf(t, "2.1.360", "[usage]\nrecord = false\n", coretest.Options{})
		var seen []core.CapabilitySeen
		w.c.On(core.OnNotify(core.NotifyCapabilitySeen, core.Report, func(data any) { seen = append(seen, data.(core.CapabilitySeen)) }))
		res := good(42)
		res.Has = has
		w.claude.FakeClaude.SetUsage(res)
		h.Call(coretest.Terminal(), false, usage.OpUsage, nil)
		h.Settle()
		if !slices.Equal(seen, want) {
			t.Errorf("%d: told %+v, want %+v", has, seen, want)
		}
	}
}
