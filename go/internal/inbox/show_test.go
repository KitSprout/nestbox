package inbox_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/coretest/claudeways"
	"nestbox/internal/decl"
	"nestbox/internal/inbox"
	"nestbox/internal/store"
)

// showing asks for what the user is shown above a text of Claude's, or with "" at the end of
// the turn, and has it reported where reports says so.
func (w *world) showing(folder, session, piece string, reports bool) claudeways.NoticeReply {
	w.t.Helper()
	event := decl.HookMessageDisplay
	if piece == "" {
		event = decl.HookStop
	}
	c := coretest.HookOf(folder, session, event)
	for _, s := range w.sessions {
		c.Background = c.Background || s.ID == session && s.Kind == "background"
	}
	id := fmt.Sprintf("%s-%d", event, w.h.Clock.Now().UnixNano())
	var r claudeways.NoticeReply
	w.h.Decode(w.h.Call(c, false, claudeways.OpNotice, claudeways.NoticeArgs{Event: event, ID: id, Piece: piece}), &r)
	if reports {
		if a := w.h.Call(c, false, claudeways.OpDelivered, claudeways.DeliveredArgs{Event: event, ID: id}); !a.OK {
			w.t.Fatalf("reported: %+v", a.Error)
		}
	}
	w.h.Advance(time.Second)
	return r
}

func (w *world) wantShown(when string, r claudeways.NoticeReply, bodies ...string) {
	w.t.Helper()
	ok := len(r.Messages) == len(bodies)
	for i := range r.Messages {
		ok = ok && strings.HasSuffix(r.Messages[i], bodies[i])
	}
	if !ok {
		w.t.Errorf("%s: shown %q, want %q", when, r.Messages, bodies)
	}
}

// comesIn brings what waits into notes/1 with the user's next turn there.
func (w *world) comesIn() {
	w.t.Helper()
	w.prompt("notes", "a", "hello")
	w.ack("notes", "a")
	w.h.Advance(time.Second)
}

func showWorld(t *testing.T) *world {
	w := talking(t, nextTurn)
	w.title("s", "web/1 Release notes")
	return w
}

func TestTheUserIsShownEachMessageOnceAboveTheNextText(t *testing.T) {
	t.Parallel()
	w := showWorld(t)
	first := w.mustSend("s", "box/notes/1", "the build is red", func(d *inbox.Draft) { d.Title, d.Labels = "The build", []string{"ci"} })
	w.mustSend("s", "box/notes/1", "and slow")
	at := w.h.Clock.Now().Local().Format("2006-01-02 15:04")
	w.comesIn()
	r := w.showing("notes", "a", claudeways.Only, false)
	w.wantShown("above the first text", r, "\n\nthe build is red", "\n\nand slow")
	if want := "\U0001F4EC Inbox (box)\nFrom: Release notes\n  web/1 · " + at + "\nTitle: The build\n#ci\n\nthe build is red"; r.Messages[0] != want {
		t.Errorf("shown\n%s\nwant\n%s", r.Messages[0], want)
	}
	w.wantShown("the hook did not say that it was written", w.showing("notes", "a", claudeways.First, true), "the build is red", "and slow")
	w.wantShown("then", w.showing("notes", "a", claudeways.Only, true))
	if w.state(first) != "read" {
		t.Error("that it was shown changed the message")
	}
	w.turnEnds("notes", "a")
	w.wantShown("at the end", w.showing("notes", "a", "", true))
}

// An answer names what it answers, by its title or by its first words.
func TestAnAnswerIsShownWithWhatItAnswers(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: folderOf("notes", nextTurn) + folderOf("web", nextTurn)})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	asks := []string{w.mustSend("a", "box/web/1", "when?", titled("The meeting")), w.mustSend("a", "box/web/1", "where is it?")}
	w.prompt("web", "s", "hello")
	w.ack("web", "s")
	for _, id := range asks {
		if _, err := w.tool("web", "s", "inbox_reply", map[string]any{"id": id, "text": "answer"}); err != nil {
			t.Fatal(err)
		}
	}
	w.comesIn()
	r := w.showing("notes", "a", claudeways.Only, true)
	if len(r.Messages) != 2 || !strings.Contains(r.Messages[0], "\nReply: The meeting\n") || !strings.Contains(r.Messages[1], "\nReply: where is it?\n") {
		t.Errorf("shown: %q", r.Messages)
	}
}

// What no text showed stands at the end of the turn; of a turn that was broken off nothing is
// shown any more, and nothing of one stands in the next.
func TestWhatNoTextShowedStandsAtTheEndOfTheTurn(t *testing.T) {
	t.Parallel()
	w := showWorld(t)
	w.mustSend("s", "box/notes/1", "one")
	w.comesIn()
	w.turnEnds("notes", "a")
	w.wantShown("at the end", w.showing("notes", "a", "", true), "\n\none")
	w.wantShown("once", w.showing("notes", "a", "", true))

	w.mustSend("s", "box/notes/1", "two")
	w.comesIn()
	w.endsBy("notes", "a", "Interrupt")
	w.wantShown("after a turn that was broken off", w.showing("notes", "a", "", true))
	w.mustSend("s", "box/notes/1", "three")
	w.comesIn()
	w.wantShown("in the next turn", w.showing("notes", "a", claudeways.Only, true), "\n\nthree")
}

func TestOneThatComesInWhileTheTurnRunsStandsAboveTheTextAfterIt(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.atWork()
	w.wantShown("before", w.showing("notes", "n1", claudeways.Only, true))
	w.mustSend("w1", "n1", "the build is red")
	w.wantShown("before Claude has it", w.showing("notes", "n1", claudeways.Only, true))
	w.given()
	w.wantShown("the last piece of a text", w.showing("notes", "n1", "last", true))
	w.wantShown("after it", w.showing("notes", "n1", claudeways.First, true), "\n\nthe build is red")
}

// A warden that starts again knows what was not shown yet, and shows nothing twice.
func TestARestartOfTheWardenShowsNothingTwice(t *testing.T) {
	t.Parallel()
	w := showWorld(t)
	w.mustSend("s", "box/notes/1", "one")
	w.comesIn()
	w.restart()
	w.wantShown("after a restart", w.showing("notes", "a", claudeways.Only, true), "\n\none")
	w.restart()
	w.wantShown("after another", w.showing("notes", "a", claudeways.Only, true))
	w.turnEnds("notes", "a")
	w.wantShown("at the end", w.showing("notes", "a", "", true))
}

func TestMoreThanAFewAreNamedInOneLine(t *testing.T) {
	t.Parallel()
	w := showWorld(t)
	for i := range 7 {
		w.mustSend("s", "box/notes/1", fmt.Sprintf("no. %d", i+1))
	}
	w.comesIn()
	r := w.showing("notes", "a", claudeways.Only, true)
	w.wantShown("the first ones", r, "no. 1", "no. 2", "no. 3", "no. 4", "no. 5")
	if r.More != "+2 more: ask Claude to show them, or run nestbox inbox --all" {
		t.Errorf("more: %q", r.More)
	}
	w.wantShown("all count as shown", w.showing("notes", "a", claudeways.Only, true))
}

// Of a message of which the session is told in one line, the user is shown the sender and the
// time.
func TestOfAMessageToldInOneLineTheContentIsNotShown(t *testing.T) {
	t.Parallel()
	w := talking(t, `{way = "next_turn", content = "one_line"}`)
	w.mustSend("s", "box/notes/1", "the build is red", titled("Secret"))
	w.comesIn()
	r := w.showing("notes", "a", claudeways.Only, true)
	if len(r.Messages) != 1 || strings.Contains(r.Messages[0], "Secret") || strings.Contains(r.Messages[0], "red") || !strings.Contains(r.Messages[0], "web/1") {
		t.Errorf("shown: %q", r.Messages)
	}
	w.wantShown("then", w.showing("notes", "a", claudeways.Only, true))
}

// One that the session read whole and answered before any text stays as short as the user has
// set it, and stands there once.
func TestAMessageToldInOneLineIsShownOnceAlsoWhereItWasReadAndAnswered(t *testing.T) {
	t.Parallel()
	w := talking(t, `{way = "next_turn", content = "one_line"}`)
	id := w.mustSend("s", "box/notes/1", "the build is red")
	w.comesIn()
	for _, tool := range []string{"inbox_read", "inbox_reply"} {
		args := map[string]any{"id": id}
		if tool == "inbox_reply" {
			args["text"] = "noted"
		}
		if _, e := w.tool("notes", "a", tool, args); e != nil {
			t.Fatal(e)
		}
	}
	if r := w.showing("notes", "a", claudeways.Only, true); len(r.Messages) != 1 || strings.Contains(r.Messages[0], "red") {
		t.Errorf("shown: %q", r.Messages)
	}
	w.wantShown("then", w.showing("notes", "a", claudeways.Only, true))
}

// The app does not take from a hook what stands above a text of a session that nestbox
// opened: there all stands at the end.
func TestInASessionThatNestboxOpenedTheMessagesStandAtTheEnd(t *testing.T) {
	t.Parallel()
	w := showWorld(t)
	for i := range w.sessions {
		if w.sessions[i].ID == "a" {
			w.sessions[i].Kind = "background"
		}
	}
	w.mustSend("s", "box/notes/1", "one")
	w.comesIn()
	w.wantShown("above a text", w.showing("notes", "a", claudeways.Only, true))
	w.turnEnds("notes", "a")
	w.wantShown("at the end", w.showing("notes", "a", "", true), "\n\none")
}

// Messages deleted before they were shown take no other's place.
func TestADeletedMessageTakesNoOthersPlace(t *testing.T) {
	t.Parallel()
	w := showWorld(t)
	var ids []string
	for i := range 6 {
		ids = append(ids, w.mustSend("s", "box/notes/1", fmt.Sprintf("no. %d", i+1)))
	}
	w.comesIn()
	for _, id := range ids[:5] {
		w.h.Confirm("", w.deletes(id))
	}
	r := w.showing("notes", "a", claudeways.Only, true)
	w.wantShown("what is left", r, "no. 6")
	if r.More != "" {
		t.Errorf("more: %q", r.More)
	}
}

// A message that the session answers or marks before it writes a text is shown all the same,
// above that text or at the end of the turn, whether the report that it has the message came
// before that or not.
func TestAMessageAnsweredBeforeAnyTextIsShownAllTheSame(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		late   bool // the report comes after the answer
		tool   string
		more   map[string]any
		at     string
		atOnce bool // nothing is reported at all
	}{
		"answered":                 {tool: "inbox_reply", more: map[string]any{"text": "noted"}, at: claudeways.Only},
		"marked":                   {tool: "inbox_mark", more: map[string]any{"state": "read"}, at: claudeways.Only},
		"at the end of the turn":   {tool: "inbox_reply", more: map[string]any{"text": "noted"}},
		"answered before a report": {late: true, tool: "inbox_reply", more: map[string]any{"text": "noted"}, at: claudeways.Only},
		"marked before one":        {late: true, tool: "inbox_mark", more: map[string]any{"state": "read"}, at: claudeways.Only},
		"without a report":         {late: true, atOnce: true, tool: "inbox_reply", more: map[string]any{"text": "noted"}, at: claudeways.Only},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := showWorld(t)
			id := w.mustSend("s", "box/notes/1", "the build is red")
			w.prompt("notes", "a", "hello")
			if !c.late {
				w.ack("notes", "a")
			}
			c.more["id"] = id
			if _, err := w.tool("notes", "a", c.tool, c.more); err != nil {
				t.Fatal(err)
			}
			if c.late && !c.atOnce {
				w.ack("notes", "a")
			}
			w.h.Advance(time.Second)
			if c.at == "" {
				w.turnEnds("notes", "a")
			}
			w.wantShown("then", w.showing("notes", "a", c.at, true), "\n\nthe build is red")
			w.wantShown("once", w.showing("notes", "a", c.at, true))
			if c.at != "" {
				w.turnEnds("notes", "a")
				w.wantShown("at the end", w.showing("notes", "a", "", true))
			}
			w.prompt("notes", "a", "and now?")
			w.wantShown("in the next turn", w.showing("notes", "a", claudeways.Only, true))
			if got := w.state(id); got != "read" && got != "answered" {
				t.Errorf("it is %s", got)
			}
			var left int
			if err := w.c.Tx(func(tx *store.Tx) error {
				return tx.QueryRow("SELECT count(*) FROM inbox_progress").Scan(&left)
			}); err != nil || left != 0 {
				t.Errorf("%d rows are left, %v", left, err)
			}
		})
	}
}

// A message to a group says so to the user and to Claude, one to nobody else does not.
func TestAMessageToAGroupNamesItWhereItComesIn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true, folders: folderOf("notes", nextTurn)})
	w.open("a", "notes", "1")
	x := w.sender("relay", people, "message", "reply")
	x.registers("person", "amy")
	x.sends("r-1", `{"text": "to all", "to": "notes/1", "from": "person:amy", "group": "The team", "title": "Lunch", "sender": {"title": "Amy"}}`)
	x.sends("r-2", `{"text": "to you", "to": "notes/1", "from": "person:amy"}`)
	given := w.turn("notes", "a")
	contains(t, given, ` · title: "Lunch" · group: "The team"]`)
	if n := strings.Count(given, "group:"); n != 1 {
		t.Errorf("%d groups are named: %s", n, given)
	}
	w.ack("notes", "a")
	r := w.showing("notes", "a", claudeways.Only, true)
	if len(r.Messages) != 2 || !strings.Contains(r.Messages[0], "\nGroup: The team\nTitle: Lunch\n") || strings.Contains(r.Messages[1], "Group:") {
		t.Errorf("shown: %q", r.Messages)
	}
}
