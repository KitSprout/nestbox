package plan_test

import (
	"fmt"
	"nestbox/internal/core/reach"
	"nestbox/internal/coretest/claudeways"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/turns"
	"nestbox/internal/inbox/items"
	. "nestbox/internal/inbox/plan"
)

type table = map[string]any

// noon is the time of every test's world until it says otherwise.
var noon = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

func clock(hhmm string) time.Time {
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		panic(err)
	}
	return time.Date(2026, 12, 28, t.Hour(), t.Minute(), 0, 0, time.UTC)
}

var waits = Waits{Ack: 30 * time.Second, Retry: time.Minute, Lost: time.Hour, Limit: time.Hour, PassOver: 24 * time.Hour, Resume: 4 * time.Hour}

// lacks is what is known of something that a version does not do, which was tried at t.
func lacks(t time.Time) claudeways.Ability { return claudeways.Ability{No: true, Tried: t} }

// session is an idle, open session that takes lines.
func session(address string) Session {
	folder, _, _ := strings.Cut(address, "/")
	return Session{Address: address, Folder: folder, Account: "A", Open: true, Here: reach.Here{Status: StatusIdle, Grace: 30 * time.Second, Can: claudeways.Can(nil)}}
}

// world is a host with the folders git and docs and the entry.
func world(list ...any) Input {
	return Input{Now: noon, Zone: time.UTC, Waits: waits, Account: "A", Records: RecordsRead,
		Default: listOf("", list...), Lists: map[string]List{},
		Folders:  map[string]Folder{"git": {}, "docs": {}, "entry": {}},
		Sessions: []Session{session("git/1"), session("git/3"), session("docs/1"), session("entry/1")},
		// Three new sessions at a time, and a day until a message counts as unclaimed.
		NewSessions: 3, WaitingAfter: 24 * time.Hour, Handing: Handing{Parallel: 4}}
}

func listOf(folder string, list ...any) List {
	return List{List: items.Read(folder, list, []string{"studio"})}
}

func set(in *Input, since time.Time) {
	in.Default.Since = slices.Repeat([]time.Time{since}, len(in.Default.Items))
}

func (w *named) get(address string) *Session {
	i := slices.IndexFunc(w.Sessions, func(s Session) bool { return s.Address == address })
	return &w.Sessions[i]
}

type named struct{ *Input }

func at(in *Input, address string) *Session { return (&named{in}).get(address) }

// msg is a message of kim's that belongs to no folder; for a session, to it.
func msg(id, to string, arrived time.Time) Message {
	m := Message{ID: id, Arrived: arrived, Message: items.Message{From: items.Sender{Extension: "pigeon", Target: "person:kim"}}}
	folder, _, session := strings.Cut(to, "/")
	m.Folder = folder
	if session {
		m.Session = to
	}
	return m
}

func ids(list []Bring) string {
	var out []string
	for _, b := range list {
		id := b.Message
		if b.OneLine {
			id += "(line)"
		}
		out = append(out, id)
	}
	return strings.Join(out, " ")
}

// step is a decision in one word: its next step, or why nobody has it.
func step(d Decision) string {
	if d.Next == nil {
		return "!" + string(d.Unclaimed)
	}
	s := string(d.Next.Action)
	if !d.Next.At.IsZero() {
		s += " " + d.Next.At.Format("15:04")
	}
	if d.Next.Why != "" {
		s += " (" + string(d.Next.Why) + ")"
	}
	if d.Unclaimed != "" {
		s += " !" + string(d.Unclaimed)
	}
	return s
}

func lines(p Plan) string {
	var out []string
	for _, l := range p.Lines {
		out = append(out, fmt.Sprintf("%s %s: %s", l.Kind, l.Session, strings.Join(l.What, " ")))
	}
	return strings.Join(out, "; ")
}

func changes(p Plan) string {
	var out []string
	for _, c := range p.Changes {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s", c.Outcome, strings.TrimSpace(c.Session+" "+strings.Join(c.Messages, " ")))))
	}
	return strings.Join(out, "; ")
}

func openings(p Plan) string {
	var out []string
	for _, o := range p.Openings {
		out = append(out, o.Folder+": "+strings.Join(o.Messages, " "))
	}
	return strings.Join(out, "; ")
}

func want(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

func decided(t *testing.T, in Input, id, wantStep string) Decision {
	t.Helper()
	d := New(in).Plan().Decisions[id]
	want(t, "the step of "+id, step(d), wantStep)
	return d
}

// One message for git/3 by each way, in each state of the session: the step in
// the list, what the sender is told, what a turn of the user's brings in and the
// line that is written agree.
func TestEveryWayInEveryStateOfTheSession(t *testing.T) {
	ways := []struct {
		name string
		item table
	}{
		{"manual", table{"way": "manual"}},
		{"next_turn", table{"way": "next_turn"}},
		{"automatic", table{"way": "automatic"}},
		{"scheduled, not yet", table{"way": "scheduled", "timing": table{"at": "18:00"}}},
		{"scheduled, due", table{"way": "scheduled", "timing": table{"at": "11:30"}}},
		{"ask_first", table{"way": "ask_first"}},
	}
	const in, no = "+", "-" // whether the user's next turn there brings it in
	type row struct {
		state string
		set   func(*Input, *Session)
		// By way: the step, whether the user's turn brings it in, and D or Q for
		// the line of a delivery or a question.
		want [6]string
	}
	manual, turn, later := "manual"+no, "next_turn"+in, "scheduled 18:00"+no
	none := [6]string{"!session_gone-", "!session_gone-", "!session_gone-", "!session_gone-", "!session_gone-", "!session_gone-"}
	same := func(word string) [6]string {
		return [6]string{manual, word + no, word + no, word + no, word + no, word + no}
	}
	refused := func(why string) [6]string {
		r := "next_turn (" + why + ")" + in
		return [6]string{manual, turn, r, later, r, r}
	}
	for _, c := range []row{
		{"idle", func(*Input, *Session) {}, [6]string{manual, turn, "automatic+D", later, "automatic+D", "ask+Q"}},
		{"at work", func(_ *Input, s *Session) { s.Status = StatusBusy }, [6]string{manual, turn, "automatic+D", later, "automatic+D", "ask+"}},
		{"waiting for the user", func(_ *Input, s *Session) { s.Status = StatusWait }, [6]string{manual, turn, "your_answer+", later, "your_answer+", "ask+"}},
		{"not in the record", func(_ *Input, s *Session) { s.Status = "" }, [6]string{manual, turn, "automatic+", later, "automatic+", "ask+"}},
		{"without a socket", func(_ *Input, s *Session) { s.Can = claudeways.Can(func(c *claudeways.Session) { c.Socket = "" }) }, [6]string{manual, turn, "automatic+", later, "automatic+", "ask+"}},
		{"not open", func(_ *Input, s *Session) { s.Open, s.Stopped = false, noon.Add(-time.Hour) }, [6]string{manual, turn, "when_open+", later, "when_open+", "ask+"}},
		{"ended", func(_ *Input, s *Session) { s.Open, s.Ended = false, true }, none},
		{"archived", func(_ *Input, s *Session) { s.Open, s.Archived = false, true }, none},
		{"ended, opened by its service's start", func(_ *Input, s *Session) { s.Open, s.Ended, s.Awaited = false, true, true },
			[6]string{manual, turn, "when_open+", later, "when_open+", "ask+"}},
		{"not opened by its service's start in time", func(_ *Input, s *Session) { s.Open, s.Awaited, s.AwaitedUntil = false, true, noon }, none},
		{"of another account", func(_ *Input, s *Session) { s.Account = "B" }, same("other_account")},
		{"of another account, ended by the time alone", func(_ *Input, s *Session) { s.Account, s.Open, s.Ended = "B", false, true }, same("other_account")},
		{"its folder under another account", func(in *Input, _ *Session) { in.Folders["git"] = Folder{OtherAccount: true} }, same("needs_restart")},
		{"at the usage limit until 17:00", func(in *Input, _ *Session) { in.Limit = Limit{Met: true, Since: noon, Reset: clock("17:00")} },
			[6]string{manual, turn, "scheduled 17:00 (usage_limit)+", later, "scheduled 17:00 (usage_limit)+", "ask+"}},
		{"at a usage limit without an end", func(in *Input, _ *Session) { in.Limit = Limit{Met: true, Since: noon.Add(-time.Minute)} },
			[6]string{manual, turn, "automatic (usage_limit)+", later, "automatic (usage_limit)+", "ask+"}},
		{"an hour after a usage limit without an end", func(in *Input, _ *Session) { in.Limit = Limit{Met: true, Since: noon.Add(-time.Hour)} },
			[6]string{manual, turn, "automatic+D", later, "automatic+D", "ask+Q"}},
		{"that takes no line", func(_ *Input, s *Session) { s.Can = claudeways.Can(func(c *claudeways.Session) { c.Takes = false }) }, refused("no_line")},
		{"whose settings keep out what comes from outside", func(_ *Input, s *Session) { s.Can = claudeways.Can(func(c *claudeways.Session) { c.Closed = true }) }, refused("closed")},
		{"that did not take the last line", func(_ *Input, s *Session) { s.LineLost = noon.Add(-time.Hour) }, refused("line_lost")},
		{"a day after a line it did not take", func(_ *Input, s *Session) { s.LineLost = noon.Add(-24 * time.Hour) },
			[6]string{manual, turn, "automatic+D", later, "automatic+D", "ask+Q"}},
		{"whose service started since", func(_ *Input, s *Session) {
			s.LineLost, s.ServiceStarted = noon.Add(-time.Hour), noon.Add(-time.Minute)
		},
			[6]string{manual, turn, "automatic+D", later, "automatic+D", "ask+Q"}},
		{"that showed no question", func(_ *Input, s *Session) { s.BoxLost = noon.Add(-time.Hour) },
			[6]string{manual, turn, "automatic+D", later, "automatic+D", "next_turn (line_lost)+"}},
		{"whose mode denies a question", func(_ *Input, s *Session) { s.Can = claudeways.Can(func(c *claudeways.Session) { c.DontAsk = true }) },
			[6]string{manual, turn, "automatic+D", later, "automatic+D", "next_turn (question_off)+"}},
		{"of a version that takes no line", func(_ *Input, s *Session) {
			s.Can = claudeways.Can(func(c *claudeways.Session) { c.Line = lacks(noon.Add(-time.Hour)) })
		}, refused("version")},
		{"of a version that shows no question", func(_ *Input, s *Session) {
			s.Can = claudeways.Can(func(c *claudeways.Session) { c.Question = lacks(noon.Add(-time.Hour)) })
		},
			[6]string{manual, turn, "automatic+D", later, "automatic+D", "next_turn (version)+"}},
		{"with no record that can be read", func(_ *Input, s *Session) { s.Can = claudeways.Can(func(c *claudeways.Session) { c.NoRecord = true }) }, refused("no_record")},
	} {
		for i, w := range ways {
			in := world(w.item)
			m := msg("m", "git/3", clock("11:00"))
			in.Messages = []Message{m}
			c.set(&in, at(&in, "git/3"))
			p := New(in)
			plan := p.Plan()
			d := plan.Decisions["m"]
			got := step(d)
			if ids(p.ForTurn("git/3")) == "m" {
				got += "+"
			} else {
				got += "-"
			}
			for _, l := range plan.Lines {
				got += map[Kind]string{KindDelivery: "D", KindQuestion: "Q"}[l.Kind]
				if l.Session != "git/3" || !slices.Equal(l.What, []string{"m"}) {
					t.Errorf("%s, %s: the line %+v", w.name, c.state, l)
				}
			}
			want(t, w.name+", a session "+c.state, got, c.want[i])
			in.Messages = nil
			if told := New(in).Next(m); step(told) != step(d) {
				t.Errorf("%s, %s: the sender is told %s, the list says %s", w.name, c.state, step(told), step(d))
			}
			if others := ids(p.ForTurn("git/1")); others != "" {
				t.Errorf("%s, %s: git/1 gets %s", w.name, c.state, others)
			}
		}
	}
}

// What each step says to a sender: whether the message comes in without
// anybody asking for it.
func TestWhichStepsComeInByThemselves(t *testing.T) {
	for a, in := range map[Action]bool{NextTurn: true, Now: true, At: true, Ask: true, NewSession: true, OtherAccount: true,
		NeedsRestart: true, YourAnswer: true, WhenOpen: true, Manual: false, Expires: false} {
		if (&Step{Action: a}).ComesIn() != in {
			t.Errorf("%s", a)
		}
	}
	if (*Step)(nil).ComesIn() {
		t.Error("no step")
	}
}

func TestAMessageWithoutACertainSessionComesInOnlyWhereAnItemNamesOne(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("m", "git", noon)}
	if d := decided(t, in, "m", "!needs_session"); d.Session != "" {
		t.Errorf("%+v", d)
	}
	for _, s := range []string{"git/1", "git/3"} {
		want(t, s, ids(New(in).ForTurn(s)), "")
	}
	in.Default = listOf("", table{"way": "automatic", "session": "git/3"})
	broken := msg("b", "git", clock("09:00"))
	broken.Unclaimed = Unclaimed{BrokenOff, "git/3", clock("09:10")}
	in.Messages = append(in.Messages, broken, msg("n", "git", noon.Add(time.Second)))
	p := New(in)
	want(t, "git/3", ids(p.ForTurn("git/3")), "m n")
	want(t, "git/1", ids(p.ForTurn("git/1")), "")
	want(t, "the line", lines(p.Plan()), "delivery git/3: m n")
	decided(t, in, "b", "!broken_off")
}

func TestWhatNoItemMatchesOrASessionDoesNotExistForWaits(t *testing.T) {
	in := world()
	in.Messages = []Message{msg("direct", "docs/1", noon), msg("folder", "docs", noon), msg("nobody", "", noon)}
	decided(t, in, "direct", "manual")
	decided(t, in, "folder", "!needs_session")
	decided(t, in, "nobody", "!needs_session")

	in = world(table{"way": "automatic", "session": "git/99"}, table{"way": "next_turn"})
	in.Messages = []Message{msg("m", "git", noon), msg("own", "git/3", noon)}
	decided(t, in, "m", "!needs_session")
	decided(t, in, "own", "next_turn")
	in = world(table{"way": "sometimes"})
	in.Messages = []Message{msg("m", "git/3", noon)}
	decided(t, in, "m", "manual (held)")
}

// The folder's own list counts whole in place of the host's; a message of no
// folder goes by the host's alone.
func TestWhoseListIsLookedAt(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Lists["git"] = listOf("git", table{"way": "next_turn"})
	in.Lists["docs"] = listOf("docs")
	in.Messages = []Message{msg("g", "git/3", noon), msg("d", "docs/1", noon), msg("e", "entry/1", noon)}
	if d := decided(t, in, "g", "next_turn"); d.List != "git" || d.Item != 0 {
		t.Errorf("%+v", d)
	}
	if d := decided(t, in, "d", "manual"); d.List != "docs" || d.Item != -1 {
		t.Errorf("%+v", d)
	}
	if d := decided(t, in, "e", "automatic"); d.List != "" || d.Item != 0 {
		t.Errorf("%+v", d)
	}
}

func TestATimeOfDayGathersAndTheValidityCanEndFirst(t *testing.T) {
	in := world(table{"from": "extension:pigeon", "way": "scheduled", "timing": table{"at": []any{"09:00", "18:00"}}, "session": "git/3"})
	in.Now = clock("10:20")
	in.Messages = []Message{msg("m", "", clock("10:00"))}
	decided(t, in, "m", "scheduled 18:00")
	if look := New(in).Plan().Look; !look.Equal(clock("18:00")) {
		t.Errorf("looks again at %s", look)
	}
	in.Now = clock("18:00")
	want(t, "at 18:00", lines(New(in).Plan()), "delivery git/3: m")

	in = world(table{"way": "scheduled", "timing": table{"at": "09:00"}, "session": "git/3"})
	in.Now = clock("10:20")
	m := msg("m", "", clock("10:15"))
	m.Expires = clock("08:00").AddDate(0, 0, 1)
	in.Messages = []Message{m}
	if d := decided(t, in, "m", "expires 08:00"); !d.Next.At.Equal(m.Expires) {
		t.Errorf("%+v", d.Next)
	}
	in.Now = m.Expires
	p := New(in)
	want(t, "at its end", changes(p.Plan()), "expired m")
	if _, there := p.Plan().Decisions["m"]; there || ids(p.ForTurn("git/3")) != "" {
		t.Error("an expired message still comes in")
	}
	// Reassigned at 10:15 it waits as one that arrived then.
	in.Now = clock("10:20")
	in.Default = listOf("", table{"way": "scheduled", "timing": table{"at": "10:00"}, "session": "git/3"})
	in.Messages = []Message{msg("old", "", clock("09:55")), msg("again", "", clock("10:15"))}
	want(t, "what is due", ids(New(in).ForTurn("git/3")), "old")
}

func TestAnIntervalBringsInTogetherWhatGathered(t *testing.T) {
	in := world(table{"way": "scheduled", "timing": table{"every": "30m"}, "session": "git/3"})
	set(&in, clock("14:10"))
	in.Messages = []Message{msg("old", "", noon.AddDate(0, 0, -1)), msg("a", "", clock("14:15")), msg("b", "", clock("14:20"))}
	in.Now = clock("14:25")
	want(t, "the user's turn before", ids(New(in).ForTurn("git/3")), "")
	want(t, "before", lines(New(in).Plan()), "")
	decided(t, in, "old", "scheduled 14:30 !waiting")
	for _, now := range []string{"14:30", "15:10"} { // also when nestbox was stopped over it
		in.Now = clock(now)
		want(t, "at "+now, lines(New(in).Plan()), "delivery git/3: old a b")
	}
	in.Messages, in.Now = nil, clock("15:00")
	want(t, "with nothing waiting", lines(New(in).Plan()), "")
}

func TestAMessageOfAnotherAccountIsNotShownAndWaits(t *testing.T) {
	in := world(table{"way": "automatic"})
	ours, theirs, nobodys := msg("ours", "git/3", noon), msg("theirs", "git/3", noon), msg("nobodys", "git/3", noon)
	ours.Account, theirs.Account = "A", "B"
	theirs.Expires = noon.Add(time.Hour)
	in.Messages = []Message{ours, theirs, nobodys}
	p := New(in)
	want(t, "the line", lines(p.Plan()), "delivery git/3: ours nobodys")
	if _, shown := p.Plan().Decisions["theirs"]; shown {
		t.Error("it is shown")
	}
	in.Now = theirs.Expires
	want(t, "its validity goes on", changes(New(in).Plan()), "expired theirs")
	in.Now, in.Account = noon, ""
	want(t, "no account known", lines(New(in).Plan()), "delivery git/3: ours theirs nobodys")
}

// A session that nestbox gives a person's message is of an account that is
// away: it is listed so, comes into no other, and comes in with the account.
func TestAnItemsSessionOfAnotherAccount(t *testing.T) {
	in := world(table{"from": "person:kim", "way": "automatic", "session": "git/1"})
	*at(&in, "git/1") = Session{Address: "git/1", Folder: "git", Account: "B", Here: reach.Here{Can: claudeways.Can(nil)}, Ended: true, Stopped: noon.Add(-9 * time.Hour)}
	in.Messages = []Message{msg("m", "", noon)}
	if d := decided(t, in, "m", "other_account"); d.Session != "git/1" {
		t.Errorf("%+v", d)
	}
	want(t, "git/3", ids(New(in).ForTurn("git/3")), "")
	// Before the folder is restarted, it runs under that account too; a restart alone would
	// not bring the message in, so that is not what it waits for.
	stopped := *at(&in, "git/1")
	*at(&in, "git/1") = session("git/1")
	at(&in, "git/1").Account = "B"
	in.Folders["git"] = Folder{OtherAccount: true}
	if d := decided(t, in, "m", "other_account"); d.Session != "git/1" {
		t.Errorf("before the restart: %+v", d)
	}
	want(t, "before the restart", lines(New(in).Plan()), "")
	*at(&in, "git/1"), in.Folders["git"] = stopped, Folder{}
	in.Account = "B"
	decided(t, in, "m", "!session_gone")
	at(&in, "git/1").Awaited = true
	decided(t, in, "m", "when_open")
	s := at(&in, "git/1")
	s.Open, s.Status = true, StatusIdle
	want(t, "open again", lines(New(in).Plan()), "delivery git/1: m")
}

func TestNothingIsSentToASessionThatWaitsForTheUser(t *testing.T) {
	in := world(table{"way": "automatic"})
	working := msg("working", "git/3", clock("10:00"))
	working.Read = true
	in.Messages = []Message{working, msg("next", "git/3", noon)}
	in.Rows = []Row{{Message: "working", Session: "git/3", Kind: KindDelivery, Stage: Given, At: clock("10:01")}}
	s := at(&in, "git/3")
	s.Status, s.Turn = StatusWait, Turn{Began: clock("10:01")}
	p := New(in).Plan()
	want(t, "the line", lines(p)+changes(p), "")
	decided(t, in, "next", "your_answer")
	if !p.Look.Equal(noon.Add(time.Minute)) {
		t.Errorf("looks again at %s", p.Look)
	}
	s.Status = StatusBusy
	want(t, "answered", lines(New(in).Plan()), "delivery git/3: next")
	s.Status, s.Turn.Ended, s.Turn.End = StatusIdle, clock("11:59"), turns.Failed
	in.Limit = Limit{Met: true, Since: clock("11:59"), Reset: clock("13:00")}
	p = New(in).Plan()
	want(t, "at the limit", lines(p)+changes(p), "broken_off git/3 working")
	want(t, "the one of the turn", step(p.Decisions["working"]), "!broken_off")
	want(t, "the next", step(p.Decisions["next"]), "scheduled 13:00 (usage_limit)")
	in.Now = clock("13:00")
	want(t, "after the reset", lines(New(in).Plan()), "delivery git/3: next")
}

func TestWhatWaitedComesInWhenAnItemNamesASession(t *testing.T) {
	five := func() []Message {
		var out []Message
		for i := range 5 {
			out = append(out, msg(fmt.Sprint("w", i), "", clock("10:00").Add(time.Duration(i)*time.Minute)))
		}
		broken := msg("broken", "", clock("09:00"))
		broken.Unclaimed = Unclaimed{BrokenOff, "git/1", clock("09:05")}
		return append(out, broken)
	}
	in := world(table{"from": "person:kim", "way": "automatic", "session": "git/3"})
	set(&in, noon)
	in.Messages = five()
	want(t, "into git/3", lines(New(in).Plan()), "delivery git/3: w0 w1 w2 w3 w4")

	in = world(table{"from": "person:kim", "way": "automatic", "session": "git/new"})
	set(&in, noon)
	in.Messages = append(five(), msg("next", "", noon.Add(time.Second)), msg("after", "", noon.Add(2*time.Second)))
	in.Now = noon.Add(time.Minute)
	want(t, "new sessions", openings(New(in).Plan()), "git: w0 w1 w2 w3 w4; git: next; git: after")
}

func TestAnItemHoldsForItsSessionAlone(t *testing.T) {
	in := world(table{"way": "automatic", "session": "git/3"}, table{"way": "next_turn"})
	in.Messages = []Message{msg("other", "git/1", noon), msg("docs", "docs", noon), msg("nobody", "", noon), msg("own", "git/3", noon)}
	decided(t, in, "other", "next_turn")
	decided(t, in, "docs", "!needs_session")
	want(t, "the line", lines(New(in).Plan()), "delivery git/3: nobody own")

	at(&in, "git/3").Open, at(&in, "git/3").Archived = false, true
	if d := decided(t, in, "nobody", "!session_gone"); d.Session != "git/3" {
		t.Errorf("%+v", d)
	}
	in.Default = listOf("", table{"way": "automatic", "session": "git/1"})
	want(t, "another session named", lines(New(in).Plan()), "delivery git/1: other nobody")
	decided(t, in, "own", "!session_gone")
}

// A session's message to its own folder does not come back to it.
func TestASessionsOwnMessageDoesNotComeBack(t *testing.T) {
	in := world(table{"way": "automatic", "session": "git/3"})
	m := msg("m", "git", noon)
	m.From = items.Sender{Folder: "git", Session: "git/3"}
	in.Messages = []Message{m}
	decided(t, in, "m", "!needs_session")
}

// Each reason for which nobody has a message, and which goes first.
func TestTheReasonsOfUnclaimed(t *testing.T) {
	in := world(table{"from": "docs", "way": "manual"}, table{"way": "next_turn"})
	mk := func(id, to string, r Reason, s string) Message {
		m := msg(id, to, clock("10:00"))
		m.Unclaimed = Unclaimed{r, s, clock("10:30")}
		return m
	}
	old := msg("old", "git/3", noon.AddDate(0, 0, -1))
	oldManual := msg("old manual", "git/3", noon.AddDate(0, 0, -2))
	oldManual.From = items.Sender{Folder: "docs"}
	in.Sessions = append(in.Sessions, Session{Address: "git/2", Folder: "git", Account: "A", Archived: true})
	in.Messages = []Message{mk("broken", "", BrokenOff, "git/2"), mk("maybe", "", MaybeReceived, "git/3"), mk("off", "", PutOff, "git/3"),
		mk("off and gone", "", PutOff, "git/2"), mk("failed", "", OpenFailed, ""), old, oldManual, msg("new", "git/3", noon)}
	for id, wants := range map[string]string{"broken": "!broken_off", "maybe": "!maybe_received", "off": "!put_off", "off and gone": "!session_gone",
		"failed": "!needs_session", "old": "next_turn !waiting", "old manual": "manual !waiting", "new": "next_turn"} {
		decided(t, in, id, wants)
	}
	want(t, "the user's turn", ids(New(in).ForTurn("git/3")), "old new")
	in.WaitingAfter = 0
	decided(t, in, "old", "next_turn")
}

func TestTheNextLookIsWhenAMessageHasWaitedForLong(t *testing.T) {
	in := world(table{"way": "next_turn"})
	in.Messages = []Message{msg("m", "git/3", clock("11:00"))}
	if look := New(in).Plan().Look; !look.Equal(clock("11:00").AddDate(0, 0, 1)) {
		t.Errorf("%s", look)
	}
}

// One line of number and senders leaves the message unread, and is given once.
func TestOneLineIsGivenOnce(t *testing.T) {
	in := world(table{"way": "next_turn", "content": "one_line"})
	m := msg("m", "git/3", noon)
	in.Messages = []Message{m}
	want(t, "first", ids(New(in).ForTurn("git/3")), "m(line)")
	in.Rows = []Row{{Message: "m", Session: "git/3", Kind: KindDelivery, Stage: Given, At: noon, OneLine: true}}
	p := New(in)
	want(t, "given", changes(p.Plan())+ids(p.ForTurn("git/3")), "settled git/3 m")
	in.Rows, in.Messages[0].LineGiven = nil, true
	want(t, "after", ids(New(in).ForTurn("git/3")), "")
	decided(t, in, "m", "manual (told)")

	in = world(table{"way": "automatic"})
	in.Folders["entry"] = Folder{SenderOnly: true}
	in.Messages = []Message{msg("e", "entry/1", noon)}
	want(t, "the entry sees senders only", ids(New(in).ForLine("entry/1")), "e(line)")
}

func TestTheRecordsAreAskedForOnlyWhereALineIsDue(t *testing.T) {
	in := world(table{"way": "next_turn"})
	in.Records = RecordsUnread
	in.Messages = []Message{msg("m", "git/3", noon)}
	if New(in).Plan().NeedRecords {
		t.Error("needed for a message of the next turn")
	}
	in.Default = listOf("", table{"way": "automatic"})
	if p := New(in).Plan(); !p.NeedRecords || len(p.Lines) > 0 {
		t.Errorf("%+v", p)
	}
}

// The same input gives the same plan, whatever order it stands in and however
// often it is asked.
func TestTheSameInputGivesTheSamePlan(t *testing.T) {
	in := busyWorld()
	for i := range in.Messages { // those of one time come in as they are given
		in.Messages[i].Arrived = in.Messages[i].Arrived.Add(-time.Duration(i) * time.Millisecond)
	}
	first := New(in)
	plan := first.Plan()
	if len(plan.Lines) == 0 || len(plan.Openings) == 0 || len(plan.Changes) == 0 || len(plan.Hand) == 0 {
		t.Fatalf("the world holds too little: %+v", plan)
	}
	first.Next(msg("x", "git/3", noon))
	first.ForNotice(NoticeInbox, "git/1")
	if again := first.Plan(); !reflect.DeepEqual(plan, again) {
		t.Errorf("asked twice\n%+v\n%+v", plan, again)
	}
	slices.Reverse(in.Messages)
	slices.Reverse(in.Sessions)
	if again := New(in).Plan(); !reflect.DeepEqual(plan, again) {
		t.Errorf("in another order\n%+v\n%+v", plan, again)
	}
}

func busyWorld() Input {
	in := world(table{"label": "new", "way": "automatic", "session": "docs/new"}, table{"label": "ask", "way": "ask_first"}, table{"way": "automatic"})
	label := func(m Message, l string) Message { m.Labels = []string{l}; return m }
	broken := msg("broken", "docs/1", clock("09:00"))
	broken.Read = true
	ext := msg("ext", "", noon)
	ext.Extension = "ci"
	in.Messages = []Message{label(msg("n1", "", noon), "new"), label(msg("n2", "", noon), "new"), msg("a", "git/3", noon), msg("b", "git/3", noon),
		label(msg("q", "git/1", noon), "ask"), broken, ext}
	at(&in, "docs/1").Turn = Turn{Began: clock("09:00"), Ended: clock("09:30"), End: turns.Interrupted}
	in.Rows = []Row{{Message: "broken", Session: "docs/1", Kind: KindDelivery, Stage: Given, At: clock("09:01")}}
	in.Notices.Inbox = Notice{Turn: true, Automatic: true, ShowIn: "entry/1"}
	return in
}

func TestAScheduleIsReadInTheHostsZone(t *testing.T) {
	zone := time.FixedZone("east", 8*3600)
	in := world(table{"way": "scheduled", "timing": table{"at": "21:00"}, "session": "git/3"})
	in.Zone = zone
	in.Messages = []Message{msg("m", "", noon)}
	if d := New(in).Plan().Decisions["m"]; d.Next == nil || !d.Next.At.Equal(clock("13:00")) {
		t.Errorf("%+v", d.Next)
	}
}
