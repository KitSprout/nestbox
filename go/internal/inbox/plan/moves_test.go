package plan_test

import (
	"testing"
	"time"

	"nestbox/internal/core/turns"
	"nestbox/internal/coretest/claudeways"
	"nestbox/internal/inbox/items"
	. "nestbox/internal/inbox/plan"
	"nestbox/internal/schedule"
)

// What a row says stays true while the session and its folder move on.

func deliveryRow(id, session string, stage Stage, at time.Time) Row {
	return Row{Message: id, Session: session, Kind: KindDelivery, Stage: stage, At: at}
}

// The list that gave a message of no folder its session decides for it while
// the line is on its way, whatever the list of the session's folder says.
func TestALineOnItsWayKeepsTheListThatDecided(t *testing.T) {
	for _, own := range []table{{"way": "manual"}, {"way": "ask_first"}} {
		in := world(table{"way": "automatic", "session": "git/3"})
		in.Lists["git"] = listOf("git", own)
		in.Messages = []Message{msg("m", "", noon)}
		in.Rows = []Row{deliveryRow("m", "git/3", Sent, noon)}
		want(t, "the hook of the line", ids(New(in).ForLine("git/3")), "m")
	}
}

func TestANewSessionIsOpenedOnceForAMessage(t *testing.T) {
	in := world(table{"way": "automatic", "session": "git/new"})
	set(&in, noon)
	in.Messages = []Message{msg("a", "", clock("11:00")), msg("b", "", clock("11:01"))}
	line := func(id string) Row { r := deliveryRow(id, "git/4", Sent, noon); r.New = true; return r }
	in.Rows = []Row{line("a"), line("b")}
	s := session("git/4")
	s.Opened = true
	in.Sessions = append(in.Sessions, s)
	in.Now = noon.Add(60 * time.Second) // half of it for its hook to come
	p := New(in).Plan()
	want(t, "it is known and gets no line", changes(p)+openings(p), "open_failed git/4 a; open_failed git/4 b")

	// a went into its first turn, b did not fit.
	at(&in, "git/4").Turn, at(&in, "git/4").Status = Turn{Began: noon.Add(time.Second)}, StatusBusy
	for _, first := range []Stage{Given, "settled"} {
		in.Rows = []Row{deliveryRow("a", "git/4", Given, noon.Add(2*time.Second)), line("b")}
		in.Messages[0].Read = true
		if first == "settled" {
			in.Rows = in.Rows[1:]
			in.Now = noon.Add(31 * time.Second) // until then the hook of the first turn can still ask for its text
		}
		p := New(in).Plan()
		want(t, string(first)+": the rest follows there", changes(p)+openings(p)+lines(p), "delivery git/4: b")
	}
	// The same with the session kept at the message.
	in.Rows, in.Messages[1].Session, in.Messages[1].Opened = nil, "git/4", true
	p = New(in).Plan()
	want(t, "kept at the message", openings(p)+lines(p), "delivery git/4: b")
}

func TestAnAnsweredMessageIsNotUnreadAgain(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("m", "git/3", noon)}
	in.Messages[0].Read = true
	in.Rows = []Row{deliveryRow("m", "git/3", Handed, noon)}
	in.Now = noon.Add(time.Minute)
	want(t, "read", changes(New(in).Plan()), "settled git/3 m")
	in.Messages[0].Read, in.Messages[0].Answered = false, true
	want(t, "answered", changes(New(in).Plan()), "settled git/3 m")
}

func TestALineWaitsForWhateverTurnRuns(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("m", "git/3", noon)}
	in.Rows = []Row{deliveryRow("m", "git/3", Sent, noon)}
	at(&in, "git/3").Turn, at(&in, "git/3").Status = Turn{Began: clock("12:10")}, StatusBusy
	in.Now = clock("12:20")
	want(t, "a turn began after the line", changes(New(in).Plan())+lines(New(in).Plan()), "")

	s := at(&in, "git/3")
	s.Open, s.Stopped = false, clock("12:19").Add(50*time.Second)
	want(t, "it stopped just now", changes(New(in).Plan()), "")
	in.Now = clock("12:21")
	want(t, "it stopped in the turn", changes(New(in).Plan()), "not_taken git/3 m")
	s.Archived = true
	in.Now = clock("12:20")
	want(t, "it is archived", changes(New(in).Plan()), "not_taken git/3 m")
	in.Default = listOf("", table{"way": "automatic", "session": "git/1"})
	in.Messages = []Message{msg("m", "", noon)}
	want(t, "and another session named", lines(New(in).Plan()), "delivery git/1: m")
}

func TestAStartOfTheServiceEndsThePassingOver(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("m", "git/3", noon)}
	in.Rows = []Row{deliveryRow("m", "git/3", Sent, noon)}
	at(&in, "git/3").ServiceStarted = noon.Add(10 * time.Second)
	at(&in, "git/3").Turn = Turn{Began: clock("11:00")}
	in.Now = noon.Add(20 * time.Second)
	p := New(in).Plan()
	want(t, "the line is lost with the old service and written anew", changes(p)+"; "+lines(p), "not_taken git/3 m; delivery git/3: m")
	if !p.Changes[0].At.Equal(noon) {
		t.Errorf("kept as %s", p.Changes[0].At)
	}
}

// The end of a later turn says nothing of the message's or the question's.
func TestTheEndOfALaterTurnIsNotTheFirstOnes(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("m", "git/3", noon)}
	in.Messages[0].Read = true
	in.Rows = []Row{deliveryRow("m", "git/3", Given, clock("11:00"))}
	at(&in, "git/3").Turn = Turn{Began: clock("11:10"), Ended: clock("11:12"), End: turns.Interrupted}
	want(t, "the message", changes(New(in).Plan()), "settled git/3 m")

	in = asking(1)
	at(&in, "git/3").Turn = Turn{Began: clock("11:40"), Ended: clock("11:50"), End: turns.Usual}
	at(&in, "git/3").Status = StatusBusy
	for _, stage := range []Stage{Handed, Shown} {
		in.Rows = question(stage, clock("11:30"), "git/3", "m1")
		want(t, "the question", changes(New(in).Plan()), "lost git/3 m1")
	}
}

func TestADisabledFolderStartsNoTurn(t *testing.T) {
	in := world(table{"kind": "reply", "way": "automatic"}, table{"way": "ask_first"})
	in.Folders["git"] = Folder{Disabled: true}
	reply := msg("reply", "git/3", noon)
	reply.Reply = true
	in.Messages = []Message{reply, msg("m", "git/3", noon)}
	want(t, "the lines", lines(New(in).Plan()), "")
	decided(t, in, "reply", "when_open")
	want(t, "the user's turn", ids(New(in).ForTurn("git/3")), "reply m")
}

func TestASenderIsToldWhatTheListWillShow(t *testing.T) {
	in := asking(1)
	in.Messages[0].Unclaimed = Unclaimed{PutOff, "git/3", noon}
	want(t, "while something put off waits", step(New(in).Next(msg("n", "git/3", noon))), "!put_off")
	ext := msg("x", "", noon)
	ext.Extension = "ci"
	want(t, "to an extension", step(New(in).Next(ext)), "queued")
	in = world(table{"way": "automatic"})
	if New(in).Next(msg("m", "git/3", noon)).Unsure {
		t.Error("unsure with the records")
	}
	in.Records = RecordsUnread
	if !New(in).Next(msg("m", "git/3", noon)).Unsure {
		t.Error("sure without the records")
	}
}

func TestWhatIsUnclaimedAnewIsToldAnew(t *testing.T) {
	in := unclaimed(1)
	in.Messages[0].Unclaimed = Unclaimed{BrokenOff, "git/3", clock("11:00")}
	in.Notices.Inbox = Notice{Turn: true, Automatic: true, ShowIn: "entry/1", Repeat: Repeat{Once: true}}
	for told, wants := range map[string]string{"09:01": "m1 first notice entry/1: m1", "11:01": ""} {
		in.Notices.Told = []Told{{What: "m1", Way: items.Automatic, At: clock(told)}, {What: "m1", Way: items.NextTurn, Session: "git/1", At: clock(told)}}
		got := shows(in, "git/1")
		if l := lines(New(in).Plan()); l != "" {
			got += " " + l
		}
		want(t, "told at "+told, got, wants)
	}
}

// What one version of Claude Code does not take holds for the sessions that run
// it alone.
func TestAVersionCountsForItsOwnSessions(t *testing.T) {
	in := world(table{"way": "automatic"})
	at(&in, "docs/1").Can = claudeways.Can(func(c *claudeways.Session) { c.Version, c.Line = "2.1.0", lacks(noon.Add(-time.Hour)) })
	in.Messages = []Message{msg("d", "docs/1", noon), msg("g", "git/3", noon)}
	want(t, "the lines", lines(New(in).Plan()), "delivery git/3: g")
	decided(t, in, "d", "next_turn (version)")
}

func TestALineOnItsWayForWhatExpiredHoldsTheNextBack(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("m", "git/3", clock("11:00")), msg("n", "git/3", noon.Add(6*time.Second))}
	in.Messages[0].Expires = noon.Add(5 * time.Second)
	in.Rows = []Row{deliveryRow("m", "git/3", Sent, noon)}
	in.Now = noon.Add(7 * time.Second)
	p := New(in)
	want(t, "no second line", lines(p.Plan()), "")
	want(t, "the hook of the first", ids(p.ForLine("git/3")), "n")
}

func TestOneLineIntoANewSession(t *testing.T) {
	in := world(table{"way": "automatic", "content": "one_line", "session": "git/new"})
	in.Messages = []Message{msg("m", "", noon)}
	in.Rows = []Row{{Message: "m", Session: "git/4", Kind: KindDelivery, Stage: Sent, At: noon, New: true}}
	s := session("git/4")
	s.Opened, s.Turn = true, Turn{Began: noon}
	in.Sessions = append(in.Sessions, s)
	want(t, "its first turn", ids(New(in).ForLine("git/4")), "m(line)")
}

// Everything that waits for a time has the planner look again then.
func TestWhenToLookAgain(t *testing.T) {
	for _, c := range []struct {
		what string
		set  func(*Input, *Session)
		want time.Time
	}{
		{"until a session opens by itself", func(_ *Input, s *Session) {
			s.Open, s.Awaited, s.AwaitedUntil = false, true, clock("12:03")
		}, clock("12:03")},
		{"until the usage limit is reset", func(in *Input, _ *Session) { in.Limit = Limit{Met: true, Reset: clock("13:00")} }, clock("13:00")},
		{"at a usage limit without an end", func(in *Input, _ *Session) { in.Limit = Limit{Met: true, Since: clock("11:30")} }, clock("12:30")},
		{"until a version is tried", func(_ *Input, s *Session) {
			s.Can = claudeways.Can(func(c *claudeways.Session) { c.Line = lacks(clock("13:30").AddDate(0, 0, -1)) })
		}, clock("13:30")},
		{"until a session is no longer passed over", func(_ *Input, s *Session) { s.LineLost = clock("13:40").AddDate(0, 0, -1) }, clock("13:40")},
		{"while a session is at a prompt", func(_ *Input, s *Session) { s.Status = StatusWait }, clock("12:01")},
		{"while a line is on its way", func(in *Input, _ *Session) { in.Rows = []Row{deliveryRow("m", "git/3", Sent, noon)} }, noon.Add(30 * time.Second)},
		{"while a line waits for a turn", func(in *Input, s *Session) {
			in.Rows, s.Turn = []Row{deliveryRow("m", "git/3", Sent, noon)}, Turn{Began: clock("11:50")}
			s.Status = StatusBusy
		}, clock("12:01")},
		{"while a report is waited for", func(in *Input, _ *Session) { in.Rows = []Row{deliveryRow("m", "git/3", Handed, noon)} }, noon.Add(30 * time.Second)},
		{"while a stopped session can be resumed", func(in *Input, s *Session) {
			in.Rows, in.Messages[0].Read = []Row{deliveryRow("m", "git/3", Given, clock("11:00"))}, true
			s.Open, s.Stopped, s.Turn = false, clock("11:05"), Turn{Began: clock("10:59")}
		}, clock("15:05")},
		{"while a box stands", func(in *Input, s *Session) {
			in.Rows, s.Status = question(Shown, clock("11:30"), "git/3", "m"), StatusWait
		}, clock("12:01")},
		{"while a box may come back", func(in *Input, s *Session) {
			in.Rows, s.Signalled = question(Shown, clock("11:30"), "git/3", "m"), noon.Add(-20*time.Second)
		}, noon.Add(40 * time.Second)},
		{"while a box can be resumed", func(in *Input, s *Session) {
			in.Rows, s.Open, s.Stopped = question(Shown, clock("11:30"), "git/3", "m"), false, clock("11:35")
		}, clock("15:35")},
		{"until the message is no longer valid", func(in *Input, s *Session) {
			in.Messages[0].Expires, s.Open = clock("14:00"), false
		}, clock("14:00")},
		{"until a new session shows itself", func(in *Input, _ *Session) {
			in.Messages[0].Session = ""
			r := deliveryRow("m", "git/9", Sent, noon)
			r.New = true
			in.Rows = []Row{r}
		}, noon.Add(30 * time.Second)},
		{"until a notice's time", func(in *Input, s *Session) {
			s.Open = false
			in.Notices.Events = Notice{Scheduled: true, ShowIn: "entry/1", Timing: schedule.Schedule{Every: time.Hour, CatchUp: true}, Done: noon}
		}, clock("13:00")},
	} {
		in := world(table{"way": "automatic"})
		in.Messages = []Message{msg("m", "git/3", clock("11:00"))}
		c.set(&in, at(&in, "git/3"))
		if p := New(in).Plan(); !p.Look.Equal(c.want) {
			t.Errorf("%s: looks again at %s, want %s (%+v)", c.what, p.Look.Format("15:04:05"), c.want.Format("15:04:05"), p.Changes)
		}
	}
}

// Between the first prompt of a new session and the text that its hook asks for next no
// second line goes there; and a session that shows itself late has its time for the prompt
// from then on, or from when a new warden has read what was told meanwhile.
func TestTheFirstMomentsOfANewSession(t *testing.T) {
	in := world(table{"way": "automatic", "session": "git/new"})
	set(&in, clock("10:00"))
	in.Messages = []Message{msg("m", "", clock("11:00"))}
	r := deliveryRow("m", "git/4", Sent, noon)
	r.New = true
	in.Rows = []Row{r}
	s := session("git/4")
	s.Opened, s.Signalled = true, noon.Add(20*time.Second)
	in.Sessions = append(in.Sessions, s)

	in.Now = noon.Add(79 * time.Second)
	want(t, "it has shown itself", changes(New(in).Plan()), "")
	in.Now = noon.Add(80 * time.Second)
	want(t, "and gets no line", changes(New(in).Plan()), "open_failed git/4 m")
	in.Heard = noon.Add(time.Minute)
	want(t, "before all is heard", changes(New(in).Plan()), "")
	at(&in, "git/4").Archived, at(&in, "git/4").Open = true, false
	want(t, "archived all the same", changes(New(in).Plan()), "open_failed git/4 m")
	at(&in, "git/4").Archived, at(&in, "git/4").Open, in.Heard = false, true, time.Time{}

	// Given at the time, its line has as long as any other.
	in.Rows[0].Next = noon.Add(60 * time.Second)
	want(t, "its line was given", changes(New(in).Plan())+lines(New(in).Plan()), "")
	in.Now = noon.Add(90 * time.Second)
	want(t, "and was not taken", changes(New(in).Plan()), "open_failed git/4 m")
	in.Rows[0].Next, in.Now = time.Time{}, noon.Add(54*time.Second)

	at(&in, "git/4").Turn, at(&in, "git/4").Status = Turn{Began: noon.Add(25 * time.Second)}, StatusBusy
	p := New(in)
	want(t, "its prompt came", changes(p.Plan())+lines(p.Plan()), "")
	want(t, "its hook asks", ids(p.ForLine("git/4")), "m")
	in.Now = noon.Add(55 * time.Second)
	want(t, "its hook never asked", lines(New(in).Plan()), "delivery git/4: m")
}

// An item that was set after no session could be opened brings the message in anew. Where the
// clock was set back since, that is so from the time at which it was set, and the plan looks
// again then.
func TestAnItemSetInWhatIsNowTheFutureBringsAMessageInOnceThatHasCome(t *testing.T) {
	in := world(table{"way": "automatic", "session": "git/new"})
	set(&in, noon.Add(2*time.Hour))
	m := msg("m", "", clock("10:00"))
	m.Unclaimed = Unclaimed{OpenFailed, "", clock("11:00")}
	in.Messages = []Message{m}
	p := New(in).Plan()
	if want(t, "before", openings(p), ""); !p.Look.Equal(noon.Add(2 * time.Hour)) {
		t.Errorf("looks again at %s", p.Look)
	}
	in.Now = noon.Add(2 * time.Hour)
	want(t, "then", openings(New(in).Plan()), "git: m")
}
