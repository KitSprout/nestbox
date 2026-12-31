package plan_test

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nestbox/internal/core/turns"
	"nestbox/internal/coretest/claudeways"
	. "nestbox/internal/inbox/plan"
)

func question(stage Stage, at time.Time, session string, messages ...string) []Row {
	var out []Row
	for _, m := range messages {
		out = append(out, Row{Message: m, Session: session, Kind: KindQuestion, Stage: stage, At: at})
	}
	return out
}

// asking is a world in which git/3 asks first and the messages m1 to mn wait.
func asking(n int) Input {
	in := world(table{"way": "ask_first", "session": "git/3"})
	for i := range n {
		in.Messages = append(in.Messages, msg(fmt.Sprint("m", i+1), "", clock("11:00").Add(time.Duration(i)*time.Minute)))
	}
	return in
}

func TestAQuestionIsAskedOnceAndItsAnswerBringsInAllThatWaits(t *testing.T) {
	in := asking(1)
	want(t, "idle", lines(New(in).Plan()), "question git/3: m1")

	// Its line is written: the user's turn, should it come first, has them.
	in.Rows = question(Sent, noon.Add(-10*time.Second), "git/3", "m1")
	p := New(in)
	want(t, "sent", lines(p.Plan())+changes(p.Plan()), "")
	want(t, "the user speaks first", ids(p.ForTurn("git/3")), "m1")

	// The line was taken, and then the box is seen.
	in.Rows = question(Handed, noon.Add(-5*time.Second), "git/3", "m1")
	want(t, "taken", lines(New(in).Plan())+ids(New(in).ForTurn("git/3")), "")
	decided(t, in, "m1", "ask")
	in.Rows = question(Shown, noon.Add(-time.Second), "git/3", "m1")
	at(&in, "git/3").Status, at(&in, "git/3").Turn = StatusBusy, Turn{Began: noon.Add(-6 * time.Second)}
	in.Messages = append(in.Messages, msg("m2", "", noon), msg("m3", "git/3", noon.Add(time.Second)))
	p = New(in)
	want(t, "the box stands", lines(p.Plan())+changes(p.Plan()), "")
	decided(t, in, "m1", "your_answer")
	decided(t, in, "m2", "your_answer")
	want(t, "the answer", ids(p.ForAnswer("git/3")), "m1 m2 m3")
}

func TestTheQuestionNamesAllThatItsAnswerWouldBringIn(t *testing.T) {
	in := world(table{"label": "ask", "way": "ask_first"}, table{"label": "later", "way": "scheduled", "timing": table{"at": "18:00"}}, table{"way": "next_turn"})
	ask, later := msg("ask", "git/3", clock("11:00")), msg("later", "git/3", clock("11:00"))
	ask.Labels, later.Labels = []string{"ask"}, []string{"later"}
	in.Messages = []Message{ask, later, msg("turn", "git/3", clock("10:00"))}
	want(t, "the question", lines(New(in).Plan()), "question git/3: turn ask")
	in.Messages = in.Messages[1:]
	want(t, "nothing to ask about", lines(New(in).Plan()), "")
}

// Put off by Later, by words, or by a closed box: nothing of it comes in by
// itself, nothing is asked while one of them waits, and what comes meanwhile is
// put off with them.
func TestWhatIsPutOffStaysSo(t *testing.T) {
	base := func() Input {
		in := asking(2)
		in.Rows = question(Shown, clock("11:30"), "git/3", "m1", "m2")
		at(&in, "git/3").Turn = Turn{Began: clock("11:29")}
		return in
	}
	for what, set := range map[string]func(*Session){
		"closed": func(s *Session) { s.Turn.Ended, s.Turn.End = clock("11:40"), turns.Interrupted },
		"words":  func(s *Session) { s.Spoke = clock("11:40") },
	} {
		in := base()
		set(at(&in, "git/3"))
		p := New(in)
		want(t, what, changes(p.Plan()), "put_off git/3 m1 m2")
		want(t, what+", the step", step(p.Plan().Decisions["m1"]), "!put_off")
		want(t, what+", the turn", ids(p.ForTurn("git/3"))+lines(p.Plan()), "")
	}
	in := asking(2)
	for i := range in.Messages {
		in.Messages[i].Unclaimed = Unclaimed{PutOff, "git/3", clock("11:40")}
	}
	in.Messages = append(in.Messages, msg("m3", "", noon))
	p := New(in)
	want(t, "a new one", changes(p.Plan()), "put_off git/3 m3")
	want(t, "no question, no turn", lines(p.Plan())+ids(p.ForTurn("git/3"))+ids(p.ForAnswer("git/3")), "")
	// Once none of them waits any more the next is asked about.
	in.Messages = in.Messages[2:]
	want(t, "the next", lines(New(in).Plan()), "question git/3: m3")
	// Put off in one session says nothing of another.
	in.Messages = append(in.Messages, msg("other", "git/1", noon))
	in.Messages[1].Unclaimed = Unclaimed{PutOff, "git/1", noon}
	want(t, "another session's", lines(New(in).Plan()), "question git/3: m3")
}

func TestAQuestionThatIsLostIsAskedAgainAfterAWhile(t *testing.T) {
	shown := func() Input {
		in := asking(1)
		in.Rows = question(Shown, clock("11:30"), "git/3", "m1")
		s := at(&in, "git/3")
		s.Turn, s.Signalled = Turn{Began: clock("11:29")}, clock("11:30")
		return in
	}
	in := shown()
	at(&in, "git/3").Status = StatusWait
	want(t, "it stands", lines(New(in).Plan())+changes(New(in).Plan()), "")
	in.Now = clock("23:30")
	want(t, "for as long as it takes", lines(New(in).Plan())+changes(New(in).Plan()), "")

	in = shown() // the record says idle
	want(t, "lost", changes(New(in).Plan())+lines(New(in).Plan()), "lost git/3 m1")
	if c := New(in).Plan().Changes[0]; !c.At.Equal(clock("11:31")) {
		t.Errorf("lost at %s", c.At)
	}
	in.Rows = question(Lost, clock("11:31"), "git/3", "m1")
	if look := New(in).Plan().Look; !look.Equal(clock("12:31")) {
		t.Errorf("looks again at %s", look)
	}
	want(t, "the user's turn meanwhile", ids(New(in).ForTurn("git/3")), "m1")
	at(&in, "git/3").Turn = Turn{Began: clock("11:50")}
	want(t, "a later turn says nothing of it", changes(New(in).Plan()), "")
	at(&in, "git/3").Turn = Turn{Began: clock("11:50"), Ended: clock("11:55"), End: turns.Usual}
	in.Now = clock("12:30")
	want(t, "not yet", changes(New(in).Plan())+lines(New(in).Plan()), "")
	in.Now = clock("12:31")
	want(t, "an hour after it was lost", lines(New(in).Plan()), "question git/3: m1")

	in = shown()
	in.Now = clock("13:00")
	at(&in, "git/3").Signalled = clock("12:59").Add(30 * time.Second)
	want(t, "just resumed", changes(New(in).Plan())+lines(New(in).Plan()), "")

	in = shown() // the service is stopped with the box open
	s := at(&in, "git/3")
	s.Open, s.Status, s.Stopped = false, "", clock("11:45")
	in.Now = clock("15:44")
	want(t, "its session can be resumed", step(New(in).Plan().Decisions["m1"])+changes(New(in).Plan()), "your_answer")
	in.Now = clock("15:45")
	want(t, "no more", step(New(in).Plan().Decisions["m1"])+" "+changes(New(in).Plan()), "ask lost git/3 m1")

	in = shown()
	in.Rows = question(Handed, clock("11:30"), "git/3", "m1")
	at(&in, "git/3").Turn = Turn{Began: clock("11:29"), Ended: clock("11:31"), End: turns.Failed}
	want(t, "its turn failed", lines(New(in).Plan())+changes(New(in).Plan()), "lost git/3 m1")
	at(&in, "git/3").Turn.End = turns.Usual
	p := New(in)
	want(t, "a turn without a box", changes(p.Plan())+lines(p.Plan()), "no_box git/3 m1")
	want(t, "the next turn", step(p.Plan().Decisions["m1"])+" "+ids(p.ForTurn("git/3")), "next_turn (line_lost) m1")
}

func TestAQuestionIsOverWhenNothingItNamedWaits(t *testing.T) {
	in := asking(1)
	in.Rows = question(Shown, clock("11:30"), "git/3", "m1")
	in.Messages[0].Read = true
	in.Messages = append(in.Messages, msg("m2", "", noon))
	p := New(in).Plan()
	want(t, "over, and the next is asked", changes(p)+"; "+lines(p), "over git/3 m1; question git/3: m2")
	in.Rows = question(Shown, clock("11:30"), "git/3", "gone")
	want(t, "deleted", changes(New(in).Plan()), "over git/3 gone")
}

func TestALineThatIsNotTaken(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("m", "git/3", clock("11:00"))}
	in.Rows = []Row{{Message: "m", Session: "git/3", Kind: KindDelivery, Stage: Sent, At: noon}}
	in.Now = noon.Add(29 * time.Second)
	p := New(in)
	want(t, "a hook can still come", lines(p.Plan())+changes(p.Plan()), "")
	want(t, "and has its message", ids(p.ForLine("git/3")), "m")
	in.Now = noon.Add(30 * time.Second)
	p = New(in)
	want(t, "none came", changes(p.Plan())+lines(p.Plan()), "not_taken git/3 m")
	want(t, "the step", step(p.Plan().Decisions["m"]), "next_turn (line_lost)")
	want(t, "the user's turn", ids(p.ForTurn("git/3")), "m")

	// Into a session at work it is counted from the end of the turn that ran.
	at(&in, "git/3").Turn, at(&in, "git/3").Status = Turn{Began: clock("11:50")}, StatusBusy
	in.Now = noon.Add(2 * time.Hour)
	want(t, "the turn runs on", changes(New(in).Plan()), "")
	at(&in, "git/3").Turn.Ended, at(&in, "git/3").Status = in.Now, StatusIdle
	want(t, "it ended now", changes(New(in).Plan()), "")
	in.Now = in.Now.Add(30 * time.Second)
	want(t, "and no turn began", changes(New(in).Plan()), "not_taken git/3 m")
}

func TestAnotherLineWaitsForTheOneOnItsWay(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("m", "git/3", clock("11:00")), msg("n", "git/3", clock("11:30"))}
	for stage, wants := range map[Stage]string{Sent: "", Handed: "", Given: "delivery git/3: n"} {
		in.Rows = []Row{{Message: "m", Session: "git/3", Kind: KindDelivery, Stage: stage, At: noon}}
		at(&in, "git/3").Status, at(&in, "git/3").Turn = StatusBusy, Turn{Began: noon}
		if stage == Sent {
			at(&in, "git/3").Turn = Turn{}
		}
		in.Messages[0].Read = stage == Given
		p := New(in)
		want(t, string(stage), lines(p.Plan()), wants)
		if stage != Sent {
			want(t, string(stage)+", the turn", ids(p.ForTurn("git/3")), "n")
		}
	}
}

func TestAVersionThatTakesNoLineIsTriedWithOneMessageADay(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("d", "docs/1", clock("10:00")), msg("g", "git/3", clock("11:00"))}
	for i := range in.Sessions {
		in.Sessions[i].Can = claudeways.Can(func(c *claudeways.Session) { c.Line = lacks(clock("12:01").AddDate(0, 0, -1)) })
	}
	want(t, "before", lines(New(in).Plan()), "")
	in.Now = clock("12:01")
	want(t, "a day after", lines(New(in).Plan()), "delivery docs/1: d")
	decided(t, in, "d", "next_turn (version)")
}

// What becomes of a message by the end of the turn in which it was given.
func TestHowTheTurnOfAMessageEnds(t *testing.T) {
	given := clock("11:00")
	for _, c := range []struct {
		what, wants string
		set         func(*Input, *Session)
	}{
		{"it runs", "", func(*Input, *Session) {}},
		{"it ended as usual", "settled git/3 m", func(_ *Input, s *Session) { s.Turn.Ended, s.Turn.End = clock("11:05"), turns.Usual }},
		{"and the session is archived then", "settled git/3 m", func(_ *Input, s *Session) {
			s.Turn.Ended, s.Turn.End, s.Open, s.Archived = clock("11:05"), turns.Usual, false, true
		}},
		{"it was interrupted", "broken_off git/3 m", func(_ *Input, s *Session) { s.Turn.Ended, s.Turn.End = clock("11:05"), turns.Interrupted }},
		{"it failed", "broken_off git/3 m", func(_ *Input, s *Session) { s.Turn.Ended, s.Turn.End = clock("11:05"), turns.Failed }},
		{"it ended by the time alone", "broken_off git/3 m", func(_ *Input, s *Session) { s.Turn.Ended, s.Turn.End = clock("11:05"), turns.Silent }},
		{"it was interrupted after an answer", "settled git/3 m", func(in *Input, s *Session) {
			s.Turn.Ended, s.Turn.End, in.Messages[0].Answered = clock("11:05"), turns.Interrupted, true
		}},
		{"its session is archived", "broken_off git/3 m", func(_ *Input, s *Session) { s.Open, s.Archived = false, true }},
		{"its session stopped", "", func(_ *Input, s *Session) { s.Open, s.Stopped = false, clock("11:05") }},
		{"for longer than it is resumed", "broken_off git/3 m", func(in *Input, s *Session) { s.Open, s.Stopped, in.Now = false, clock("11:05"), clock("15:05") }},
		{"one that nestbox opened stopped", "broken_off git/3 m", func(_ *Input, s *Session) { s.Open, s.Opened, s.Stopped = false, true, clock("11:05") }},
		{"an earlier turn ended", "", func(_ *Input, s *Session) {
			s.Turn = Turn{Began: clock("10:00"), Ended: clock("10:30"), End: turns.Interrupted}
		}},
	} {
		in := world(table{"way": "automatic"})
		m := msg("m", "git/3", clock("10:59"))
		m.Read = true
		in.Messages = []Message{m}
		in.Rows = []Row{{Message: "m", Session: "git/3", Kind: KindDelivery, Stage: Given, At: given}}
		s := at(&in, "git/3")
		s.Status, s.Turn = StatusBusy, Turn{Began: given.Add(-time.Second)}
		c.set(&in, s)
		p := New(in)
		want(t, c.what, changes(p.Plan())+lines(p.Plan()), c.wants)
		if d, waits := p.Plan().Decisions["m"]; waits != strings.HasPrefix(c.wants, "broken") || waits && (step(d) != "!broken_off" || d.Session != "git/3") {
			t.Errorf("%s: %+v", c.what, d)
		}
	}
}

// One that was answered or marked stands for the user alone until its turn has ended, and is
// never brought back.
func TestAMessageThatIsKeptStandsToTheEndOfItsTurn(t *testing.T) {
	given := clock("11:00")
	for what, c := range map[string]struct {
		wants string
		set   func(*Session)
	}{
		"it runs":                 {"", func(*Session) {}},
		"it ended":                {"settled git/3 m", func(s *Session) { s.Turn.Ended, s.Turn.End = clock("11:05"), turns.Usual }},
		"it was broken off":       {"settled git/3 m", func(s *Session) { s.Turn.Ended, s.Turn.End = clock("11:05"), turns.Interrupted }},
		"another turn has begun":  {"settled git/3 m", func(s *Session) { s.Turn = Turn{Began: clock("11:30")} }},
		"its session is archived": {"settled git/3 m", func(s *Session) { s.Open, s.Archived = false, true }},
	} {
		in := world(table{"way": "automatic"})
		m := msg("m", "git/3", clock("10:59"))
		m.Read, m.Answered = true, true
		in.Messages = []Message{m, msg("n", "git/3", clock("11:01"))}
		in.Rows = []Row{{Message: "m", Session: "git/3", Kind: KindDelivery, Stage: Kept, At: given}}
		s := at(&in, "git/3")
		s.Status, s.Turn = StatusBusy, Turn{Began: given.Add(-time.Second)}
		c.set(s)
		want(t, what, changes(New(in).Plan()), c.wants)
		if s.Open {
			want(t, what+", the next message", ids(New(in).ForTurn("git/3")), "n")
		}
	}
}

// That a session of another account ended by the time alone says nothing of its turn while
// that account is not in use.
func TestAMessageStaysWithASessionOfAnotherAccount(t *testing.T) {
	in := world(table{"way": "automatic"})
	m := msg("m", "git/3", clock("06:00"))
	m.Read = true
	in.Messages = []Message{m}
	in.Rows = []Row{{Message: "m", Session: "git/3", Kind: KindDelivery, Stage: Given, At: clock("06:01")}}
	s := at(&in, "git/3")
	s.Account, s.Open, s.Stopped, s.Ended = "B", false, clock("06:02"), true
	want(t, "its account is not in use", changes(New(in).Plan()), "")
	in.Account = "B"
	want(t, "it is again", changes(New(in).Plan()), "broken_off git/3 m")
}

func TestATextThatIsNotReportedMayHaveBeenReceived(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("m", "git/3", noon)}
	in.Rows = []Row{{Message: "m", Session: "git/3", Kind: KindDelivery, Stage: Handed, At: noon}}
	in.Now = noon.Add(30 * time.Second)
	p := New(in)
	want(t, "no report", changes(p.Plan())+lines(p.Plan())+ids(p.ForTurn("git/3")), "maybe_received git/3 m")
	want(t, "the step", step(p.Plan().Decisions["m"]), "!maybe_received")
}

func TestNewSessionsOpenAsFarAsTheirNumberGoes(t *testing.T) {
	in := world(table{"way": "automatic", "session": "git/new"})
	set(&in, clock("10:00"))
	for i := range 5 {
		in.Messages = append(in.Messages, msg(fmt.Sprint("m", i+1), "", clock("11:00").Add(time.Duration(i)*time.Second)))
	}
	want(t, "at first", openings(New(in).Plan()), "git: m1; git: m2; git: m3")
	decided(t, in, "m5", "new_session")

	// The three are opened: their line is the first prompt.
	for i, m := range []string{"m1", "m2", "m3"} {
		in.Rows = append(in.Rows, Row{Message: m, Session: fmt.Sprint("git/", i+4), Kind: KindDelivery, Stage: Sent, At: noon, New: true})
	}
	want(t, "while they open", openings(New(in).Plan())+changes(New(in).Plan()), "")
	decided(t, in, "m1", "new_session")
	for i := range in.Rows {
		in.Rows[i].Stage, in.Messages[i].Read = Given, true
		s := session(in.Rows[i].Session)
		s.Opened, s.Status, s.Turn = true, StatusWait, Turn{Began: noon}
		in.Sessions = append(in.Sessions, s)
	}
	if d := decided(t, in, "m4", "new_session"); !slices.Equal(d.Next.Behind, []string{"git/4", "git/5", "git/6"}) {
		t.Errorf("waits behind %v", d.Next.Behind)
	}
	at(&in, "git/4").Status = StatusBusy
	if d := decided(t, in, "m4", "new_session"); d.Next.Behind != nil {
		t.Errorf("waits behind %v", d.Next.Behind)
	}
	at(&in, "git/5").Turn = Turn{Began: noon, Ended: noon, End: turns.Usual}
	want(t, "one is done", openings(New(in).Plan()), "git: m4")

	// A reply for one goes to it while it runs, and is unclaimed once it ended.
	reply := msg("reply", "git/5", noon)
	reply.Reply, reply.Opened = true, true
	in.Messages = append(in.Messages, reply)
	at(&in, "git/5").Status = StatusIdle
	want(t, "a reply", lines(New(in).Plan()), "delivery git/5: reply")
	at(&in, "git/5").Open = false
	decided(t, in, "reply", "!session_gone")
}

func TestANewSessionThatDoesNotOpen(t *testing.T) {
	in := world(table{"way": "automatic", "session": "git/new"})
	set(&in, clock("10:00"))
	in.Messages = []Message{msg("m1", "", clock("11:00")), msg("m2", "", clock("11:01"))}
	in.Rows = []Row{{Message: "m1", Session: "git/4", Kind: KindDelivery, Stage: Sent, At: noon, New: true}}
	in.Now = noon.Add(30 * time.Second)
	p := New(in).Plan()
	want(t, "no sign of it", changes(p)+"; "+openings(p), "open_failed git/4 m1; git: m2")
	in.Rows, in.Messages[0].Unclaimed = nil, Unclaimed{OpenFailed, "", in.Now}
	decided(t, in, "m1", "!open_failed")
	set(&in, in.Now.Add(time.Minute))
	in.Now = in.Now.Add(2 * time.Minute)
	want(t, "the item set anew", openings(New(in).Plan()), "git: m1 m2")
	in.Default = listOf("", table{"way": "automatic", "session": "git/3"})
	want(t, "an open session named", lines(New(in).Plan()), "delivery git/3: m1 m2")
}

func TestWhereANewSessionOpens(t *testing.T) {
	in := world(table{"way": "automatic", "session": "new"})
	in.Messages = []Message{msg("docs", "docs", noon), msg("nobody", "", noon)}
	want(t, "in the message's folder", openings(New(in).Plan()), "docs: docs")
	decided(t, in, "nobody", "!needs_session")
	in.Folders["docs"] = Folder{Disabled: true}
	want(t, "a disabled folder", openings(New(in).Plan()), "")
	decided(t, in, "docs", "new_session")
	in.Folders["docs"] = Folder{OtherAccount: true}
	decided(t, in, "docs", "needs_restart")
	delete(in.Folders, "docs")
	decided(t, in, "docs", "!needs_session")

	in = world(table{"way": "scheduled", "timing": table{"at": "18:00"}, "session": "git/new"})
	in.Messages = []Message{msg("a", "", noon), msg("b", "", clock("13:00")), msg("c", "docs/1", noon)}
	in.Now = clock("14:00")
	decided(t, in, "a", "scheduled 18:00")
	in.Now = clock("18:00")
	want(t, "all that gathered", openings(New(in).Plan()), "git: a b")
	in.Limit = Limit{Met: true, Since: clock("17:00"), Reset: clock("19:00")}
	want(t, "at the limit", openings(New(in).Plan()), "")
	decided(t, in, "a", "scheduled 19:00 (usage_limit)")
}

func TestItemsGoToTheirExtensionsInOrder(t *testing.T) {
	in := world()
	in.Handing = Handing{With: map[Item]Way{{"busy", "b1"}: ByProgram}, Parallel: 3}
	add := func(id, ext string, minute int) {
		m := msg(id, "", clock("11:00").Add(time.Duration(minute)*time.Minute))
		m.Extension = ext
		in.Messages = append(in.Messages, m)
	}
	add("c2", "ci", 2)
	add("c1", "ci", 1)
	add("b1", "busy", 1)
	add("b2", "busy", 2)
	add("r1", "retry", 1)
	add("r2", "retry", 2)
	add("x1", "x", 3)
	add("y1", "y", 4)
	in.Messages[1].Account = "B" // handed over whatever the account, and not listed
	in.Rows = []Row{{Message: "r1", Session: "extension:retry", Kind: KindItem, Next: clock("12:05")}}
	p := New(in).Plan()
	want(t, "handed over", strings.Join(p.Hand, " "), "c1 x1")
	for id, wants := range map[string]string{"c2": "queued", "b1": "queued", "b2": "queued", "r1": "retry 12:05", "r2": "queued", "y1": "queued"} {
		want(t, id, step(p.Decisions[id]), wants)
	}
	if _, shown := p.Decisions["c1"]; shown || !p.Look.Equal(clock("12:05")) {
		t.Errorf("shown %v, looks again at %s", shown, p.Look)
	}
	in.Now = clock("12:05")
	in.Handing.Parallel = 9
	want(t, "its time has come", strings.Join(New(in).Plan().Hand, " "), "c1 r1 x1 y1")
}

// A host lives through random days: lines taken or not, texts reported or not,
// turns ended in every way, boxes answered, sessions archived. The test stores
// what the plan says and nothing else, as after a restart of the warden each
// time. No message comes into two sessions, none twice into one, none again
// after it was put off, broken off or not confirmed; no session has two lines
// on their way.
func TestNoMessageComesInTwiceWhateverHappens(t *testing.T) {
	t.Parallel()
	var given, asked atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		const groups = 8
		for g := range groups {
			t.Run(fmt.Sprint(g), func(t *testing.T) {
				t.Parallel()
				for seed := g; seed < 200; seed += groups {
					comesInOnce(t, seed, &given, &asked)
				}
			})
		}
	})
	t.Logf("%d messages came in, %d questions were shown", given.Load(), asked.Load())
	if given.Load() < 1000 || asked.Load() < 80 {
		t.Errorf("only %d messages came in and %d questions were shown", given.Load(), asked.Load())
	}
}

func comesInOnce(t *testing.T, seed int, given, asked *atomic.Int64) {
	h := newHost(t, rand.New(rand.NewSource(int64(seed))))
	for range 120 {
		h.step()
		if t.Failed() {
			t.Fatalf("seed %d: %s", seed, strings.Join(h.log, "\n  "))
		}
	}
	given.Add(int64(h.given))
	asked.Add(int64(h.asked))
}

type host struct {
	t     *testing.T
	r     *rand.Rand
	in    Input
	n     int
	in2   map[string]string // the session that was given a message
	shut  map[string]bool   // messages that nothing may send by itself any more
	log   []string
	given int
	asked int
}

func newHost(t *testing.T, r *rand.Rand) *host {
	in := world(table{"label": "a", "way": "automatic", "session": "git/3"}, table{"label": "q", "way": "ask_first", "session": "git/3"},
		table{"label": "s", "way": "scheduled", "timing": table{"every": "15m"}, "session": "docs/1"},
		table{"label": "l", "way": "automatic", "content": "one_line"}, table{"label": "t", "way": "next_turn"}, table{"way": "automatic"})
	return &host{t: t, r: r, in: in, in2: map[string]string{}, shut: map[string]bool{}}
}

func (h *host) note(format string, a ...any) {
	h.log = append(h.log, h.in.Now.Format("15:04:05 ")+fmt.Sprintf(format, a...))
}

func (h *host) message(id string) *Message {
	return &h.in.Messages[slices.IndexFunc(h.in.Messages, func(m Message) bool { return m.ID == id })]
}

func (h *host) drop(k Kind, session string, messages ...string) {
	h.in.Rows = slices.DeleteFunc(h.in.Rows, func(r Row) bool { return r.Kind == k && r.Session == session && slices.Contains(messages, r.Message) })
}

// store does what a plan says.
func (h *host) store() {
	p := New(h.in).Plan()
	for _, c := range p.Changes {
		h.note("%s %s %v", c.Outcome, c.Session, c.Messages)
		if c.Outcome == WasLost {
			for i := range h.in.Rows {
				if r := &h.in.Rows[i]; r.Kind == KindQuestion && r.Session == c.Session {
					r.Stage, r.At = Lost, c.At
				}
			}
			continue
		}
		h.drop(c.Kind, c.Session, c.Messages...)
		s := at(&h.in, c.Session)
		for _, id := range c.Messages {
			m := h.message(id)
			switch c.Outcome {
			case WasBrokenOff:
				m.Read, m.Unclaimed = false, Unclaimed{BrokenOff, c.Session, c.At}
				h.shut[id] = true
			case WasUnreported:
				m.Unclaimed = Unclaimed{MaybeReceived, c.Session, c.At}
				h.shut[id] = true
			case WasPutOff:
				m.Unclaimed = Unclaimed{PutOff, c.Session, c.At}
				h.shut[id] = true
			}
		}
		switch c.Outcome {
		case NotTaken:
			s.LineLost = c.At
		case NoBox:
			s.BoxLost = c.At
		}
	}
	for _, l := range p.Lines {
		h.note("%s to %s: %v", l.Kind, l.Session, l.What)
		if slices.ContainsFunc(h.in.Rows, func(r Row) bool {
			return r.Session == l.Session && (r.Stage == Sent || r.Stage == Handed)
		}) {
			h.t.Errorf("a second line on its way to %s", l.Session)
		}
		h.drop(l.Kind, l.Session, l.What...)
		for _, id := range l.What {
			if h.shut[id] || h.in2[id] != "" {
				h.t.Errorf("a line for %s", id)
			}
			h.in.Rows = append(h.in.Rows, Row{Message: id, Session: l.Session, Kind: l.Kind, Stage: Sent, At: h.in.Now})
		}
	}
	if left := New(h.in).Plan(); len(left.Changes) > 0 || len(left.Lines) > 0 {
		h.t.Errorf("stored, and the plan says more: %+v %+v", left.Changes, left.Lines)
	}
}

// give hands the text to the session's turn.
func (h *host) give(session string, list []Bring) {
	for _, b := range list {
		m := h.message(b.Message)
		// Of a message that had its one line the whole can still come.
		if h.shut[b.Message] || h.in2[b.Message] != "" || b.OneLine && m.LineGiven {
			h.t.Errorf("%s comes into %s; it was in %q", b.Message, session, h.in2[b.Message])
		}
		if !b.OneLine {
			h.in2[b.Message] = session
		}
		h.given++
		h.note("%s is given to %s", b.Message, session)
		h.drop(KindDelivery, session, b.Message)
		row := Row{Message: b.Message, Session: session, Kind: KindDelivery, Stage: Handed, At: h.in.Now, OneLine: b.OneLine}
		if h.r.Intn(8) > 0 { // the hook reports it
			row.Stage = Given
			m.Read = !b.OneLine
			m.LineGiven = b.OneLine
		}
		h.in.Rows = append(h.in.Rows, row)
	}
}

func (h *host) step() {
	pause, event := h.r.Intn(5), h.r.Intn(9)
	s := &h.in.Sessions[h.r.Intn(len(h.in.Sessions))]
	// Mostly what was begun goes on before anything else happens.
	if i := slices.IndexFunc(h.in.Rows, func(r Row) bool { return r.Stage == Sent || r.Kind == KindQuestion && r.Stage != Lost }); i >= 0 && h.r.Intn(3) > 0 {
		s, pause, event = at(&h.in, h.in.Rows[i].Session), 0, 3
		if h.in.Rows[i].Stage != Sent {
			event = 5
		}
	}
	h.in.Now = h.in.Now.Add([]time.Duration{time.Second, 10 * time.Second, 40 * time.Second, 5 * time.Minute, time.Hour}[pause])
	running := !s.Turn.Began.IsZero() && s.Turn.Ended.IsZero()
	stage := func(k Kind) Stage {
		for _, r := range h.in.Rows {
			if r.Kind == k && r.Session == s.Address {
				return r.Stage
			}
		}
		return ""
	}
	begin := func() { s.Turn, s.Status, s.Signalled = Turn{Began: h.in.Now}, StatusBusy, h.in.Now }
	switch event {
	case 0, 1:
		h.n++
		m := msg(fmt.Sprint("m", h.n), []string{"", "git", "git/1", "git/3", "docs/1"}[h.r.Intn(5)], h.in.Now)
		m.Labels = []string{[]string{"a", "q", "q", "s", "l", "t", ""}[h.r.Intn(7)]}
		h.in.Messages = append(h.in.Messages, m)
		h.note("%s arrives for %q, %s", m.ID, m.Folder+" "+m.Session, m.Labels)
	case 2: // the user speaks
		if s.Open && !running {
			p := New(h.in)
			begin()
			s.Spoke = h.in.Now
			h.note("the user speaks in %s", s.Address)
			h.give(s.Address, p.ForTurn(s.Address))
		}
	case 3, 4: // the hook of the line
		if k := KindDelivery; s.Open && stage(k) == Sent {
			p := New(h.in)
			list := p.ForLine(s.Address)
			if !running {
				begin()
			}
			h.give(s.Address, list)
		} else if k := KindQuestion; s.Open && !running && stage(k) == Sent {
			p := New(h.in)
			begin()
			named := p.ForAnswer(s.Address)
			h.in.Rows = slices.DeleteFunc(h.in.Rows, func(r Row) bool { return r.Kind == k && r.Session == s.Address })
			h.in.Rows = append(h.in.Rows, question(Handed, h.in.Now, s.Address, strings.Fields(ids2(named))...)...)
		}
	case 5: // the box shows, or is answered
		switch st := stage(KindQuestion); {
		case st == Handed && running:
			for i := range h.in.Rows {
				if r := &h.in.Rows[i]; r.Kind == KindQuestion && r.Session == s.Address {
					r.Stage, r.At = Shown, h.in.Now
				}
			}
			s.Status = StatusWait
			h.asked++
			h.note("a box in %s", s.Address)
		case st == Shown && running && s.Open:
			list := New(h.in).ForAnswer(s.Address)
			h.in.Rows = slices.DeleteFunc(h.in.Rows, func(r Row) bool { return r.Kind == KindQuestion && r.Session == s.Address })
			s.Status = StatusBusy
			if h.r.Intn(2) == 0 {
				h.give(s.Address, list)
			} else {
				h.note("Later in %s", s.Address)
				for _, b := range list {
					h.message(b.Message).Unclaimed = Unclaimed{PutOff, s.Address, h.in.Now}
					h.shut[b.Message] = true
				}
			}
		}
	case 6, 7: // a turn ends
		if running {
			s.Turn.Ended, s.Turn.End, s.Status = h.in.Now, []turns.End{turns.Usual, turns.Usual, turns.Failed, turns.Interrupted}[h.r.Intn(4)], StatusIdle
			h.note("a turn of %s ends: %s", s.Address, s.Turn.End)
		}
	case 8:
		switch h.r.Intn(12) {
		case 0:
			s.Open, s.Archived = false, true
			h.note("%s is archived", s.Address)
		case 1:
			if s.Open {
				s.Open, s.Stopped = false, h.in.Now
			} else if !s.Archived {
				s.Open, s.ServiceStarted, s.Status = true, h.in.Now, StatusIdle
			}
			h.note("%s open: %v", s.Address, s.Open)
		case 2: // the user names another session
			to := []string{"git/1", "git/3"}[h.r.Intn(2)]
			h.in.Default = listOf("", append([]any{table{"label": "a", "way": "automatic", "session": to}},
				table{"label": "q", "way": "ask_first", "session": to}, table{"label": "t", "way": "next_turn"}, table{"way": "automatic"})...)
			h.note("the items name %s", to)
		}
	}
	h.store()
}

func ids2(list []Bring) string {
	var out []string
	for _, b := range list {
		out = append(out, b.Message)
	}
	return strings.Join(out, " ")
}

// A box full of messages in many sessions costs what the messages cost.
func BenchmarkPlan(b *testing.B) {
	for _, n := range []int{100, 1000, 10000} {
		for _, sessions := range []int{10, 1000} {
			in := world(table{"from": "docs", "way": "manual"}, table{"from": "backup", "way": "manual"}, table{"way": "automatic"})
			in.Sessions = nil
			for i := range sessions {
				in.Sessions = append(in.Sessions, session(fmt.Sprint("git/", i+1)))
			}
			for i := range n {
				in.Messages = append(in.Messages, msg(fmt.Sprintf("m%05d", i), fmt.Sprint("git/", i%sessions+1), noon.Add(-time.Duration(i)*time.Second)))
			}
			b.Run(fmt.Sprintf("%d messages, %d sessions", n, sessions), func(b *testing.B) {
				for range b.N {
					New(in).Plan()
				}
			})
		}
	}
}

func TestAMessageThatWasGivenDoesNotExpire(t *testing.T) {
	in := world(table{"way": "automatic"})
	m := msg("m", "git/3", clock("11:00"))
	m.Expires = noon
	in.Messages = []Message{m}
	in.Rows = []Row{{Message: "m", Session: "git/3", Kind: KindDelivery, Stage: Handed, At: noon.Add(-time.Second)}}
	want(t, "its text is on its way", changes(New(in).Plan()), "")
	in.Rows[0].Stage = Sent
	want(t, "only its line", changes(New(in).Plan()), "expired m")
}

func TestAMessageThatHadItsLineComesWholeByAnotherItem(t *testing.T) {
	in := world(table{"way": "next_turn"})
	in.Messages = []Message{msg("m", "git/3", noon)}
	in.Messages[0].LineGiven = true
	want(t, "the turn", ids(New(in).ForTurn("git/3")), "m")
}

// The end of a turn that nobody saw, as while the warden was away.
func TestATurnThatEndedUnseenBeforeAnother(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("m", "git/3", clock("11:00"))}
	in.Messages[0].Read = true
	in.Rows = []Row{{Message: "m", Session: "git/3", Kind: KindDelivery, Stage: Given, At: clock("11:01")}}
	at(&in, "git/3").Turn = Turn{Began: clock("11:30")}
	want(t, "ended as usual", changes(New(in).Plan()), "settled git/3 m")
}

func TestABoxThatStandsHoldsALineBack(t *testing.T) {
	in := asking(1)
	in.Default = listOf("", table{"kind": "reply", "way": "automatic"}, table{"way": "ask_first", "session": "git/3"})
	reply := msg("reply", "git/3", noon)
	reply.Reply = true
	in.Messages = append(in.Messages, reply)
	in.Rows = question(Shown, noon.Add(-time.Second), "git/3", "m1")
	at(&in, "git/3").Signalled = noon.Add(-time.Second) // the record still says idle
	want(t, "the line", lines(New(in).Plan())+changes(New(in).Plan()), "")
	decided(t, in, "reply", "your_answer")
	in.Records, in.Messages = RecordsUnread, in.Messages[:1]
	if !New(in).Plan().NeedRecords {
		t.Error("whether the box is lost is told by the record")
	}
}

func TestAQuestionInANewSessionThatEnded(t *testing.T) {
	in := world(table{"way": "ask_first"})
	m := msg("m", "git/3", clock("11:00"))
	m.Opened = true
	in.Messages = []Message{m}
	in.Rows = question(Shown, clock("11:30"), "git/3", "m")
	s := at(&in, "git/3")
	s.Opened, s.Open, s.Stopped = true, false, clock("11:45")
	p := New(in)
	want(t, "nothing brings it back", changes(p.Plan())+", "+step(p.Plan().Decisions["m"]), "over git/3 m, !session_gone")
}

// Several messages of one new session take one place; one given to it later
// takes it again.
func TestAPlaceIsTakenByASessionNotByItsMessages(t *testing.T) {
	in := world(table{"way": "automatic", "session": "git/new"})
	set(&in, clock("10:00"))
	in.NewSessions = 2
	for i := range 4 {
		m := msg(fmt.Sprint("m", i+1), "", clock("11:00").Add(time.Duration(i)*time.Second))
		if i < 2 {
			m.Read = true
			in.Rows = append(in.Rows, Row{Message: m.ID, Session: "git/4", Kind: KindDelivery, Stage: Given, At: noon})
		}
		in.Messages = append(in.Messages, m)
	}
	s := session("git/4")
	s.Opened, s.Status, s.Turn = true, StatusBusy, Turn{Began: noon}
	in.Sessions = append(in.Sessions, s)
	want(t, "one place left", openings(New(in).Plan()), "git: m3")
	in.NewSessions, at(&in, "git/4").Status = 1, StatusWait
	if d := decided(t, in, "m3", "new_session"); !slices.Equal(d.Next.Behind, []string{"git/4"}) {
		t.Errorf("waits behind %v", d.Next.Behind)
	}
}

func TestAnItemThatWasTakenIsNotHandedOverAgain(t *testing.T) {
	in := world()
	m := msg("m", "", noon)
	m.Extension, m.Read = "ci", true
	in.Messages = []Message{m}
	if p := New(in).Plan(); len(p.Hand) > 0 || len(p.Decisions) > 0 {
		t.Errorf("%+v", p)
	}
}
