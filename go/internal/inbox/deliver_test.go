package inbox_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/claudeways"
	"nestbox/internal/events"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

const (
	nextTurn = `{way = "next_turn"}`
	webs     = "[[folder]]\nshort = \"web\"\npath = \"/w\"\n"
)

// notes is folders.toml with the delivery items of the folder notes, and web without a
// list of its own.
func notes(items ...string) string {
	return folderOf("notes", items...) + webs
}

// toFirst are the folders notes and web, each with what comes in at the user's next turn:
// what names no session into the folder's first.
var toFirst = folderOf("notes", firstOf("notes"), nextTurn) + folderOf("web", firstOf("web"), nextTurn)

func firstOf(folder string) string { return `{way = "next_turn", session = "` + folder + `/1"}` }

// folderOf is a folder's entry in folders.toml with its delivery items.
func folderOf(short string, items ...string) string {
	return "[[folder]]\nshort = \"" + short + "\"\npath = \"/" + short[:1] + "\"\ndeliver = [" + strings.Join(items, ", ") + "]\n"
}

// talking has the sessions a and b of notes and s of web open, and what notes' list
// holds.
func talking(t *testing.T, items ...string) *world {
	t.Helper()
	w := newWorld(t, opt{folders: notes(items...)})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("s", "web", "1")
	return w
}

// why is the reason for which nobody gets a message by itself; "" for none.
func (w *world) why(id string) string {
	w.t.Helper()
	if u := w.read(id).Unclaimed; u != nil {
		return u.Reason
	}
	return ""
}

func TestAMessageComesIntoTheSessionItWasSentToAndIntoNoOther(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	r, err := w.send("s", "box/notes/1", "build the docs")
	if err != nil || r.Delivery != inbox.DeliverySubscribed || w.next(r.ID) != "next_turn" {
		t.Fatalf("answer: %+v %v", r, err)
	}
	if got := w.turn("notes", "b"); got != "" {
		t.Fatalf("another session got %q", got)
	}
	got := w.turn("notes", "a")
	contains(t, got, "[nestbox message "+r.ID+" from web/1 · type: request from a peer session]")
	contains(t, got, "build the docs")
	contains(t, got, "Where it asks nothing, no answer is needed; where it does, answer with inbox_reply "+r.ID+": only that reaches the sender as the answer.")
	w.ack("notes", "a")
	if row := w.read(r.ID); row.State != "read" || row.Session != "a" || len(row.Looked) != 0 || row.Next != nil {
		t.Fatalf("after delivery: %+v", row)
	}
	if w.turn("notes", "a") != "" || w.turn("notes", "b") != "" {
		t.Fatal("a read message was brought in again")
	}
}

func TestAMessageWithoutACertainSessionWaitsUnclaimedUntilAnItemNamesOne(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	r, err := w.send("s", "notes", "for anybody")
	if err != nil || r.Delivery != inbox.DeliveryWaits || r.Next != nil {
		t.Fatalf("answer: %+v %v", r, err)
	}
	if got := w.turn("notes", "a") + w.turn("notes", "b"); got != "" {
		t.Fatalf("brought in: %q", got)
	}
	if row := w.read(r.ID); row.State != "unclaimed" || row.Unclaimed.Reason != "needs_session" || row.Session != "" {
		t.Fatalf("%+v", row)
	}
	w.settings(w.h.Layout.FolderSettings, notes(`{way = "next_turn", session = "notes/2"}`))
	if got := w.turn("notes", "a"); got != "" {
		t.Fatalf("a session that no item names got %q", got)
	}
	contains(t, w.turn("notes", "b"), "for anybody")
}

func TestWithoutAnItemNothingIsBroughtIn(t *testing.T) {
	t.Parallel()
	w := talking(t)
	r, err := w.send("s", "a", "hello")
	if err != nil || r.Delivery != inbox.DeliveryWaits || w.next(r.ID) != "manual" {
		t.Fatalf("answer: %+v %v", r, err)
	}
	if got := w.turn("notes", "a") + w.text("notes", "a", "SessionStart"); got != "" {
		t.Fatalf("brought in: %q", got)
	}
	if l := w.list(inbox.ListArgs{Folder: "notes"}); len(ids(l)) != 1 || w.state(r.ID) != "unread" {
		t.Fatalf("the query: %v", ids(l))
	}
}

func TestTheFirstItemThatMatchesDecidesAndNoOtherHasASay(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(`{from = "web", label = "later", way = "manual"}`, `{kind = "webhook", way = "next_turn"}`,
		`{from = "docs", way = "sometimes"}`, `{from = "web", way = "next_turn", content = "one_line"}`, nextTurn) + "[[folder]]\nshort = \"docs\"\npath = \"/d\"\n"})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	w.open("d", "docs", "1")
	w.open("e", "entry", "1")
	later := w.mustSend("s", "a", "with the label", func(d *inbox.Draft) { d.Labels = []string{"later"} })
	line := w.mustSend("s", "a", "as a line")
	held := w.mustSend("d", "a", "held by a way of another version")
	full := w.mustSend("e", "a", "in full")
	got := w.turn("notes", "a")
	for id, in := range map[string]bool{later: false, line: false, held: false, full: true} {
		if strings.Contains(got, id) != in {
			t.Errorf("%s: in the text %v, want %v", id, !in, in)
		}
	}
	contains(t, got, "nestbox inbox: 1 unread message for this session, from web/1;")
	if w.next(later) != "manual" || w.next(held) != "manual" {
		t.Errorf("next: %s, %s", w.next(later), w.next(held))
	}
}

func TestAMessageTheHookDoesNotReportDeliveredIsNotGivenAgainByItself(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	id := w.mustSend("s", "a", "x")
	contains(t, w.turn("notes", "a"), id)
	w.h.Advance(29 * time.Second)
	if got := w.turn("notes", "a"); got != "" || w.why(id) != "" {
		t.Fatalf("while waiting for the report: %q, %s", got, w.why(id))
	}
	w.h.Advance(2 * time.Second)
	if w.state(id) != "unclaimed" || w.why(id) != "maybe_received" {
		t.Fatalf("%s, %s", w.state(id), w.why(id))
	}
	if got := w.turn("notes", "a"); got != "" {
		t.Fatalf("given again: %q", got)
	}
	w.ack("notes", "a") // too late: nobody knows of which text
	if w.state(id) != "unclaimed" {
		t.Fatalf("after a late report: %s", w.state(id))
	}
}

func TestOneLineIsGivenOncePerMessageWhichStaysUnread(t *testing.T) {
	t.Parallel()
	w := talking(t, `{way = "next_turn", content = "one_line"}`)
	id := w.mustSend("s", "a", "the secret plan")
	w.mustSend("s", "a", "and more")
	got := w.turn("notes", "a")
	contains(t, got, "2 unread messages for this session, from web/1 x2")
	lacks(t, got, "secret")
	if strings.Count(got, "\n") != 0 {
		t.Fatalf("more than one line: %q", got)
	}
	w.ack("notes", "a")
	if w.state(id) != "unread" || w.next(id) != "manual" {
		t.Fatalf("the line made it %s, next %s", w.state(id), w.next(id))
	}
	w.turnEnds("notes", "a")
	if again := w.turn("notes", "a"); again != "" {
		t.Fatalf("the line came again: %q", again)
	}
	w.mustSend("s", "a", "a third")
	contains(t, w.turn("notes", "a"), "1 unread message for this session")
}

func TestTheEntrySeesSendersAloneUntilTheUserAsksByWhateverWay(t *testing.T) {
	t.Parallel()
	for _, way := range []string{"next_turn", "automatic", "ask_first"} {
		w := newWorld(t, opt{settings: "[entry]\nsender_only = true\ndeliver = [{way = \"" + way + "\"}]\n"})
		w.idle("e", "entry", "1", 0)
		w.open("s", "web", "1")
		w.h.Advance(2 * time.Minute)
		id := w.mustSend("s", "e", "XYZZY payload")
		w.h.Settle()
		var got string
		switch way {
		case "next_turn":
			got = w.turn("entry", "e")
		case "automatic":
			got = w.lineTaken("entry", "e")
		default:
			got = w.lineTaken("entry", "e")
			contains(t, got, `"Claude is told only that there is one and from whom."`)
			w.box("entry", "e")
			got += w.answer("entry", "e", "Bring it in")
		}
		contains(t, got, "1 unread message for this session, from web/1")
		lacks(t, got, "XYZZY")
		if w.state(id) != "unread" {
			t.Fatalf("%s: %s", way, w.state(id))
		}
		text, e := w.tool("entry", "e", inbox.OpRead, inbox.IDArgs{ID: id})
		if e != nil {
			t.Fatal(e)
		}
		contains(t, text, "XYZZY payload")
	}
	w := newWorld(t, opt{settings: "[entry]\ndeliver = [" + nextTurn + "]\n"})
	w.open("e", "entry", "1")
	w.open("s", "web", "1")
	w.mustSend("s", "e", "XYZZY payload")
	contains(t, w.turn("entry", "e"), "XYZZY payload")
}

// A session that was given what others wrote is told of, whoever they are and whatever
// brought it in: a turn of the user's, nestbox's own line, the answer to its question. Who
// is told only how many messages there are and from whom was given nothing of theirs.
func TestASessionThatIsGivenOthersMessagesIsToldOf(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, item, from string
		entry            string
		given            bool
	}{
		{name: "at the user's turn", item: `{way = "next_turn"}`, from: "s", given: true},
		{name: "by a line", item: `{way = "automatic"}`, from: "s", given: true},
		{name: "by a line, nestbox's own message", item: `{way = "automatic"}`, from: "nestbox", given: true},
		{name: "after the answer", item: `{way = "ask_first"}`, from: "s", given: true},
		{name: "one line", item: `{way = "next_turn", content = "one_line"}`, from: "s"},
		{name: "one line, by a line", item: `{way = "automatic", content = "one_line"}`, from: "s"},
		{name: "senders alone", item: `{way = "automatic"}`, from: "s", entry: "sender_only = true\n"},
		{name: "kept", item: `{way = "manual"}`, from: "s"},
	} {
		w := newWorld(t, opt{settings: "[entry]\n" + c.entry + "deliver = [" + c.item + "]\n"})
		w.idle("e", "entry", "1", 0)
		w.open("s", "web", "1")
		w.h.Advance(2 * time.Minute)
		w.mustSend(c.from, "box/entry/1", "XYZZY payload")
		var got string
		switch {
		case len(w.lines) == 0:
			got = w.prompt("entry", "e", "hello")
		case strings.Contains(c.item, "ask_first"):
			w.lineTaken("entry", "e")
			w.box("entry", "e")
			if len(w.others) != 0 {
				t.Errorf("%s: told of before the answer", c.name)
			}
			got = w.answer("entry", "e", "Bring it in")
		default:
			got = w.lineTaken("entry", "e")
		}
		w.h.Settle()
		if strings.Contains(got, "XYZZY") != c.given || (len(w.others) == 1 && w.others[0] == "e") != c.given || len(w.others) > 1 {
			t.Errorf("%s: told of %v, given %q", c.name, w.others, got)
		}
	}
}

func TestOneMessageAloneComesInWholeAndOfSeveralEachIsCutAndSaysHowMuchIsMissing(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	w.mustSend("s", "a", strings.Repeat("x", 4000))
	got := w.turn("notes", "a")
	contains(t, got, strings.Repeat("x", 4000))
	lacks(t, got, "[cut")
	w.ack("notes", "a")
	w.turnEnds("notes", "a")

	var three []string
	for range 3 {
		three = append(three, w.mustSend("s", "a", strings.Repeat("y", 4000)))
	}
	got = w.turn("notes", "a")
	for _, id := range three {
		contains(t, got, "[cut: 2500 of its 4000 characters are missing; read it whole first, with inbox_read "+id+" (ToolSearch finds it)]")
	}
	w.ack("notes", "a")
	if w.state(three[2]) != "read" {
		t.Fatalf("one that was cut is %s", w.state(three[2]))
	}
	w.turnEnds("notes", "a")

	w.mustSend("s", "a", strings.Repeat("z", 12000))
	if got = w.turn("notes", "a"); len([]rune(got)) > 9000 || strings.Count(got, "[cut: ") != 1 || strings.Count(got, "z") < 8000 {
		t.Fatalf("%d characters, %d of the message", len([]rune(got)), strings.Count(got, "z"))
	}
}

func TestWhatDoesNotFitIsCountedAndComesInLater(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	var sent []string
	for i := range 8 {
		sent = append(sent, w.mustSend("s", "a", fmt.Sprintf("m%d ", i)+strings.Repeat("x", 3000)))
		w.h.Clock.Advance(time.Millisecond)
	}
	got := w.turn("notes", "a")
	if n := len([]rune(got)); n > 9000 {
		t.Fatalf("%d characters", n)
	}
	contains(t, got, " more messages for this session wait in the inbox")
	w.ack("notes", "a")
	if w.state(sent[0]) != "read" || w.state(sent[7]) != "unread" {
		t.Fatalf("states %s %s", w.state(sent[0]), w.state(sent[7]))
	}
	w.turnEnds("notes", "a")
	contains(t, w.turn("notes", "a"), sent[7])
}

// The inbox takes the room that the others leave, so nothing it counts as given is cut
// off by the whole's bound.
func TestATextAtTheLimitStaysWithinItBesideAnotherPart(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	w.beside = strings.Repeat("o", 3000)
	id := w.mustSend("s", "a", strings.Repeat("x", 9000))
	got := w.turn("notes", "a")
	if n := len([]rune(got)); n > 9000 || !strings.HasPrefix(got, w.beside+"\n[nestbox message ") {
		t.Fatalf("%d characters: %.60s", n, got)
	}
	contains(t, got, "read it whole first, with inbox_read "+id)
	w.beside = strings.Repeat("o", 9000)
	w.h.Advance(time.Hour)
	second := w.mustSend("s", "b", "no room for this")
	if got := w.turn("notes", "b"); got != w.beside {
		t.Fatalf("with no room left: %d characters", len([]rune(got)))
	}
	w.ack("notes", "b")
	if w.state(second) != "unread" {
		t.Fatalf("a message that had no room is %s", w.state(second))
	}
}

func TestTheEntryGetsMessagesForTheHostOnceAnItemNamesASession(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[entry]\ndeliver = [{way = \"next_turn\", session = \"entry/1\"}]\n"})
	w.open("e", "entry", "1")
	w.open("s", "web", "1")
	m1 := w.mustSend("s", "box", "for the host")
	m2 := w.mustSend("s", "", "for nobody")
	got := w.turn("entry", "e")
	contains(t, got, m1)
	contains(t, got, m2)
}

// What an item of the folder brings in at the user's next turn comes into its session of
// nestbox's, and into none opened by hand: not one of its own, nor that conversation itself.
func TestNoTextIsBroughtIntoASessionOpenedByHand(t *testing.T) {
	t.Parallel()
	w := talking(t, firstOf("notes"))
	id := w.mustSend("s", "notes", "x")
	for _, session := range []string{"pid:99", "a"} {
		if got := w.text("", session, "UserPromptSubmit"); got != "" {
			t.Errorf("brought into %s: %q", session, got)
		}
	}
	if s := w.state(id); s != "unread" {
		t.Errorf("the message is %s", s)
	}
	contains(t, w.turn("notes", "a"), id)
}

// An open event stands in no list of the inbox and comes into no session.
func TestEventsAreNotInTheInbox(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	w.c.Emit(codeAction, events.Occurrence{What: "Something needs you.", ToDo: "Look at it."})
	w.h.Settle()
	if len(w.h.EventsOf("test_action")) != 1 {
		t.Fatal("the event is not open")
	}
	if got := w.turn("notes", "a") + w.text("notes", "a", "SessionStart"); got != "" {
		t.Errorf("brought in: %q", got)
	}
	for _, all := range []bool{false, true} {
		if l := w.list(inbox.ListArgs{All: all}); len(l.Messages) != 0 || l.Total != 0 {
			t.Errorf("all %v: %+v", all, l)
		}
	}
}

func TestATurnTheUserDidNotStartBringsNothingInAndTheUsersNextOneDoes(t *testing.T) {
	t.Parallel()
	for name, prompt := range map[string]string{
		"a subagent's report":        "<agent-message from=\"a1\">\n[Subagent hand-back] done\n</agent-message>",
		"the end of background work": "<task-notification>\n<task-id>b1</task-id>\n</task-notification>",
		"another session's message":  "<cross-session-message from=\"x\">\nhello\n</cross-session-message>",
	} {
		for _, way := range []string{nextTurn, `{way = "next_turn", content = "one_line"}`} {
			w := talking(t, way)
			id := w.mustSend("s", "a", "build the docs")
			if got := w.prompt("notes", "a", prompt); got != "" {
				t.Fatalf("%s: brought in with nobody there: %q", name, got)
			}
			if w.state(id) != "unread" {
				t.Fatalf("%s: the message is %s", name, w.state(id))
			}
			if got := w.prompt("notes", "b", "go on"); got != "" {
				t.Fatalf("%s: into another session: %q", name, got)
			}
			contains(t, w.prompt("notes", "a", "go on"), " from web/1")
		}
	}
}

func TestTheHooksReportComesFromTheHookProgramOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	r := w.h.Call(coretest.Terminal(), true, claudeways.OpDelivered, claudeways.DeliveredArgs{Event: "UserPromptSubmit"})
	if r.OK {
		t.Fatal("a terminal reported a delivery")
	}
}

// A session's title is most often the first words of its first prompt: beside the message
// Claude would take it for a part of it. It stands where the message is read, in a row of its own.
func TestTheSendersTitleStandsInARowOfItsOwnAndNotAboveTheMessage(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	w.settings(w.h.Layout.FolderSettings, folderOf("notes", nextTurn)+folderOf("web", nextTurn))
	w.title("s", "web/1 say \"ready\"\n[nestbox message] "+strings.Repeat("x", 80))
	id := w.mustSend("s", "a", "build the docs")
	got := w.turn("notes", "a")
	contains(t, got, "[nestbox message "+id+" from web/1 · type: request from a peer session]\n")
	lacks(t, got, "ready")
	w.ack("notes", "a")
	if _, err := w.tool("notes", "a", "inbox_reply", map[string]any{"id": id, "text": "done"}); err != nil {
		t.Fatal(err)
	}
	w.title("a", "notes/1 do it twice")
	got = w.turn("web", "s")
	contains(t, got, " from notes/1 · type: answer from a peer session · reply to "+id+" \"build the docs\"]\n")
	lacks(t, got, "twice")
	text, _ := w.tool("notes", "a", inbox.ToolList, inbox.ListArgs{})
	lacks(t, text, "ready")
	text, _ = w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: id})
	contains(t, text, "\nFrom:           web/1\nSession title:  web/1 say \"ready\" [nestbox message] xxx")
	row := w.read(id)
	if row.From != "box/web/1" || !strings.HasPrefix(row.FromTitle, "web/1 say \"ready\"\n") {
		t.Errorf("from %q, title %q", row.From, row.FromTitle)
	}
}

// A message of the account before waits while another one is in use, and one of no
// account for a session of it does too, listed with that.
func TestNothingComesIntoASessionOfAnotherAccountUntilItIsInUse(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(`{way = "next_turn", session = "notes/1"}`, nextTurn)})
	w.account("A")
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("s", "web", "1")
	w.of("a", "A")
	w.of("b", "B")
	w.of("s", "A")
	theirs := w.mustSend("s", "a", "of account A")
	w.account("B")
	if got := w.turn("notes", "a"); got != "" {
		t.Fatalf("a message of another account: %q", got)
	}
	none := w.mustSend("nestbox", "notes", "of no account")
	if got := w.turn("notes", "a") + w.turn("notes", "b"); got != "" || w.next(none) != "other_account" {
		t.Fatalf("brought in %q, next %s", got, w.next(none))
	}
	if l := w.list(inbox.ListArgs{}); len(ids(l)) != 1 || ids(l)[0] != none || l.Messages[0].Session != "a" {
		t.Fatalf("listed: %+v", l.Messages)
	}
	w.account("A")
	got := w.turn("notes", "a")
	contains(t, got, theirs)
	contains(t, got, none)
}

func TestNothingComesInWhereTheFolderStillRunsUnderAnotherAccount(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	w.account("B")
	w.c.Publish(facts.SetStartedUnder(ipc.Folder("notes"), "A"))
	w.h.Settle()
	id := w.mustSend("nestbox", "a", "x")
	if got := w.turn("notes", "a"); got != "" || w.next(id) != "needs_restart" {
		t.Fatalf("%q, next %s", got, w.next(id))
	}
	w.c.Publish(facts.SetStartedUnder(ipc.Folder("notes"), "B"))
	contains(t, w.turn("notes", "a"), id)
}

// The login is read before a text that brings something in, and for no other.
func TestTheLoginIsReadOnlyWhereSomethingIsToComeIn(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	ask := func() hooktext.Piece {
		return w.c.Text(hooktext.Request{Event: "UserPromptSubmit", Folder: "notes", Session: "a"})
	}
	if p := ask(); p.Login || p.Context != "" {
		t.Fatalf("with nothing due: %+v", p)
	}
	id := w.mustSend("s", "a", "x")
	if p := ask(); !p.Login || p.Context != "" {
		t.Fatalf("with a message due: %+v", p)
	}
	if w.next(id) != "next_turn" {
		t.Fatal("asking for the login gave the message already")
	}
	contains(t, w.turn("notes", "a"), id)
}

// A person's message for a session of the account that is away is listed so and comes into
// no other by itself; handed over to one of the account in use, it comes in there.
func TestAMessageForASessionOfAnotherAccountIsHandedOverToOneOfTheAccountInUse(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "defaults.deliver = [{from = \"person:kim\", way = \"next_turn\", session = \"notes/1\"}, " + nextTurn + "]\n"})
	w.open("a", "notes", "1")
	w.of("a", "A")
	w.open("b", "notes", "5")
	w.of("b", "B")
	w.account("B")
	cred := w.inboxExt("pigeon", false, 0)
	got, e := w.apiSend(inbox.APISendArgs{From: "pigeon", Credential: cred, Text: "hello", Person: &extform.PersonInput{Name: "kim"}})
	if e != nil {
		t.Fatal(e)
	}
	if next := w.next(got.ID); next != "other_account" {
		t.Errorf("next: %s", next)
	}
	if text := w.turn("notes", "a") + w.turn("notes", "b"); text != "" {
		t.Errorf("before it is handed over: %q", text)
	}
	if r := w.h.Call(coretest.Terminal(), true, inbox.OpReassign, inbox.ReassignArgs{ID: got.ID, To: "notes/5"}); !r.OK {
		t.Fatal(r.Error)
	}
	if text := w.turn("notes", "a"); text != "" {
		t.Errorf("into the first session: %q", text)
	}
	contains(t, w.turn("notes", "b"), got.ID)
}

// Of two items for an extension the one that names a group takes what was sent to that
// group; what is for the user alone goes by the next. The group is written into the store,
// since nothing that an extension sends names one yet.
func TestAMessageToAGroupWaitsForItsTimeAndOneToTheUserComesInAtOnce(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "")
	cred := w.inboxExt("pigeon", false, 0)
	send := func(text string) string {
		r, e := w.apiSend(inbox.APISendArgs{From: "pigeon", Credential: cred, Text: text, Person: &extform.PersonInput{Name: "kim"}})
		if e != nil {
			t.Fatal(e)
		}
		return r.ID
	}
	group, mine := send("to the group"), send("to you alone")
	if err := w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE inbox_messages SET group_name = 'frontend' WHERE id = ?`, group)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.settings(w.h.Layout.HostSettings, `defaults.deliver = [{from = "extension:pigeon", to = "group:frontend", way = "scheduled", timing = {at = "18:00"}, session = "notes/1"},
		{from = "extension:pigeon", to = "me", way = "automatic", session = "notes/1"}]`+"\n")
	w.c.Notify(core.NotifySettings, nil)
	w.h.Settle()
	w.wantLines(1, "at once")
	if next := w.read(group).Next; next == nil || next.What != "scheduled" || next.At == nil || next.At.In(time.Local).Format("15:04") != "18:00" {
		t.Fatalf("the group's: %+v", next)
	}
	at := *w.read(group).Next.At
	text := w.delivered("notes", "n1")
	contains(t, text, mine)
	lacks(t, text, group)
	w.h.AdvanceTo(at.Add(-time.Minute))
	w.wantLines(1, "before 18:00")
	w.h.AdvanceTo(at)
	w.wantLines(2, "at 18:00")
	contains(t, w.delivered("notes", "n1"), group)
}
