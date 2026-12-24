package inbox_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/inbox"
)

const subscribeMessages = "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [\"messages\"]\n" +
	"[[folder]]\nshort = \"web\"\npath = \"/w\"\n"

func TestAFolderMessageGoesInFullToTheFirstSessionToStartATurnAndIsNotClaimed(t *testing.T) {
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
	w := newWorld(t, opt{folders: subscribeMessages})
	w.open("s", "web", "1")
	w.mustSend("s", "notes", "x")
	if got := w.text("", "pid:99", "UserPromptSubmit"); got != "" {
		t.Fatalf("brought in: %q", got)
	}
}

func TestAnEventSubscriptionAtATurnBringsAnOpenActionEventOnceAndNotAClosedOne(t *testing.T) {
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
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("s", "web", "1")
	text, e := w.tool("notes", "a", inbox.OpSubscribe, inbox.SubscribeArgs{Items: []any{"direct"}})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, text, `["direct"]`)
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

func TestTheHooksReportComesFromTheHookProgramOnly(t *testing.T) {
	w := newWorld(t, opt{})
	r := w.h.Call(coretest.Terminal(), true, inbox.OpDelivered, inbox.DeliveredArgs{Event: "UserPromptSubmit"})
	if r.OK {
		t.Fatal("a terminal reported a delivery")
	}
}

func TestAtAStartTheMessagesStayWithinTheirShareAndTheCountOfTheRestIsAlwaysGiven(t *testing.T) {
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
