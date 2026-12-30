package plan_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest/claudeways"
	"nestbox/internal/inbox/items"
	. "nestbox/internal/inbox/plan"
	"nestbox/internal/schedule"
)

// unclaimed is a world with n messages of no folder that nobody has.
func unclaimed(n int) Input {
	in := world()
	for i := range n {
		in.Messages = append(in.Messages, msg("m"+string(rune('1'+i)), "", clock("10:00").Add(time.Duration(i)*time.Minute)))
	}
	return in
}

func shows(in Input, session string) string {
	t := New(in).ForNotice(NoticeInbox, session)
	out := strings.Join(t.What, " ")
	if t.First {
		out += " first"
	}
	if t.NeedsSession {
		out += " needs"
	}
	return strings.TrimSpace(out)
}

func TestTheNoticeOfUnclaimedMessagesAtTheUsersTurn(t *testing.T) {
	in := unclaimed(3)
	want(t, "off", shows(in, "git/1"), "")
	in.Notices.Inbox = Notice{Turn: true}
	want(t, "git/1", shows(in, "git/1"), "m3 m2 m1 first")
	told := func(session string, at time.Time) (out []Told) {
		for _, m := range in.Messages {
			out = append(out, Told{What: m.ID, Way: items.NextTurn, Session: session, At: at})
		}
		return out
	}
	in.Notices.Told = told("git/1", clock("11:00"))
	want(t, "again at the next turn", shows(in, "git/1"), "m3 m2 m1")
	want(t, "another session", shows(in, "docs/1"), "m3 m2 m1 first")
	in.Notices.Inbox.Repeat = Repeat{Once: true}
	want(t, "once", shows(in, "git/1"), "")
	in.Messages = append(in.Messages, msg("m4", "", noon))
	want(t, "a new one", shows(in, "git/1"), "m4 m3 m2 m1 first")
	in.Notices.Inbox.Repeat = Repeat{Every: 2 * time.Hour}
	in.Messages = in.Messages[:3]
	want(t, "before two hours", shows(in, "git/1"), "")
	in.Now = clock("13:00")
	want(t, "two hours later", shows(in, "git/1"), "m3 m2 m1")
	in.Messages = append(in.Messages, msg("m4", "", noon))

	in.Notices.Inbox.Repeat = Repeat{Once: true}
	in.Messages[0].Arrived = clock("12:30") // marked unread again
	want(t, "one that waits anew", shows(in, "git/1"), "m1 m4 m3 m2 first")

	in.Notices.Inbox = Notice{Turn: true, Folders: []string{"docs", "entry"}}
	want(t, "not in this folder", shows(in, "git/1"), "")
	want(t, "in this", shows(in, "docs/1"), "m1 m4 m3 m2 first")
	in.Notices.Inbox = Notice{Turn: true, From: items.Field[items.Sender]{Given: true, Values: []items.Sender{{Folder: "docs"}}}}
	want(t, "of other senders", shows(in, "docs/1"), "")

	in.Notices.Inbox = Notice{Turn: true}
	in.Folders["entry"] = Folder{SenderOnly: true}
	if n := New(in).ForNotice(NoticeInbox, "entry/1"); !n.SendersOnly || len(n.What) != 4 {
		t.Errorf("%+v", n)
	}
	for what, set := range map[string]func(*Session){
		"the inbox was read in this turn": func(s *Session) { s.Looked = true },
		"a session that is not shown":     func(s *Session) { s.Account = "B" },
	} {
		s := at(&in, "git/3")
		was := *s
		set(s)
		want(t, what, shows(in, "git/3"), "")
		*s = was
	}
	in.Folders["git"] = Folder{OtherAccount: true}
	want(t, "a folder under another account", shows(in, "git/3"), "")
	want(t, "a session opened by hand", shows(in, "git/9"), "")
}

// What the notice tells of is what a list shows as unclaimed now.
func TestTheNoticeTellsOfWhatTheListShowsAsUnclaimed(t *testing.T) {
	in := world(table{"way": "next_turn"})
	in.Notices.Inbox = Notice{Turn: true}
	away, off, read, ext := msg("away", "", noon), msg("off", "git/3", noon), msg("read", "", noon), msg("ext", "", clock("09:00").AddDate(0, 0, -3))
	away.Account, off.Unclaimed, read.Read, ext.Extension = "B", Unclaimed{PutOff, "git/3", noon}, true, "ci"
	in.Messages = []Message{away, off, read, ext, msg("coming", "git/3", noon), msg("long", "git/3", noon.AddDate(0, 0, -2))}
	want(t, "the notice", shows(in, "git/1"), "off long first")
}

func TestTheNoticeInATurnOfItsOwn(t *testing.T) {
	in := unclaimed(2)
	in.Notices.Inbox = Notice{Automatic: true, ShowIn: "entry/1"}
	want(t, "at once", lines(New(in).Plan()), "notice entry/1: m2 m1")
	if l := New(in).Plan().Lines[0]; l.Notice != NoticeInbox {
		t.Errorf("%+v", l)
	}
	at(&in, "entry/1").Status = StatusBusy
	want(t, "only once the session is idle", lines(New(in).Plan()), "")
	at(&in, "entry/1").Status = StatusIdle
	in.Rows = []Row{{Session: "entry/1", Kind: KindNotice, Stage: Sent, At: noon}}
	want(t, "its line is on its way", lines(New(in).Plan()), "")
	in.Now = noon.Add(time.Minute)
	want(t, "and was not taken", changes(New(in).Plan()), "not_taken entry/1")
	in.Rows, in.Now = nil, noon

	in.Notices.Told = []Told{{What: "m1", Way: items.Automatic, At: noon}, {What: "m2", Way: items.Automatic, At: noon}}
	want(t, "told", lines(New(in).Plan()), "")
	if look := New(in).Plan().Look; !look.Equal(noon.AddDate(0, 0, 1)) {
		t.Errorf("looks again at %s", look)
	}
	in.Messages = append(in.Messages, msg("m3", "", noon))
	want(t, "a new one", lines(New(in).Plan()), "notice entry/1: m3 m2 m1")
	in.Now = noon.AddDate(0, 0, 1)
	want(t, "again after a day", lines(New(in).Plan()), "notice entry/1: m3 m2 m1")
	in.Notices.Inbox.Repeat = Repeat{Once: true}
	want(t, "with what is new", lines(New(in).Plan()), "notice entry/1: m3 m2 m1")
	in.Notices.Told = append(in.Notices.Told, Told{What: "m3", Way: items.Automatic, At: noon})
	want(t, "or not", lines(New(in).Plan()), "")
	in.Notices.Inbox.Repeat = Repeat{Always: true}
	in.Now = noon.Add(time.Hour)
	want(t, "always is no turn after another", lines(New(in).Plan()), "")
	in.Notices.Told, in.Now = in.Notices.Told[:2], noon

	// Something for the session itself goes first.
	in.Default = listOf("", table{"way": "automatic"})
	in.Messages = append(in.Messages, msg("own", "entry/1", noon))
	want(t, "a delivery first", lines(New(in).Plan()), "delivery entry/1: own")
}

// While the session that tells is not to be had, the user's next turns show it.
func TestTheNoticeWithoutItsSession(t *testing.T) {
	for what, set := range map[string]func(*Input, *Session){
		"archived":           func(_ *Input, s *Session) { s.Open, s.Archived = false, true },
		"of another account": func(_ *Input, s *Session) { s.Account = "B" },
		"unknown":            func(in *Input, _ *Session) { in.Notices.Inbox.ShowIn = "entry/9" },
	} {
		in := unclaimed(1)
		in.Notices.Inbox = Notice{Automatic: true, ShowIn: "entry/1"}
		want(t, "while it is there", shows(in, "git/1"), "")
		set(&in, at(&in, "entry/1"))
		want(t, what, shows(in, "git/1")+lines(New(in).Plan()), "m1 first needs")
	}
}

func TestTheNoticeAtSetTimes(t *testing.T) {
	in := unclaimed(2)
	in.Notices.Inbox = Notice{Scheduled: true, ShowIn: "entry/1", Timing: schedule.Schedule{At: []int{18 * 60}, CatchUp: true}, Since: clock("09:00")}
	p := New(in).Plan()
	want(t, "before", lines(p), "")
	if !p.Look.Equal(clock("18:00")) {
		t.Errorf("looks again at %s", p.Look)
	}
	in.Now = clock("18:00")
	want(t, "at its time", lines(New(in).Plan()), "notice entry/1: m2 m1")
	if l := New(in).Plan().Lines[0]; !l.For.Equal(clock("18:00")) {
		t.Errorf("%+v", l)
	}
	at(&in, "entry/1").Status = StatusBusy
	want(t, "the session is at work", lines(New(in).Plan())+changes(New(in).Plan()), "time_waits inbox")
	in.Notices.Inbox.Waits, in.Now = clock("18:00"), clock("19:30")
	want(t, "and still is", lines(New(in).Plan())+changes(New(in).Plan()), "")
	at(&in, "entry/1").Status = StatusIdle
	want(t, "it is idle", lines(New(in).Plan()), "notice entry/1: m2 m1")
	in.Notices.Inbox.Waits = time.Time{}
	want(t, "a time of which nobody knew has passed", lines(New(in).Plan())+changes(New(in).Plan()), "time_passed inbox")
	in.Now = clock("18:00")
	for what, set := range map[string]func(*Input, *Session){
		"closed":                    func(_ *Input, s *Session) { s.Open = false },
		"at the usage limit":        func(in *Input, _ *Session) { in.Limit = Limit{Met: true, Since: noon, Reset: clock("20:00")} },
		"a folder that is disabled": func(in *Input, _ *Session) { in.Folders["entry"] = Folder{Disabled: true} },
		"a mode that takes no line": func(_ *Input, s *Session) { s.Can = claudeways.Can(func(c *claudeways.Session) { c.Takes = false }) },
		"passed over":               func(_ *Input, s *Session) { s.LineLost = clock("17:00") },
	} {
		folder, limit, was := in.Folders["entry"], in.Limit, *at(&in, "entry/1")
		set(&in, at(&in, "entry/1"))
		want(t, what, lines(New(in).Plan())+changes(New(in).Plan()), "time_passed inbox")
		in.Folders["entry"], in.Limit, *at(&in, "entry/1") = folder, limit, was
	}
	in.Jobs = true
	want(t, "during a job", lines(New(in).Plan())+changes(New(in).Plan()), "time_waits inbox")
	in.Jobs = false

	// Told a little later; the next day at the same time it is told again.
	in.Notices.Inbox.Done = clock("18:00")
	in.Notices.Told = []Told{{What: "m1", Way: items.Scheduled, At: clock("18:03")}, {What: "m2", Way: items.Scheduled, At: clock("18:03")}}
	in.Now = clock("18:04")
	want(t, "done", lines(New(in).Plan())+changes(New(in).Plan()), "")
	in.Now = clock("18:00").AddDate(0, 0, 1)
	want(t, "the next day", lines(New(in).Plan()), "notice entry/1: m2 m1")

	// With nothing to tell the time passes, and what comes after waits for the next.
	in.Messages, in.Notices.Told, in.Now = nil, nil, clock("18:00").AddDate(0, 0, 1)
	p = New(in).Plan()
	want(t, "nothing to tell", lines(p)+changes(p), "time_passed inbox")
	in.Notices.Inbox.Done = p.Changes[0].At
	in.Messages, in.Now = []Message{msg("late", "", in.Now)}, in.Now.Add(5*time.Minute)
	want(t, "what comes after", lines(New(in).Plan())+changes(New(in).Plan()), "")
}

func TestTheNoticeOfEvents(t *testing.T) {
	in := unclaimed(1)
	in.Notices.Events = Notice{Turn: true}
	in.Notices.Open = []Event{{"evt-1", "service_offline", clock("11:00")}, {"evt-2", "disk_low", clock("11:30")}}
	got := func() []string { return New(in).ForNotice(NoticeEvents, "docs/1").What }
	if !slices.Equal(got(), []string{"evt-2", "evt-1"}) {
		t.Errorf("%v", got())
	}
	want(t, "the inbox's is off", shows(in, "docs/1"), "")
	s := at(&in, "docs/1")
	if s.Looked = true; len(got()) != 2 {
		t.Error("a look at the inbox keeps the notice of events back")
	}
	if s.LookedAtEvents = true; len(got()) != 0 {
		t.Error("told in a turn in which the events were listed")
	}
	s.LookedAtEvents = false
	in.Notices.Events.Codes = items.Field[string]{Given: true, Values: []string{"disk_low"}}
	if !slices.Equal(got(), []string{"evt-2"}) {
		t.Errorf("%v", got())
	}
	in.Notices.Open = nil
	if len(got()) != 0 {
		t.Errorf("closed: %v", got())
	}
}

// Each day is the calendar's, also where the clock changes in between.
func TestWhatIsToldEachDayIsToldOnTheDayOfAChangedClock(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	in := unclaimed(1)
	in.Zone, in.Now = zone, time.Date(2027, 3, 28, 18, 0, 0, 0, zone) // a day of 23 hours
	in.Messages[0].Arrived = time.Date(2027, 3, 27, 9, 0, 0, 0, zone)
	in.Notices.Inbox = Notice{Scheduled: true, ShowIn: "entry/1", Timing: schedule.Schedule{At: []int{18 * 60}, CatchUp: true},
		Done: time.Date(2027, 3, 27, 18, 0, 0, 0, zone)}
	in.Notices.Told = []Told{{What: "m1", Way: items.Scheduled, At: time.Date(2027, 3, 27, 18, 0, 2, 0, zone)}}
	want(t, "the next day", lines(New(in).Plan()), "notice entry/1: m1")
}

// What the session is given when it takes the line is what is due then, of both notices.
func TestWhatTheTurnOfANoticeTells(t *testing.T) {
	in := unclaimed(1)
	in.Notices.Inbox = Notice{Automatic: true, ShowIn: "entry/1"}
	in.Notices.Events = Notice{Scheduled: true, Automatic: true, ShowIn: "entry/1", Timing: schedule.Schedule{At: []int{12 * 60}, CatchUp: true}}
	in.Notices.Open = []Event{{"evt-1", "disk_low", clock("11:00")}}
	got := New(in).ForOwn("entry/1")
	if len(got) != 2 || !slices.Equal(got[0].What, []string{"m1"}) || !slices.Equal(got[1].Ways, []string{items.Automatic, items.Scheduled}) || !got[1].For.Equal(noon) {
		t.Errorf("%+v", got)
	}
	if got := New(in).ForOwn("git/1"); got != nil {
		t.Errorf("in another session: %+v", got)
	}
	in.Messages[0].Read, in.Notices.Open = true, nil
	if got := New(in).ForOwn("entry/1"); got != nil {
		t.Errorf("nothing is left: %+v", got)
	}
}

func TestANoticeIsNotToldAgainWithoutEnd(t *testing.T) {
	in := unclaimed(1)
	in.Notices.Inbox = Notice{Automatic: true, ShowIn: "entry/1", Repeat: Repeat{Every: time.Second}}
	in.Notices.Told = []Told{{What: "m1", Way: items.Automatic, At: noon.Add(-time.Minute)}}
	want(t, "a short time counts as an hour", lines(New(in).Plan()), "")
	in.Now = noon.Add(time.Hour)
	want(t, "after it", lines(New(in).Plan()), "notice entry/1: m1")
	in.Now = noon

	// The message came to be so by a clock that has been set back since.
	in.Messages[0].Arrived, in.Notices.Told = noon.Add(10*time.Minute), nil
	got := New(in).ForOwn("entry/1")
	if len(got) != 1 || !got[0].At.Equal(noon.Add(10*time.Minute)) {
		t.Fatalf("%+v", got)
	}
	in.Notices.Told = []Told{{What: "m1", Way: items.Automatic, At: got[0].At}}
	want(t, "told", lines(New(in).Plan()), "")

	in.Notices.Inbox = Notice{Scheduled: true, ShowIn: "entry/1", Timing: schedule.Schedule{At: []int{18 * 60}, CatchUp: true}, Done: noon.AddDate(0, 1, 0)}
	want(t, "a time done with that lies a month ahead", changes(New(in).Plan()), "time_passed inbox")
	in.Notices.Inbox.Done, in.Notices.Inbox.Since = time.Time{}, noon
	in.Now = noon.Add(time.Minute)
	in.Notices.Inbox.Timing.At = []int{12 * 60}
	want(t, "set after its time", lines(New(in).Plan())+changes(New(in).Plan()), "")
	in.Now = noon
	in.Notices.Inbox.Timing.At = []int{18 * 60}

	// A folder that runs under another account tells nothing, and spends nothing of it.
	in.Notices.Inbox, in.Notices.Told = Notice{Automatic: true, ShowIn: "entry/1"}, nil
	in.Folders["entry"] = Folder{OtherAccount: true}
	want(t, "under another account", lines(New(in).Plan())+shows(in, "git/1"), "m1 first needs")
}

// What the user put off is told of by the way automatic only after a day, also beside what is
// new; by the others as before.
func TestWhatWasPutOffIsNotToldOfAtOnce(t *testing.T) {
	in := unclaimed(2)
	in.Messages[0].Unclaimed = Unclaimed{PutOff, "git/3", noon}
	in.Notices.Inbox = Notice{Automatic: true, ShowIn: "entry/1"}
	want(t, "beside a new one", lines(New(in).Plan()), "notice entry/1: m2")
	in.Notices.Told = []Told{{What: "m2", Way: items.Automatic, At: noon}}
	in.Notices.Inbox.Repeat = Repeat{Once: true}
	want(t, "alone", lines(New(in).Plan()), "")
	if look := New(in).Plan().Look; !look.Equal(noon.AddDate(0, 0, 1)) {
		t.Errorf("looks again at %s", look)
	}
	in.Now = noon.AddDate(0, 0, 1).Add(-time.Minute)
	want(t, "before a day", lines(New(in).Plan()), "")
	in.Now = noon.AddDate(0, 0, 1)
	want(t, "after a day", lines(New(in).Plan()), "notice entry/1: m2 m1")

	in.Now, in.Notices.Told = noon, nil
	in.Notices.Inbox = Notice{Turn: true}
	want(t, "in the user's turn", shows(in, "git/1"), "m2 m1 first")
	in.Notices.Inbox = Notice{Automatic: true, Scheduled: true, ShowIn: "entry/1", Timing: schedule.Schedule{At: []int{12 * 60}, CatchUp: true}}
	want(t, "at a set time", lines(New(in).Plan()), "notice entry/1: m2 m1")
}

// What was told a moment ago and waits anew since is new again only after an hour, by
// whatever repeat; the user's own turns and set times tell of it as before.
func TestWhatWaitsAnewIsNotToldOfAtOnce(t *testing.T) {
	in := unclaimed(1)
	in.Messages[0].Arrived = noon.Add(5 * time.Second)
	in.Notices.Told = []Told{{What: "m1", Way: items.Automatic, At: noon}, {What: "m1", Way: items.NextTurn, Session: "git/1", At: noon},
		{What: "m1", Way: items.Scheduled, At: noon}}
	in.Now = noon.Add(10 * time.Second)
	for name, r := range map[string]Repeat{"after a day": {}, "once": {Once: true}, "always": {Always: true}, "each minute": {Every: time.Minute}} {
		in.Notices.Inbox, in.Now = Notice{Automatic: true, ShowIn: "entry/1", Repeat: r}, noon.Add(10*time.Second)
		p := New(in).Plan()
		want(t, name, lines(p), "")
		if !p.Look.Equal(noon.Add(time.Hour)) {
			t.Errorf("%s: looks again at %s", name, p.Look)
		}
		in.Now = noon.Add(time.Hour)
		want(t, name+", an hour later", lines(New(in).Plan()), "notice entry/1: m1")
	}
	in.Now = noon.Add(10 * time.Second)
	in.Notices.Inbox = Notice{Turn: true, Repeat: Repeat{Once: true}}
	want(t, "in the user's turn", shows(in, "git/1"), "m1 first")
}
