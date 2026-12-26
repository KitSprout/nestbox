package inbox_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/inbox"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

const subscribeMessages = "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [\"messages\"]\n" +
	"[[folder]]\nshort = \"web\"\npath = \"/w\"\n"

func TestAFolderMessageGoesInFullToTheFirstSessionToStartATurnAndIsNotClaimed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: subscribeMessages})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("s", "web", "1")
	r, err := w.send("s", "notes", "build the docs")
	if err != nil || r.Delivery != inbox.DeliverySubscribed {
		t.Fatalf("answer: %+v %v", r, err)
	}
	got := w.turn("notes", "a")
	contains(t, got, "[nestbox message "+r.ID+" from box/web/1 · type: request from a peer session]")
	contains(t, got, "build the docs")
	if other := w.turn("notes", "b"); other != "" {
		t.Fatalf("the second session got %q", other)
	}
	w.ack("notes", "a")
	row := w.read(r.ID)
	if row.State != "read" || row.ClaimedBy != "" || len(row.ReadBy) != 1 || row.ReadBy[0] != "a" {
		t.Fatalf("after delivery: %+v", row)
	}
	if w.turn("notes", "a") != "" || w.turn("notes", "b") != "" {
		t.Fatal("a read message was brought in again")
	}
}

func TestWithoutASubscriptionNothingIsBroughtInAndTheSenderIsToldItWaits(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	r, err := w.send("s", "notes", "hello")
	if err != nil || r.Delivery != inbox.DeliveryWaits {
		t.Fatalf("answer: %+v %v", r, err)
	}
	if got := w.turn("notes", "a") + w.text("notes", "a", "SessionStart"); got != "" {
		t.Fatalf("brought in: %q", got)
	}
	if l := w.list(inbox.ListArgs{Folder: "notes"}); len(ids(l)) != 1 || w.state(r.ID) != "unread" {
		t.Fatalf("the query: %v", ids(l))
	}
}

func TestAMessageTheHookDoesNotReportDeliveredIsUnreadAgainAfterTheWait(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: subscribeMessages})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "x")
	contains(t, w.turn("notes", "a"), id)
	w.h.Advance(29 * time.Second)
	if w.turn("notes", "b") != "" {
		t.Fatal("given twice while waiting for the report")
	}
	w.h.Advance(2 * time.Second)
	if w.state(id) != "unread" {
		t.Fatal("not unread")
	}
	contains(t, w.turn("notes", "b"), id)
	w.ack("notes", "b")
	if w.read(id).ReadBy[0] != "b" {
		t.Fatal("not read by b")
	}
}

func TestADirectSubscriptionTakesOnlyWhatIsSentToTheSessionItself(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [\"direct\"]\n" +
		"[[folder]]\nshort = \"web\"\npath = \"/w\"\n"})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("s", "web", "1")
	toA := w.mustSend("s", "box/notes/1", "for a")
	toB := w.mustSend("s", "b", "for b")
	folder := w.mustSend("s", "notes", "for the folder")
	got := w.turn("notes", "a")
	contains(t, got, toA)
	lacks(t, got, toB)
	lacks(t, got, folder)
	contains(t, w.turn("notes", "b"), toB)
}

func TestANoticeIsOneLineWithCountAndSendersOnceAndLeavesTheMessageUnread(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [{ kind = \"message\", do = \"notice\" }]\n" +
		"[[folder]]\nshort = \"web\"\npath = \"/w\"\n"})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "the secret plan")
	w.mustSend("s", "notes", "and more")
	got := w.turn("notes", "a")
	contains(t, got, "2 unread messages")
	contains(t, got, "box/web/1 x2")
	lacks(t, got, "secret")
	if strings.Count(got, "\n") != 0 {
		t.Fatalf("more than one line: %q", got)
	}
	w.ack("notes", "a")
	if w.state(id) != "unread" {
		t.Fatal("a notice marked it read")
	}
	if again := w.turn("notes", "a"); again != "" {
		t.Fatalf("the notice came again: %q", again)
	}
}

func TestASubscriptionAtStartBringsMessagesIntoANewSessionOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [{ kind = \"message\", when = \"start\" }]\n" +
		"[[folder]]\nshort = \"web\"\npath = \"/w\"\n"})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "x")
	if w.turn("notes", "a") != "" {
		t.Fatal("brought in at a turn")
	}
	contains(t, w.text("notes", "a", "SessionStart"), id)
}

func TestFromAndLabelNarrowATableAndAnEventCodeTakesNoMessage(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\n" +
		"subscribe = [{ from = \"web\", label = \"urgent\" }, { code = \"disk_low\" }]\n" +
		"[[folder]]\nshort = \"web\"\npath = \"/w\"\n[[folder]]\nshort = \"docs\"\npath = \"/d\"\n"})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	w.open("d", "docs", "1")
	urgent := func(d *inbox.Draft) { d.Labels = []string{"urgent"} }
	yes := w.mustSend("s", "notes", "1", urgent)
	noLabel := w.mustSend("s", "notes", "2")
	otherSender := w.mustSend("d", "notes", "3", urgent)
	got := w.turn("notes", "a")
	contains(t, got, yes)
	lacks(t, got, noLabel)
	lacks(t, got, otherSender)
}

func TestEachMessageIsCutAndTheTurnsTextBoundedTheRestCountedAndWaiting(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: subscribeMessages})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	var sent []string
	for i := 0; i < 8; i++ {
		sent = append(sent, w.mustSend("s", "notes", fmt.Sprintf("m%d ", i)+strings.Repeat("x", 3000)))
	}
	got := w.turn("notes", "a")
	if n := len([]rune(got)); n > 9000 {
		t.Fatalf("%d characters", n)
	}
	contains(t, got, "[cut; inbox_read")
	contains(t, got, " more message")
	w.ack("notes", "a")
	if w.state(sent[0]) != "read" || w.state(sent[7]) != "unread" {
		t.Fatalf("states %s %s", w.state(sent[0]), w.state(sent[7]))
	}
	contains(t, w.turn("notes", "a"), sent[7])
}

func TestTheEntryWithSenderOnlySeesSendersAndCountsUntilTheUserAsksAndOffTheMessage(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[defaults]\nsubscribe = [\"messages\"]\n[entry]\nsender_only = true\n"})
	w.open("e", "entry", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "entry", "XYZZY payload")
	got := w.turn("entry", "e")
	contains(t, got, "1 message, from box/web/1")
	lacks(t, got, "XYZZY")
	if w.state(id) != "unread" {
		t.Fatal("not unread")
	}
	if w.host("entry_sender_only") != true {
		t.Fatal("status does not show sender_only")
	}
	text, e := w.tool("entry", "e", inbox.OpRead, inbox.IDArgs{ID: id})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, text, "XYZZY payload")

	w.settings(w.h.Layout.HostSettings, "[defaults]\nsubscribe = [\"messages\"]\n")
	id2 := w.mustSend("s", "entry", "second content")
	contains(t, w.turn("entry", "e"), "second content")
	_ = id2
}

func TestTheEntryGetsMessagesForTheHostAndUntargetedOnesThatFallToIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[entry]\nsubscribe = [\"messages\"]\n"})
	w.open("e", "entry", "1")
	w.open("s", "web", "1")
	m1 := w.mustSend("s", "box", "for the host")
	m2 := w.mustSend("s", "", "for nobody")
	got := w.turn("entry", "e")
	contains(t, got, m1)
	contains(t, got, m2)
}

func TestNoTextIsBroughtIntoASessionOpenedByHand(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: subscribeMessages})
	w.open("s", "web", "1")
	w.mustSend("s", "notes", "x")
	if got := w.text("", "pid:99", "UserPromptSubmit"); got != "" {
		t.Fatalf("brought in: %q", got)
	}
}

func TestAnEventSubscriptionAtATurnBringsAnOpenActionEventOnceAndNotAClosedOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [{ kind = \"event\", code = \"test_action\" }]\n" +
		"[[folder]]\nshort = \"web\"\npath = \"/w\"\n"})
	w.open("a", "notes", "1")
	if w.turn("notes", "a") != "" {
		t.Fatal("text without an event")
	}
	w.c.Emit(codeAction, events.Occurrence{What: "Something needs you.", ToDo: "Look at it."})
	w.h.Settle()
	got := w.turn("notes", "a")
	contains(t, got, "Something needs you: look at it.")
	if w.turn("notes", "a") != "" {
		t.Fatal("the event came twice")
	}
	w.open("b", "notes", "2")
	w.c.Resolve(codeAction, "", "")
	w.h.Settle()
	if got := w.turn("notes", "b"); got != "" {
		t.Fatalf("a closed event: %q", got)
	}
}

func TestAnEventThatDidNotFitAtATurnIsStillBroughtInAtALaterTurn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\n" +
		"subscribe = [{ kind = \"event\", code = \"test_action\" }, { kind = \"message\", do = \"notice\" }]\n" +
		"[[folder]]\nshort = \"web\"\npath = \"/w\"\n"})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	// The event alone almost fills the turn's text; with the notice line it does not fit.
	w.c.Emit(codeAction, events.Occurrence{What: strings.Repeat("e", 8900), ToDo: "Look."})
	w.h.Settle()
	w.mustSend("s", "notes", "x")
	first := w.turn("notes", "a")
	contains(t, first, "nestbox inbox: 1 unread")
	lacks(t, first, "eeeeeeeeee")
	contains(t, w.turn("notes", "a"), "eeeeeeeeee")
}

func TestASessionsOwnSubscriptionAddsToItsFolderAndEndsWithIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("s", "web", "1")
	text, e := w.tool("notes", "a", inbox.OpSubscribe, inbox.SubscribeArgs{Items: []any{"direct"}})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, text, `["direct"]`)
	if err := w.c.Tx(func(tx *store.Tx) error {
		items, err := core.OwnSubscriptions(w.c, tx, "a")
		if len(items) != 1 || items[0] != "direct" {
			t.Errorf("the other modules read %v", items)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r, _ := w.send("s", "a", "to a")
	if r.Delivery != inbox.DeliverySubscribed {
		t.Fatalf("delivery %s", r.Delivery)
	}
	contains(t, w.turn("notes", "a"), r.ID)
	r2, _ := w.send("s", "b", "to b")
	if w.turn("notes", "b") != "" || r2.Delivery != inbox.DeliveryWaits {
		t.Fatal("b got a's subscription")
	}
	w.end("a")
	w.open("a2", "notes", "3")
	text, e = w.tool("notes", "a2", inbox.OpUnsubscribe, inbox.SubscribeArgs{})
	if e != nil || !strings.Contains(text, "[]") {
		t.Fatalf("%q %v", text, e)
	}
	r3, _ := w.send("s", "box/notes/1", "after the end")
	if r3.Delivery != inbox.DeliveryWaits {
		t.Fatal("the ended session's subscription still acts")
	}
	if _, e := w.tool("notes", "a2", inbox.OpSubscribe, inbox.SubscribeArgs{Items: []any{map[string]any{"to": "host"}}}); e == nil {
		t.Fatal("a reserved field was accepted")
	}
}

// A stop and start of the service ends the session and resumes it: what
// it subscribed to itself still acts.
func TestASessionsOwnSubscriptionOutlivesARestartOfItsService(t *testing.T) {
	t.Parallel()
	w := ownSubscriber(t)
	w.stop("a")
	if r, _ := w.send("s", "box/notes/1", "while it is stopped"); r.Delivery != inbox.DeliveryWaits {
		t.Fatalf("to a session that does not run: %s", r.Delivery)
	}
	w.h.Advance(3*time.Hour + 59*time.Minute)
	w.resume("a")
	r, _ := w.send("s", "a", "after the restart")
	if r.Delivery != inbox.DeliverySubscribed {
		t.Fatalf("delivery %s", r.Delivery)
	}
	text := w.turn("notes", "a")
	contains(t, text, r.ID)
	contains(t, text, "while it is stopped")
}

// Each session's items end by its own end: that of one leaves those of a
// running one and of one that ended later.
func TestTheEndOfOneSessionLeavesTheOwnSubscriptionsOfOthers(t *testing.T) {
	t.Parallel()
	w := ownSubscriber(t)
	for _, id := range []string{"b", "c"} {
		w.open(id, "notes", id)
		if _, e := w.tool("notes", id, inbox.OpSubscribe, inbox.SubscribeArgs{Items: []any{"direct"}}); e != nil {
			t.Fatal(e)
		}
	}
	w.stop("b")
	w.h.Advance(2 * time.Hour)
	w.stop("c")
	w.h.Advance(2 * time.Hour)
	w.resume("b")
	w.resume("c")
	for id, want := range map[string]string{"a": inbox.DeliverySubscribed, "b": inbox.DeliveryWaits, "c": inbox.DeliverySubscribed} {
		if r, err := w.send("s", id, "to "+id); err != nil || r.Delivery != want {
			t.Errorf("%s: %s %v, want %s", id, r.Delivery, err, want)
		}
	}
	w.stop("c")
	w.h.Advance(4 * time.Hour)
	w.resume("c")
	if r, _ := w.send("s", "c", "to c later"); r.Delivery != inbox.DeliveryWaits {
		t.Errorf("c after four hours: %s", r.Delivery)
	}
}

func TestASessionsOwnSubscriptionEndsWhenTheSessionCannotComeBack(t *testing.T) {
	t.Parallel()
	for name, over := range map[string]func(w *world){
		"four hours after its end": func(w *world) { w.stop("a"); w.h.Advance(4 * time.Hour) },
		"archived after its end":   func(w *world) { w.stop("a"); w.end("a") },
		"its folder removed after its end": func(w *world) {
			w.stop("a")
			w.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "notes"})
			w.h.Settle()
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := ownSubscriber(t)
			over(w)
			w.resume("a")
			if r, _ := w.send("s", "a", "x"); r.Delivery != inbox.DeliveryWaits {
				t.Fatalf("delivery %s", r.Delivery)
			}
		})
	}
}

// The warden judges by the session's record what ended while it was down.
func TestTheWardenKeepsAtItsStartOnlyTheOwnSubscriptionsOfSessionsThatCanComeBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		ago  time.Duration
		gone bool
		want string
	}{
		{time.Hour, false, inbox.DeliverySubscribed},
		{5 * time.Hour, false, inbox.DeliveryWaits},
		{time.Hour, true, inbox.DeliveryWaits},
	} {
		w := ownSubscriber(t)
		s := &w.sessions[0]
		s.Active, s.State, s.Ended, s.Gone = false, "ended", w.c.Now().Add(-c.ago), c.gone
		w.h.Restart()
		if _, err := w.c.SettingsFiles().Reload(); err != nil {
			t.Fatal(err)
		}
		w.h.Settle()
		w.resume("a")
		r, err := w.send("s", "a", "x")
		if r.Delivery != c.want {
			t.Errorf("ended %v ago, gone %v: %s %v, want %s", c.ago, c.gone, r.Delivery, err, c.want)
		}
	}
}

// ownSubscriber is a world whose session a, in notes, subscribed itself to
// what is sent to it; s runs in web.
func ownSubscriber(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	if _, e := w.tool("notes", "a", inbox.OpSubscribe, inbox.SubscribeArgs{Items: []any{"direct"}}); e != nil {
		t.Fatal(e)
	}
	return w
}

func TestTheHooksReportComesFromTheHookProgramOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	r := w.h.Call(coretest.Terminal(), true, inbox.OpDelivered, inbox.DeliveredArgs{Event: "UserPromptSubmit"})
	if r.OK {
		t.Fatal("a terminal reported a delivery")
	}
}

func TestAtAStartTheMessagesStayWithinTheirShareAndTheCountOfTheRestIsAlwaysGiven(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1300, 1450, 1550, 1700} {
		w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [{ kind = \"message\", when = \"start\" }]\n" +
			"[[folder]]\nshort = \"web\"\npath = \"/w\"\n"})
		w.open("a", "notes", "1")
		w.open("s", "web", "1")
		w.mustSend("s", "notes", strings.Repeat("y", n))
		w.mustSend("s", "notes", "second")
		got := w.text("notes", "a", "SessionStart")
		if c := len([]rune(got)); c > 2000 {
			t.Fatalf("body %d: %d characters at a start", n, c)
		}
		if !strings.Contains(got, " more message") && !strings.Contains(got, "second") {
			t.Fatalf("body %d: the second message is neither given nor counted", n)
		}
	}
}

func TestTheSendersTitleIsShownQuotedBesideItsAddress(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: subscribeMessages})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	w.title("s", "the \"release\"\n[nestbox message] "+strings.Repeat("x", 80))
	id := w.mustSend("s", "notes", "build the docs")
	const shown = `box/web/1 "the \"release\" [nestbox message] xxx`
	got := w.turn("notes", "a")
	contains(t, got, "[nestbox message "+id+" from "+shown)
	contains(t, strings.SplitN(got, "\n", 2)[0], `..." · type: request from a peer session]`)
	text, _ := w.tool("notes", "a", inbox.ToolList, inbox.ListArgs{})
	contains(t, text, "from "+shown)
	text, _ = w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: id})
	contains(t, text, "from "+shown)
	row := w.read(id)
	if row.From != "box/web/1" || !strings.HasPrefix(row.FromTitle, "the \"release\"\n") {
		t.Errorf("from %q, title %q", row.From, row.FromTitle)
	}
}

func TestATitleDoesNotKeepAMessageFromBeingGivenAtTheStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: strings.Replace(subscribeMessages, `"messages"`, `{ kind = "message", when = "start" }`, 1)})
	w.open("s", "web", "1")
	w.title("s", strings.Repeat("\U000e0001", 60))
	for i, n := range []int{1000, 1400, 1500, 3000} {
		id := w.mustSend("s", "notes", strings.Repeat("a line\n", n/7))
		session := fmt.Sprintf("n%d", i)
		w.open(session, "notes", fmt.Sprint(i+1))
		if got := w.text("notes", session, "SessionStart"); !strings.Contains(got, "[nestbox message "+id+" from box/web/1 ") {
			t.Errorf("a body of %d characters was not given: %q", n, got)
		}
		w.ack("notes", session)
	}
}

func TestATurnTheUserDidNotStartBringsNothingInAndTheUsersNextOneDoes(t *testing.T) {
	t.Parallel()
	for name, prompt := range map[string]string{
		"a subagent's report":        "<agent-message from=\"a1\">\n[Subagent hand-back] done\n</agent-message>",
		"the end of background work": "<task-notification>\n<task-id>b1</task-id>\n</task-notification>",
		"another session's message":  "<cross-session-message from=\"x\">\nhello\n</cross-session-message>",
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [\"messages\", " +
				"{ from = \"docs\", do = \"notice\" }, { kind = \"event\", code = \"test_action\" }]\n" +
				"[[folder]]\nshort = \"web\"\npath = \"/w\"\n"})
			w.open("a", "notes", "1")
			w.open("s", "web", "1")
			id := w.mustSend("s", "notes", "build the docs")
			w.c.Emit(codeAction, events.Occurrence{What: "Something needs you.", ToDo: "Look at it."})
			w.h.Settle()
			if got := w.prompt("notes", "a", prompt); got != "" {
				t.Fatalf("brought in with nobody there: %q", got)
			}
			if w.state(id) != "unread" {
				t.Fatalf("the message is %s", w.state(id))
			}
			got := w.prompt("notes", "a", "go on")
			contains(t, got, "build the docs")
			contains(t, got, "Something needs you: look at it.")
		})
	}
}

func TestANoticeWaitsForATurnOfTheUsers(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [{ kind = \"message\", do = \"notice\" }]\n" +
		"[[folder]]\nshort = \"web\"\npath = \"/w\"\n"})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	w.mustSend("s", "notes", "x")
	if got := w.prompt("notes", "a", "<task-notification>\n</task-notification>"); got != "" {
		t.Fatalf("a notice with nobody there: %q", got)
	}
	contains(t, w.prompt("notes", "a", "go on"), "1 unread message")
}

// timed is folders.toml with notes subscribing to its messages, those of web
// held to a time of day in hours from now, and web.
func timed(w *world, more string) string {
	clock := w.h.Clock.Now().Add(2 * time.Hour).In(time.Local).Format("15:04")
	return "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [\"messages\", { from = \"web\", at = [\"" + clock + "\"]" + more + " }]\n" +
		"[[folder]]\nshort = \"web\"\npath = \"/w\"\n[[folder]]\nshort = \"docs\"\npath = \"/d\"\n"
}

func TestAMessageHeldToATimeOfDayComesInAtTheFirstTurnAfterIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.settings(w.h.Layout.FolderSettings, timed(w, ""))
	w.open("a", "notes", "1")
	w.open("own", "notes", "2")
	w.open("s", "web", "1")
	w.open("d", "docs", "1")
	if _, err := w.tool("notes", "own", inbox.OpSubscribe, inbox.SubscribeArgs{Items: []any{"messages"}}); err != nil {
		t.Fatal(err)
	}
	r, err := w.send("s", "notes", "from web")
	if err != nil || r.Delivery != inbox.DeliverySubscribed || r.Next == nil || r.Next.What != extension.NextAfter ||
		!r.Next.At.Equal(w.h.Clock.Now().Add(2*time.Hour)) {
		t.Fatalf("the answer: %+v %+v %v", r, r.Next, err)
	}
	other := w.mustSend("d", "notes", "from docs")
	if got := w.next(r.ID); got != "after 2h0m0s" {
		t.Fatalf("next: %q", got)
	}
	w.h.Advance(time.Hour)
	got := w.turn("notes", "a")
	contains(t, got, other)
	lacks(t, got, r.ID)
	lacks(t, w.turn("notes", "own"), r.ID)
	w.h.Advance(59 * time.Minute)
	lacks(t, w.turn("notes", "a"), r.ID)
	w.h.Advance(time.Minute)
	if got := w.next(r.ID); got != extension.NextTurn {
		t.Fatalf("next, once due: %q", got)
	}
	contains(t, w.turn("notes", "a"), "from web")
}

func TestAHeldMessageComesInAtEachMatchingItemsMomentOnceDue(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.settings(w.h.Layout.FolderSettings, timed(w, ", when = \"start\""))
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "x")
	if got := w.turn("notes", "a") + w.text("notes", "a", "SessionStart"); got != "" {
		t.Fatalf("before the time: %q", got)
	}
	w.h.Advance(2 * time.Hour)
	contains(t, w.text("notes", "a", "SessionStart"), id)
	w.h.Advance(time.Minute) // the hook did not report it
	contains(t, w.turn("notes", "a"), id)
}

func TestAMessageWhoseValidityEndsBeforeItsTimeExpiresAndTheListSaysSo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.settings(w.h.Layout.FolderSettings, timed(w, ""))
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	soon := w.h.Clock.Now().Add(time.Hour)
	id := w.mustSend("s", "notes", "x", func(d *inbox.Draft) { d.ExpiresAt = soon })
	if got := w.next(id); got != "expires 1h0m0s" {
		t.Fatalf("next: %q", got)
	}
	s, err := w.tool("notes", "a", "inbox_list", inbox.ListArgs{})
	if err != nil {
		t.Fatal(err)
	}
	contains(t, s, "next: held back, and expires at "+textfmt.Time(soon, time.Local))
	w.h.Advance(time.Hour)
	if w.state(id) != "expired" {
		t.Fatalf("the message is %s", w.state(id))
	}
}

func TestAMessageHandedOverWaitsForTheTimeAfterTheHandOver(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.settings(w.h.Layout.FolderSettings, timed(w, ""))
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "docs", "x")
	w.h.Advance(3 * time.Hour)
	r := w.h.Call(coretest.Terminal(), true, inbox.OpReassign, inbox.ReassignArgs{ID: id, To: "notes"})
	var out inbox.WriteReply
	w.h.Decode(r, &out)
	if out.Next == nil || out.Next.What != extension.NextAfter || !out.Next.At.Equal(w.h.Clock.Now().Add(23*time.Hour)) {
		t.Fatalf("handed over after today's time: %+v %+v", out, out.Next)
	}
	if got := w.turn("notes", "a"); got != "" {
		t.Fatalf("brought in: %q", got)
	}
	// A claim that returns is no new arrival.
	if _, err := w.tool("notes", "a", inbox.OpClaim, inbox.IDArgs{ID: id}); err != nil {
		t.Fatal(err)
	}
	w.h.Advance(24 * time.Hour)
	w.end("a")
	w.open("b", "notes", "2")
	contains(t, w.turn("notes", "b"), id)
}

func TestTheAnswerToAHandOverSaysUntilWhenTheMessageIsHeld(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.settings(w.h.Layout.FolderSettings, timed(w, ""))
	w.open("s", "web", "1")
	id := w.mustSend("s", "web", "x")
	s, err := w.tool("web", "s", inbox.OpReassign, inbox.ReassignArgs{ID: id, To: "notes"})
	if err != nil {
		t.Fatal(err)
	}
	contains(t, s, "next: held back until "+textfmt.Time(w.h.Clock.Now().Add(2*time.Hour), time.Local))
}

func TestTheStepShownIsOfASessionThatIsOpen(t *testing.T) {
	t.Parallel()
	const web = "[[folder]]\nshort = \"web\"\npath = \"/w\"\n"
	notes := func(items string) string {
		return "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = " + items + "\n" + web
	}
	clock := func(w *world) string { return w.h.Clock.Now().Add(2 * time.Hour).In(time.Local).Format("15:04") }
	own := func(w *world, item any) {
		t.Helper()
		if _, err := w.tool("notes", "a", inbox.OpSubscribe, inbox.SubscribeArgs{Items: []any{item}}); err != nil {
			t.Fatal(err)
		}
	}
	// The folder's list alone would bring it in at a turn, but its one open
	// session holds it.
	w := newWorld(t, opt{})
	w.settings(w.h.Layout.FolderSettings, notes(`["messages"]`))
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	own(w, map[string]any{"from": "web", "at": clock(w)})
	id := w.mustSend("s", "notes", "x")
	if got := w.next(id); got != "after 2h0m0s" {
		t.Errorf("one open session, which holds it: %q", got)
	}
	w.open("b", "notes", "2")
	if got := w.next(id); got != extension.NextTurn {
		t.Errorf("a second session, which does not: %q", got)
	}
	w.end("a")
	w.end("b")
	if got := w.next(id); got != extension.NextTurn {
		t.Errorf("no session open: %q", got)
	}

	// The folder's own time is sooner, but no open session goes by it alone.
	w = newWorld(t, opt{})
	w.settings(w.h.Layout.FolderSettings, notes(`[{ kind = "message", at = "`+w.h.Clock.Now().Add(time.Hour).In(time.Local).Format("15:04")+`" }]`))
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	own(w, map[string]any{"from": "web", "at": clock(w)})
	if got := w.next(w.mustSend("s", "notes", "x")); got != "after 2h0m0s" {
		t.Errorf("two times: %q", got)
	}

	// A new session would take it at its start, before the time.
	w = newWorld(t, opt{})
	w.settings(w.h.Layout.FolderSettings, notes(`[{ kind = "message", when = "start" }]`))
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	own(w, map[string]any{"from": "web", "at": clock(w)})
	id = w.mustSend("s", "notes", "x")
	if got := w.next(id); got != extension.NextSession {
		t.Errorf("held in the open session, taken by a new one: %q", got)
	}
	own(w, "messages")
	if _, err := w.tool("notes", "a", inbox.OpUnsubscribe, inbox.SubscribeArgs{Items: []any{map[string]any{"from": "web", "at": clock(w)}}}); err != nil {
		t.Fatal(err)
	}
	if got := w.next(id); got != extension.NextTurn {
		t.Errorf("a session's own item brings it in sooner: %q", got)
	}
}

func TestAnEventIsHeldAtATurnByAnItemForAStartToo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	clock := w.h.Clock.Now().Add(2 * time.Hour).In(time.Local).Format("15:04")
	w.settings(w.h.Layout.FolderSettings, "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [{ kind = \"event\" }, "+
		"{ kind = \"event\", when = \"start\", at = \""+clock+"\" }]\n")
	w.open("a", "notes", "1")
	w.c.Emit(codeAction, events.Occurrence{What: "Something needs you.", ToDo: "Look at it."})
	w.h.Settle()
	if got := w.turn("notes", "a"); got != "" {
		t.Fatalf("before the time: %q", got)
	}
	w.h.Advance(2 * time.Hour)
	contains(t, w.turn("notes", "a"), "Something needs you")
}

func TestAnEventAtATurnWaitsForItsTimeOfDay(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	clock := w.h.Clock.Now().Add(2 * time.Hour).In(time.Local).Format("15:04")
	w.settings(w.h.Layout.FolderSettings, "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [{ kind = \"event\", at = \""+clock+"\" }]\n")
	w.open("a", "notes", "1")
	w.c.Emit(codeAction, events.Occurrence{What: "Something needs you.", ToDo: "Look at it."})
	w.h.Settle()
	if got := w.turn("notes", "a"); got != "" {
		t.Fatalf("before the time: %q", got)
	}
	w.h.Advance(2 * time.Hour)
	contains(t, w.turn("notes", "a"), "Something needs you")
}

func TestTheAnswerToATimedSubscriptionSaysWhenItsMessagesComeIn(t *testing.T) {
	t.Parallel()
	list := func(items string) string {
		return "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = " + items + "\n[[folder]]\nshort = \"web\"\npath = \"/w\"\n"
	}
	w := newWorld(t, opt{settings: "[defaults]\nsubscribe = [{ at = \"07:00\" }]\n"})
	for _, c := range []struct{ items, want string }{
		{`["messages"]`, ""},
		{`["messages", { from = "web", at = "18:00" }]`, "With at: held until 18:00, then brought in at your next turn there. Nothing asks at 18:00: inbox.waiting_notice_after is off."},
		{`[{ at = ["18:00", "09:00"] }]`, "With at: held until the next of 09:00 and 18:00, then brought in at your next turn there. Nothing asks then: inbox.waiting_notice_after is off."},
		{`[{ at = "18:00", when = "start" }]`, "With at: held until 18:00, then brought in at the start of the next new session."},
		{`[{ from = "web", at = "18:00" }, { from = "docs", at = "09:00" }]`,
			"With at: held until the item's time, then brought in at your next turn there. Nothing asks then: inbox.waiting_notice_after is off."},
		{`["messages", { from = "web", at = "18:00", when = "start" }]`,
			"With at: held until 18:00, then brought in at your next turn there or at the start of the next new session, whichever is first. Nothing asks at 18:00: inbox.waiting_notice_after is off."},
		{`["events", { from = "web", at = "18:00" }]`, "With at: held until 18:00, then brought in at your next turn there. Nothing asks at 18:00: inbox.waiting_notice_after is off."},
		{`[{ kind = "message", at = "18:00" }, { kind = "event", when = "start", at = "18:00" }]`,
			"With at: held until 18:00, then brought in at your next turn there or at the start of the next new session, as its item says. Nothing asks at 18:00: inbox.waiting_notice_after is off."},
	} {
		w.settings(w.h.Layout.FolderSettings, list(c.items))
		if got := w.c.SettingSays("folder.subscribe", "notes"); got != c.want {
			t.Errorf("%s: %q, want %q", c.items, got, c.want)
		}
	}
	if got := w.c.SettingSays("defaults.subscribe", ""); !strings.Contains(got, "until 07:00") {
		t.Errorf("the host default: %q", got)
	}
	if got := w.c.SettingSays("inbox.capacity", ""); got != "" {
		t.Errorf("another setting: %q", got)
	}
	w.open("a", "notes", "1")
	if s, err := w.tool("notes", "a", inbox.OpSubscribe, inbox.SubscribeArgs{Items: []any{map[string]any{"from": "web", "at": "18:00"}}}); err != nil ||
		!strings.HasSuffix(s, "held until 18:00, then brought in at the user's next turn. Nothing asks at 18:00: inbox.waiting_notice_after is off.") {
		t.Errorf("a session's own item: %q %v", s, err)
	}
	restart := inbox.SubscribeArgs{Items: []any{map[string]any{"from": "web", "at": "18:00", "when": "start"}}}
	if s, err := w.tool("notes", "a", inbox.OpUnsubscribe, inbox.SubscribeArgs{}); err != nil {
		t.Fatal(s, err)
	}
	w.settings(w.h.Layout.FolderSettings, list(`[]`))
	if s, err := w.tool("notes", "a", inbox.OpSubscribe, restart); err != nil ||
		!strings.HasSuffix(s, "held until 18:00, then brought in when this session starts again.") {
		t.Errorf("a session's own item at a start: %q %v", s, err)
	}
	w.settings(w.h.Layout.FolderSettings, list(`["messages"]`))
	if s, err := w.tool("notes", "a", inbox.OpSubscribe, restart); err != nil ||
		!strings.HasSuffix(s, "held until 18:00, then brought in at the user's next turn or when this session starts again, whichever is first. Nothing asks at 18:00: inbox.waiting_notice_after is off.") {
		t.Errorf("a session's own item beside its folder's: %q %v", s, err)
	}
}
