package usage_test

import (
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/events"
	"nestbox/internal/usage"
)

func spend(w *world) {
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonSpentUsage, Source: "2.1.330"})
}

func openSpent(h interface{ EventsOf(string) []events.Event }) []events.Event {
	var open []events.Event
	for _, e := range h.EventsOf("usage_read_spent") {
		if e.State == events.Open {
			open = append(open, e)
		}
	}
	return open
}

func TestAReadThatSpentUsageFailsOpensAnEventAndStopsReading(t *testing.T) {
	w, h := newWorld(t)
	spend(w)
	l := query(t, h).Logins[0]
	if l.State != "unavailable" || *l.Reason != "spent_usage" || w.count() != 1 {
		t.Fatalf("%+v", l)
	}
	open := openSpent(h)
	if len(open) != 1 || !open[0].NeedsUser() || open[0].Fields["claude_exe"] != testExe {
		t.Fatalf("events %+v", open)
	}
	w.SetUsage(good(10))
	h.Advance(time.Minute)
	l = query(t, h).Logins[0]
	if *l.Reason != "spent_usage" || w.count() != 1 {
		t.Fatalf("no further read starts: %+v reads %d", l, w.count())
	}
	if len(openSpent(h)) != 1 {
		t.Fatalf("the event stays one: %+v", openSpent(h))
	}
}

func TestReadingResumesWhenTheEventIsAcknowledged(t *testing.T) {
	w, h := newWorld(t)
	spend(w)
	query(t, h)
	must(t, h.W.Events().Ack(t.Context(), openSpent(h)[0].ID, "terminal"))
	w.SetUsage(good(10))
	h.Advance(time.Minute)
	if l := query(t, h).Logins[0]; l.State != "ok" || w.count() != 2 {
		t.Fatalf("%+v reads %d", l, w.count())
	}
	// Spending again opens a new event: the acknowledged one does not hold it.
	spend(w)
	h.Advance(time.Minute)
	query(t, h)
	if len(openSpent(h)) != 1 || len(h.EventsOf("usage_read_spent")) != 2 {
		t.Fatalf("events %+v", h.EventsOf("usage_read_spent"))
	}
}

func TestReadingResumesWithANewClaudeCodeAndTheEventCloses(t *testing.T) {
	w, h := newWorld(t)
	spend(w)
	query(t, h)
	w.SetUsage(good(10))
	w.useExe("/opt/claude/2.1.331/claude")
	h.Settle()
	if len(openSpent(h)) != 0 {
		t.Fatalf("the event closes with the new version: %+v", h.EventsOf("usage_read_spent"))
	}
	h.Advance(time.Minute)
	if l := query(t, h).Logins[0]; l.State != "ok" || w.count() != 2 {
		t.Fatalf("%+v reads %d", l, w.count())
	}
}

func TestTheStopAfterASpentReadSurvivesAWardenRestart(t *testing.T) {
	w, h := newWorld(t)
	spend(w)
	query(t, h)
	h.Restart()
	w.SetUsage(good(10))
	h.Advance(time.Minute)
	if l := query(t, h).Logins[0]; *l.Reason != "spent_usage" || w.count() != 1 {
		t.Fatalf("a restarted warden stays stopped: %+v reads %d", l, w.count())
	}
	must(t, h.W.Events().Ack(t.Context(), openSpent(h)[0].ID, "terminal"))
	if l := query(t, h).Logins[0]; l.State != "ok" {
		t.Fatalf("%+v", l)
	}
}

func TestARecordedReadDuringTheStopIsRecordedWithItsReasonAndReadsNothing(t *testing.T) {
	w, h := newWorld(t)
	spend(w)
	w.record(h, "10m")
	h.Advance(30 * time.Minute)
	// The stop repeats the reason of the read that spent usage: one record.
	rec := history(t, h, usage.HistoryArgs{})
	if w.count() != 1 || len(rec.Records) != 1 || *rec.Records[0].Reason != "spent_usage" {
		t.Fatalf("reads %d records %+v", w.count(), rec.Records)
	}
}
