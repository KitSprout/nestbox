package inbox_test

import (
	"nestbox/internal/coretest/claudeways"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/question"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// noticeOn is host.toml with the notice of the inbox at the user's turns, and more of it.
// The form is a folded row, whatever the default is, unless more has another.
func noticeOn(more string) string {
	if !strings.Contains(more, "format = ") {
		more = "format = \"folded\"\n" + more
	}
	return "[inbox.notice]\nway = \"next_turn\"\n" + more
}

// eventsOn is the notice of events, of the world's own alone.
const eventsOn = "[events.notice]\nway = \"next_turn\"\ncodes = \"test_action\"\nformat = \"folded\"\n"

// noticing has the sessions a and b of notes and s of web, and messages of s to the
// folder notes, which nobody has.
func noticing(t *testing.T, host string, bodies ...string) *world {
	t.Helper()
	w := newWorld(t, opt{settings: host, folders: folderOf("notes") + folderOf("web")})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("s", "web", "1")
	for _, b := range bodies {
		w.h.Clock.Advance(time.Second)
		w.mustSend("s", "box/notes", b)
	}
	return w
}

// speaks begins a turn of the user's.
func (w *world) speaks(folder, session string) {
	w.h.Clock.Advance(time.Second)
	w.prompt(folder, session, "go on")
}

// shows is what the hook gets for the user at the event, and reports that it was written.
func (w *world) shows(folder, session, event string) string {
	w.t.Helper()
	text := w.asksNotice(folder, session, event, event)
	if text != "" {
		w.reports(folder, session, event, event)
	}
	return text
}

func (w *world) asksNotice(folder, session, event, id string) string {
	w.t.Helper()
	var r claudeways.NoticeReply
	w.h.Decode(w.h.Call(coretest.HookOf(folder, session, event), false, claudeways.OpNotice, claudeways.NoticeArgs{Event: event, ID: id}), &r)
	return r.Text
}

func (w *world) reports(folder, session, event, id string) {
	w.t.Helper()
	if r := w.h.Call(coretest.HookOf(folder, session, event), false, claudeways.OpDelivered, claudeways.DeliveredArgs{Event: event, ID: id}); !r.OK {
		w.t.Fatal(r.Error)
	}
}

// stops ends the turn: the signal, and what the hook then asks for.
func (w *world) stops(folder, session string) string {
	w.t.Helper()
	w.h.Clock.Advance(time.Second)
	w.h.Signal(folder, session, decl.HookStop, nil)
	return w.shows(folder, session, decl.HookStop)
}

func (w *world) turnShows(folder, session string) string {
	w.t.Helper()
	w.speaks(folder, session)
	return w.stops(folder, session)
}

const three = "Nestbox inbox: 3 unclaimed\nweb/1: three\nweb/1: two\nweb/1: one"

func TestTheNoticeStandsAtTheEndOfEachTurnTheUserBegan(t *testing.T) {
	t.Parallel()
	w := noticing(t, noticeOn(""), "one", "two", "three")
	for _, s := range [][2]string{{"notes", "a"}, {"web", "s"}, {"notes", "a"}} {
		if got := w.turnShows(s[0], s[1]); got != three {
			t.Fatalf("%s: %q", s, got)
		}
	}
	if got := w.shows("notes", "a", decl.HookStop); got != "" {
		t.Errorf("a second end of the same turn shows it again: %q", got)
	}
	// What Claude is given is the same as without the notice.
	w.speaks("notes", "a")
	if got := w.turn("notes", "a"); got != "" {
		t.Errorf("Claude is given %q", got)
	}
	// Not in a turn that something else began.
	for _, prompt := range []string{"<cross-session-message from=\"x\">\nhello", "<task-notification>\n", question.DeliveryLine(1, "k3x"), question.Line(1, "k3x")} {
		w.stops("notes", "a")
		w.h.Signal("notes", "a", decl.HookUserPromptSubmit, map[string]string{"prompt": prompt})
		if got := w.stops("notes", "a"); got != "" {
			t.Errorf("after %q: %q", prompt, got)
		}
	}
	// Two are claimed, the last is marked read.
	for i, r := range w.list(inbox.ListArgs{}).Messages {
		if i < 2 {
			if _, e := w.tool("notes", "b", inbox.OpClaim, inbox.IDArgs{ID: r.ID}); e != nil {
				t.Fatal(e)
			}
		}
	}
	if got := w.turnShows("notes", "a"); got != "Nestbox inbox: 1 unclaimed\nweb/1: three" {
		t.Errorf("one is left: %q", got)
	}
	w.h.Call(coretest.Terminal(), false, inbox.OpMark, inbox.MarkArgs{ID: w.list(inbox.ListArgs{Unclaimed: true}).Messages[0].ID, State: "read"})
	if got := w.turnShows("notes", "a"); got != "" {
		t.Errorf("none is left: %q", got)
	}
}

func TestNoNoticeInATurnInWhichTheInboxWasLookedAt(t *testing.T) {
	t.Parallel()
	w := noticing(t, noticeOn(""), "one")
	id := w.list(inbox.ListArgs{}).Messages[0].ID
	command := coretest.Terminal()
	command.RunFolder, command.RunSession = "notes", "a"
	for what, look := range map[string]func(){
		"listed":              func() { _, _ = w.tool("notes", "a", inbox.OpList, inbox.ListArgs{}) },
		"read":                func() { _, _ = w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: id}) },
		"listed by a command": func() { w.h.Call(command, false, inbox.OpList, inbox.ListArgs{}) },
	} {
		w.speaks("notes", "a")
		look()
		if got := w.stops("notes", "a"); got != "" {
			t.Errorf("%s: %q", what, got)
		}
		if got := w.turnShows("notes", "b"); got == "" {
			t.Errorf("%s: another session is not told", what)
		}
		if got := w.turnShows("notes", "a"); got == "" {
			t.Errorf("%s: nor the next turn", what)
		}
	}
}

func TestNoNoticeInASessionThatIsNotAServicesOrNotShown(t *testing.T) {
	t.Parallel()
	w := noticing(t, noticeOn(""), "one")
	var r claudeways.NoticeReply
	hand := w.h.Call(coretest.HandHookOf("pid:9", decl.HookStop), false, claudeways.OpNotice, claudeways.NoticeArgs{Event: decl.HookStop})
	if hand.OK && (hand.DecodeData(&r) != nil || r.Text != "") {
		t.Errorf("a session opened by hand: %+v", hand)
	}
	if term := w.h.Call(coretest.Terminal(), true, claudeways.OpNotice, claudeways.NoticeArgs{Event: decl.HookStop}); term.OK {
		t.Error("a terminal is answered")
	}
	w.c.Publish(facts.SetAccount("B"))
	w.c.Publish(facts.SetStartedUnder(ipc.Folder("notes"), "A"))
	w.h.Settle()
	if got := w.turnShows("notes", "a"); got != "" {
		t.Errorf("a folder under another account: %q", got)
	}
	if got := w.turnShows("web", "s"); got == "" {
		t.Error("the other folder is told")
	}
}

func TestTheNoticeOfTheInboxAndThatOfEventsAreEachTheirOwn(t *testing.T) {
	t.Parallel()
	w := noticing(t, eventsOn, "one")
	w.c.Emit(codeAction, events.Occurrence{Folder: "web", What: "Something is wrong.", ToDo: "Do it."})
	w.h.Settle()
	const event = "Nestbox events: 1 open\ntest_action: web: Something is wrong"
	if got := w.turnShows("notes", "a"); got != event {
		t.Errorf("the inbox's is off: %q", got)
	}
	w.settings(w.h.Layout.HostSettings, eventsOn+noticeOn(""))
	if got := w.turnShows("notes", "a"); got != "Nestbox inbox: 1 unclaimed\nweb/1: one\n"+event {
		t.Errorf("both: %q", got)
	}
	// Each is left out where its own list was looked at.
	w.speaks("notes", "a")
	w.c.Notify(core.NotifyEventsListed, "a")
	w.h.Settle()
	if got := w.stops("notes", "a"); got != "Nestbox inbox: 1 unclaimed\nweb/1: one" {
		t.Errorf("the events were listed: %q", got)
	}
	w.speaks("notes", "a")
	_, _ = w.tool("notes", "a", inbox.OpList, inbox.ListArgs{})
	if got := w.stops("notes", "a"); got != event {
		t.Errorf("the inbox was listed: %q", got)
	}
	w.c.Resolve(codeAction, "web", "")
	w.h.Settle()
	if got := w.turnShows("notes", "a"); got != "Nestbox inbox: 1 unclaimed\nweb/1: one" {
		t.Errorf("closed: %q", got)
	}
}

// What was told counts by what the hook wrote, for each session, over a restart.
func TestWhatWasToldIsNotToldAgainBeforeItsTime(t *testing.T) {
	t.Parallel()
	w := noticing(t, noticeOn("repeat = \"once\"\n"), "one")
	w.speaks("notes", "a")
	w.h.Signal("notes", "a", decl.HookStop, nil)
	const one = "Nestbox inbox: 1 unclaimed\nweb/1: one"
	if got := w.asksNotice("notes", "a", decl.HookStop, "x"); got != one {
		t.Fatalf("%q", got)
	}
	if got := w.turnShows("notes", "a"); got != one { // no report came
		t.Errorf("one that was not written counts as told: %q", got)
	}
	w.h.Signal("notes", "a", "SessionStart", map[string]string{"source": "clear"})
	if got := w.turnShows("notes", "a"); got != "" {
		t.Errorf("told again: %q", got)
	}
	if got := w.turnShows("notes", "b"); got != one {
		t.Errorf("the other session: %q", got)
	}
	w.restart()
	for _, s := range []string{"a", "b"} {
		if got := w.turnShows("notes", s); got != "" {
			t.Errorf("told again to %s after a restart: %q", s, got)
		}
	}
	two := w.mustSend("s", "box/notes", "two")
	if got := w.turnShows("notes", "a"); got != "Nestbox inbox: 2 unclaimed\nweb/1: two\nweb/1: one" {
		t.Errorf("a new one: %q", got)
	}
	// Marked read and unread again it waits anew.
	w.h.Clock.Advance(time.Minute)
	for _, state := range []string{"read", "unread"} {
		w.h.Call(coretest.Terminal(), false, inbox.OpMark, inbox.MarkArgs{ID: two, State: state})
	}
	if got := w.turnShows("notes", "a"); got != "Nestbox inbox: 2 unclaimed\nweb/1: two\nweb/1: one" {
		t.Errorf("one that waits anew: %q", got)
	}
	w.settings(w.h.Layout.HostSettings, noticeOn("repeat = \"2h\"\n"))
	if got := w.turnShows("notes", "a"); got != "" {
		t.Errorf("before two hours: %q", got)
	}
	w.h.Clock.Advance(2 * time.Hour)
	if got := w.turnShows("notes", "a"); !strings.HasPrefix(got, "Nestbox inbox: 2 unclaimed") {
		t.Errorf("after two hours: %q", got)
	}
}

func TestAFormBelowTheAnswerStandsBelowTheFirstTextOfTheTurnAlone(t *testing.T) {
	t.Parallel()
	w := noticing(t, noticeOn("format = \"table\"\nrepeat = \"once\"\n"), "a | b\nc https://x.example/y")
	below := decl.HookMessageDisplay
	const table = "| Nestbox inbox | 1 unclaimed |\n| --- | --- |\n| web/1 | a \\| b c |"
	w.speaks("notes", "a")
	if got := w.shows("notes", "a", below); got != table {
		t.Fatalf("%q", got)
	}
	if got := w.shows("notes", "a", below) + w.stops("notes", "a"); got != "" {
		t.Errorf("in the same turn again: %q", got)
	}
	w.speaks("notes", "a")
	if got := w.shows("notes", "a", below) + w.stops("notes", "a"); got != "" {
		t.Errorf("in the next turn: %q", got)
	}
	// What comes after the first text waits for the next turn.
	w.speaks("notes", "a")
	w.shows("notes", "a", below)
	w.mustSend("s", "box/notes", "new")
	if got := w.shows("notes", "a", below); got != "" {
		t.Errorf("below the second text: %q", got)
	}
	w.stops("notes", "a")
	w.speaks("notes", "a")
	if got := w.shows("notes", "a", below); got != "| Nestbox inbox | 2 unclaimed |\n| --- | --- |\n| web/1 | new |\n| web/1 | a \\| b c |" {
		t.Errorf("the new one: %q", got)
	}
}

// Of a notice with a form of its own for what is new, one of the two is shown in a turn.
func TestTheFormForTheFirstTime(t *testing.T) {
	t.Parallel()
	w := noticing(t, noticeOn("first = \"quote\"\nformat = \"folded_line\"\n"), "one")
	below := decl.HookMessageDisplay
	w.speaks("notes", "a")
	if got := w.shows("notes", "a", below); got != "> **Nestbox inbox**: 1 unclaimed (web/1)" {
		t.Errorf("the first time: %q", got)
	}
	if got := w.stops("notes", "a"); got != "" {
		t.Errorf("at the end of the same turn: %q", got)
	}
	w.speaks("notes", "a")
	if got := w.shows("notes", "a", below); got != "" {
		t.Errorf("the second time below the answer: %q", got)
	}
	if got := w.stops("notes", "a"); got != "Nestbox inbox: 1 unclaimed (web/1)" {
		t.Errorf("the second time: %q", got)
	}
}

// Where something new comes between the first text and the end, the end has its own form.
func TestWhatComesDuringATurnDoesNotKeepTheNoticeBack(t *testing.T) {
	t.Parallel()
	w := noticing(t, noticeOn("first = \"quote\"\nformat = \"folded_line\"\n"), "one")
	w.speaks("notes", "a")
	w.shows("notes", "a", decl.HookMessageDisplay)
	w.stops("notes", "a")
	w.speaks("notes", "a")
	if got := w.shows("notes", "a", decl.HookMessageDisplay); got != "" {
		t.Fatalf("%q", got)
	}
	w.mustSend("s", "box/notes", "two")
	if got := w.stops("notes", "a"); got != "Nestbox inbox: 2 unclaimed (web/1)" {
		t.Errorf("%q", got)
	}
}

// What stands below an answer does not reach the app from a session that nestbox opened.
func TestASessionThatNestboxOpenedIsToldAtTheEndInEveryForm(t *testing.T) {
	t.Parallel()
	for more, want := range map[string]string{
		"format = \"table\"\n":                            "Nestbox inbox: 1 unclaimed (web/1)",
		"format = \"folded\"\nfirst = \"{count} left\"\n": "Nestbox inbox: 1 unclaimed (web/1)",
		"": "Nestbox inbox: 1 unclaimed\nweb/1: one",
	} {
		w := noticing(t, noticeOn(more), "one")
		w.speaks("notes", "a")
		ask := func(event string) string {
			c := coretest.HookOf("notes", "a", event)
			c.Background = true
			var s coredecl.SignalReply
			if w.h.Decode(w.h.Call(c, false, coredecl.OpSignal, coredecl.SignalArgs{Event: event}), &s); s.Tells != (event == decl.HookStop) {
				t.Errorf("%q: the signal of %s says %v", more, event, s.Tells)
			}
			var r claudeways.NoticeReply
			w.h.Decode(w.h.Call(c, false, claudeways.OpNotice, claudeways.NoticeArgs{Event: event, ID: event}), &r)
			return r.Text
		}
		if got := ask(decl.HookMessageDisplay); got != "" {
			t.Errorf("%q below an answer: %q", more, got)
		}
		if got := ask(decl.HookStop); got != want {
			t.Errorf("%q: %q, want %q", more, got, want)
		}
	}
	w := noticing(t, noticeOn("format = \"table\"\n"), "one") // in a service's session the end has nothing to ask for
	var s coredecl.SignalReply
	if w.h.Decode(w.h.Call(coretest.HookOf("notes", "a", decl.HookStop), false, coredecl.OpSignal, coredecl.SignalArgs{Event: decl.HookStop}), &s); s.Tells {
		t.Error("asked for at the end though it stands below the answer")
	}
}

// A turn that its service's end cut off has no end of its own.
func TestATurnWithoutAnEndKeepsNothingFromTheNext(t *testing.T) {
	t.Parallel()
	for source, told := range map[string]bool{"resume": true, "compact": false} {
		w := noticing(t, noticeOn(""), "one")
		w.speaks("notes", "a")
		_, _ = w.tool("notes", "a", inbox.OpList, inbox.ListArgs{})
		w.h.Signal("notes", "a", decl.HookSessionStart, map[string]string{"source": source})
		if got := w.turnShows("notes", "a"); (got != "") != told {
			t.Errorf("%s: %q", source, got)
		}
	}
}

func TestWhichMessagesAndWhereANoticeTells(t *testing.T) {
	t.Parallel()
	w := noticing(t, noticeOn("from = \"web/1\"\nfolders = [\"notes\"]\n"), "one")
	w.mustSend("a", "box/web", "from a")
	if got := w.turnShows("notes", "a"); got != "Nestbox inbox: 1 unclaimed\nweb/1: one" {
		t.Errorf("%q", got)
	}
	if got := w.turnShows("web", "s"); got != "" {
		t.Errorf("in another folder: %q", got)
	}
	w = newWorld(t, opt{settings: noticeOn("") + "[entry]\nsender_only = true\n", folders: folderOf("notes") + folderOf("web")})
	w.open("e", "entry", "1")
	w.open("s", "web", "1")
	w.mustSend("s", "box/notes", "secret words")
	if got := w.turnShows("entry", "e"); got != "Nestbox inbox: 1 unclaimed\nweb/1" {
		t.Errorf("an entry that sees senders alone: %q", got)
	}
}

// One put off in a session is counted with the others.
func TestWhatWasPutOffIsToldOf(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "defaults.deliver = [{way = \"ask_first\"}]\n"+noticeOn("format = \"folded_line\"\n"))
	id := w.mustSend("w1", "n1", "one")
	w.lineTaken("notes", "n1")
	w.box("notes", "n1")
	w.answer("notes", "n1", "Later")
	w.turnEnds("notes", "n1")
	if got := w.why(id); got != messaging.PutOff {
		t.Fatalf("not put off: %q", got)
	}
	w.mustSend("w1", "n1", "two")
	if got := w.turnShows("notes", "n1"); got != "Nestbox inbox: 2 unclaimed (web/1)" {
		t.Errorf("%q", got)
	}
}

// The hook asks at the end of a turn only where a notice is on there.
func TestTheEndOfATurnSaysWhetherThereCanBeANotice(t *testing.T) {
	t.Parallel()
	w := noticing(t, "", "one")
	says := func(folder, session, event string) bool {
		var r coredecl.SignalReply
		w.h.Decode(w.h.Call(coretest.HookOf(folder, session, event), false, coredecl.OpSignal, coredecl.SignalArgs{Event: event}), &r)
		return r.Tells
	}
	if says("notes", "a", decl.HookStop) {
		t.Error("while no notice is on")
	}
	w.settings(w.h.Layout.HostSettings, noticeOn("folders = \"notes\"\n"))
	if a, b, c := says("notes", "a", decl.HookStop), says("web", "s", decl.HookStop), says("notes", "a", decl.HookUserPromptSubmit); !a || b || c {
		t.Errorf("where it is on %v, elsewhere %v, at the start of a turn %v", a, b, c)
	}
}

// The report of a notice is none of a text with messages.
func TestTheReportOfANoticeMarksNoMessageRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: noticeOn(""), folders: notes(nextTurn)})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	w.mustSend("s", "box/web", "nobody's")
	id := w.mustSend("s", "box/notes/1", "for a")
	w.speaks("notes", "a") // its text has the message, and no report comes
	if got := w.stops("notes", "a"); got == "" {
		t.Fatal("no notice")
	}
	if got := w.state(id); got == "read" {
		t.Error("the report of the notice marked the message read")
	}
}

// The account in use is asked for as the turn begins, so that the end does not wait for it:
// only where there is something to tell.
func TestTheLoginIsReadAheadOfANotice(t *testing.T) {
	t.Parallel()
	w := noticing(t, "", "one")
	reads := 0
	w.c.Contribute(core.LoginReader(func(answer func()) { reads++; answer() }))
	begins := func() int {
		reads = 0
		w.h.Clock.Advance(time.Second)
		w.h.Signal("notes", "a", decl.HookUserPromptSubmit, map[string]string{"prompt": "go on"})
		w.c.Text(hooktext.Request{Event: decl.HookUserPromptSubmit, Folder: "notes", Session: "a"})
		n := reads
		w.stops("notes", "a")
		return n
	}
	if n := begins(); n != 0 {
		t.Errorf("%d reads while no notice is on", n)
	}
	w.settings(w.h.Layout.HostSettings, noticeOn("repeat = \"once\"\n"))
	if n := begins(); n != 1 {
		t.Errorf("%d reads with something to tell", n)
	}
	if n := begins(); n != 0 {
		t.Errorf("%d reads with nothing to tell", n)
	}
	// After a switch the account known is not that in use yet.
	w.mustSend("s", "box/notes", "two")
	w.c.Publish(facts.SetAccount("B"))
	w.c.Publish(facts.SetStartedUnder(ipc.Folder("notes"), "A"))
	w.h.Settle()
	if n := begins(); n != 1 {
		t.Errorf("%d reads in a folder that seems to be of another account", n)
	}
}

func TestWhatWasToldGoesWithItsMessage(t *testing.T) {
	t.Parallel()
	w := noticing(t, noticeOn("")+eventsOn, "one", "two")
	w.c.Emit(codeAction, events.Occurrence{Folder: "web", What: "Something is wrong."})
	w.h.Settle()
	w.turnShows("notes", "a")
	if n := w.told(); n != 3 {
		t.Fatalf("%d rows", n)
	}
	w.c.Resolve(codeAction, "web", "")
	w.h.Call(coretest.Terminal(), false, inbox.OpMark, inbox.MarkArgs{ID: w.list(inbox.ListArgs{}).Messages[0].ID, State: "read"})
	w.c.Notify(core.NotifySweep, sweepAt(w, 31*24*time.Hour))
	w.h.Settle()
	if n := w.told(); n != 1 {
		t.Errorf("%d rows after the sweep", n)
	}
}

// told is how many rows there are of what the sessions were told.
func (w *world) told() (n int) {
	w.t.Helper()
	if err := w.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM inbox_told WHERE way != ''`).Scan(&n)
	}); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// The prompt of a waiting line is heard before the end of the user's turn: the notice still
// stands at that end, and not at the end of nestbox's own turn.
func TestTheNoticeStandsAtTheEndOfItsTurnThoughTheNextOneIsHeardFirst(t *testing.T) {
	t.Parallel()
	w := noticing(t, noticeOn(""), "one")
	w.speaks("notes", "a")
	w.h.Clock.Advance(time.Second)
	ended := w.h.Clock.Now()
	w.h.Clock.Advance(60 * time.Millisecond)
	w.h.Signal("notes", "a", decl.HookUserPromptSubmit, map[string]string{"prompt": question.DeliveryLine(1, "k1")})
	w.signalAt("notes", "a", decl.HookStop, ended)
	if got := w.shows("notes", "a", decl.HookStop); got != "Nestbox inbox: 1 unclaimed\nweb/1: one" {
		t.Errorf("at the end of the user's turn: %q", got)
	}
	if got := w.stops("notes", "a"); got != "" {
		t.Errorf("at the end of nestbox's own: %q", got)
	}
	if got := w.turnShows("notes", "a"); got == "" {
		t.Error("nothing at the end of the user's next one")
	}
}

// The user's turn is interrupted, or fails, and that is heard after the prompt of the line that
// waited: nestbox's own turn takes nothing over from it, nor the user's next one.
func TestAnEndHeardLateThatShowsNothingLeavesNothingToTheNextTurn(t *testing.T) {
	t.Parallel()
	for _, how := range []string{decl.HookInterrupt, decl.HookStopFailure} {
		w := noticing(t, noticeOn(""), "one")
		w.speaks("notes", "a")
		w.h.Clock.Advance(time.Second)
		ended := w.h.Clock.Now()
		w.h.Clock.Advance(60 * time.Millisecond)
		w.h.Signal("notes", "a", decl.HookUserPromptSubmit, map[string]string{"prompt": question.DeliveryLine(1, "k1")})
		w.signalAt("notes", "a", how, ended)
		if got := w.stops("notes", "a"); got != "" {
			t.Errorf("%s: at the end of nestbox's own turn: %q", how, got)
		}
		w.speaks("notes", "a")
		w.h.Clock.Advance(time.Second)
		ended = w.h.Clock.Now()
		w.h.Clock.Advance(60 * time.Millisecond)
		w.speaks("notes", "a")
		w.signalAt("notes", "a", how, ended)
		if got := w.stops("notes", "a"); got == "" {
			t.Errorf("%s: nothing at the end of the user's next turn", how)
		}
	}
}

// Other modules ask who began the turn that a session is in.
func TestATurnIsTheUsersWhereItBeganWithTheirPrompt(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	if core.UserBegan(w.c, "a") {
		t.Error("before any prompt")
	}
	for prompt, want := range map[string]bool{"hi": true, question.DeliveryLine(1, "k1"): false} {
		w.h.Signal("notes", "a", decl.HookUserPromptSubmit, map[string]string{"prompt": prompt})
		if core.UserBegan(w.c, "a") != want {
			t.Errorf("%q: %v", prompt, !want)
		}
	}
}
