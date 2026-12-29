package plan_test

import (
	"testing"
	"time"

	"nestbox/internal/core/turns"
	. "nestbox/internal/inbox/plan"
)

// The turn in which a message was given decides, not the newest: the prompt of the next
// one can be heard before the end of the first.
func TestAMessageGoesByTheEndOfItsOwnTurn(t *testing.T) {
	own := func(end turns.End) turns.List {
		return turns.List{{Began: clock("10:59"), Ended: clock("11:05"), End: end}}
	}
	next := Turn{Began: clock("11:05")}
	for _, c := range []struct {
		what, wants string
		turn        Turn
		before      turns.List
	}{
		{"it was interrupted and the next runs", "broken_off git/3 m", next, own(turns.Interrupted)},
		{"it ended as usual and the next was interrupted", "settled git/3 m", Turn{Began: clock("11:05"), Ended: clock("11:06"), End: turns.Interrupted}, own(turns.Usual)},
		{"its process ended and the next runs", "broken_off git/3 m", next, own(turns.Cut)},
		{"nobody knows how it ended", "settled git/3 m", next, nil},
		{"interrupted while the hook gave the text", "broken_off git/3 m", Turn{Began: clock("10:59"), Ended: clock("11:00").Add(-time.Second), End: turns.Interrupted}, nil},
	} {
		in := world(table{"way": "automatic"})
		m := msg("m", "git/3", clock("10:59"))
		m.Read = true
		in.Messages, in.Rows = []Message{m}, []Row{deliveryRow("m", "git/3", Given, clock("11:00"))}
		at(&in, "git/3").Turn, at(&in, "git/3").Before = c.turn, c.before
		want(t, c.what, changes(New(in).Plan()), c.wants)
	}
}

// A transcript that shows a turn's end does not say how it was; the hook can still come.
func TestAnEndByTheTranscriptWaitsForItsHook(t *testing.T) {
	in := world(table{"way": "automatic"})
	m := msg("m", "git/3", noon)
	m.Read = true
	in.Messages, in.Rows = []Message{m}, []Row{deliveryRow("m", "git/3", Given, noon)}
	at(&in, "git/3").Turn = Turn{Began: noon, Ended: noon.Add(10 * time.Second), End: turns.Recorded}
	in.Now = noon.Add(39 * time.Second)
	p := New(in).Plan()
	want(t, "within the wait", changes(p), "")
	if !p.Look.Equal(noon.Add(40 * time.Second)) {
		t.Errorf("looks again at %s", p.Look)
	}
	in.Now = noon.Add(40 * time.Second)
	want(t, "after it", changes(New(in).Plan()), "settled git/3 m")
}

func TestABoxGoesByTheEndOfItsOwnTurn(t *testing.T) {
	in := asking(1)
	in.Rows = question(Shown, clock("11:30"), "git/3", "m1")
	at(&in, "git/3").Turn = Turn{Began: clock("11:40")}
	at(&in, "git/3").Before = turns.List{{Began: clock("11:29"), Ended: clock("11:40"), End: turns.Interrupted}}
	want(t, "closed, and the next turn runs", changes(New(in).Plan()), "put_off git/3 m1")
	at(&in, "git/3").Before[0].End = turns.Failed
	want(t, "failed, and the next turn runs", changes(New(in).Plan()), "lost git/3 m1")
}

func TestALimitOfASessionsOwnHoldsItAlone(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("d", "docs/1", noon), msg("g", "git/3", noon)}
	at(&in, "git/3").Limit = Limit{Met: true, Since: clock("11:59"), Reset: clock("13:00")}
	want(t, "the lines", lines(New(in).Plan()), "delivery docs/1: d")
	decided(t, in, "g", "scheduled 13:00 (usage_limit)")
	in.Limit = Limit{Met: true, Since: clock("11:59"), Reset: clock("15:00")}
	decided(t, in, "g", "scheduled 15:00 (usage_limit)")
	decided(t, in, "d", "scheduled 15:00 (usage_limit)")
	at(&in, "git/3").Limit.Reset = clock("17:00")
	decided(t, in, "g", "scheduled 17:00 (usage_limit)")
}

func TestALineThatIsLostSaysWhetherItsSessionRan(t *testing.T) {
	for _, c := range []struct {
		what string
		set  func(*Session)
		ran  bool
	}{
		{"it ran", func(*Session) {}, true},
		{"its service started again", func(s *Session) { s.ServiceStarted = noon.Add(time.Second) }, false},
		{"it stopped", func(s *Session) { s.Open, s.Stopped = false, noon.Add(time.Second) }, false},
		{"it is archived", func(s *Session) { s.Open, s.Archived = false, true }, false},
	} {
		in := world(table{"way": "automatic"})
		in.Messages, in.Rows = []Message{msg("m", "git/3", noon)}, []Row{deliveryRow("m", "git/3", Sent, noon)}
		c.set(at(&in, "git/3"))
		in.Now = noon.Add(time.Minute)
		p := New(in).Plan()
		want(t, c.what, changes(p), "not_taken git/3 m")
		if len(p.Changes) == 1 && p.Changes[0].Ran != c.ran {
			t.Errorf("%s: ran %v", c.what, p.Changes[0].Ran)
		}
	}
}

func TestAVersionWithoutAReadableRecordIsWrittenNoLine(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("m", "git/3", noon)}
	at(&in, "git/3").NoRecord = true
	want(t, "the lines", lines(New(in).Plan()), "")
	decided(t, in, "m", "next_turn (no_record)")
}

// Whether a line still waits in its session Claude Code's own record says: it can be at
// work without a turn that a hook told of, and a turn's end can be lost.
func TestALineIsJudgedByTheRecordOfItsSession(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages, in.Rows = []Message{msg("m", "git/3", noon)}, []Row{deliveryRow("m", "git/3", Sent, noon)}
	in.Now = noon.Add(time.Hour)
	for _, c := range []struct {
		what, wants string
		status      Status
		turn        Turn
		records     Records
		reads       bool
	}{
		{"at work without a turn", "", StatusBusy, Turn{}, RecordsRead, false},
		{"at a permission question", "", StatusWait, Turn{}, RecordsRead, false},
		{"idle in a turn whose end was lost", "not_taken git/3 m", StatusIdle, Turn{Began: clock("11:00")}, RecordsRead, false},
		{"nobody looked", "", "", Turn{}, RecordsUnread, true},
		{"nobody can look", "not_taken git/3 m", "", Turn{}, RecordsUnreadable, false},
	} {
		in.Records = c.records
		at(&in, "git/3").Status, at(&in, "git/3").Turn = c.status, c.turn
		p := New(in).Plan()
		want(t, c.what, changes(p)+lines(p), c.wants)
		if p.NeedRecords != c.reads {
			t.Errorf("%s: asks for the records %v", c.what, p.NeedRecords)
		}
	}
}
