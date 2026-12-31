package inbox_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/store"
)

// account has the login in use be another account's, "" of none.
func (w *world) account(organization string) {
	w.c.Publish(facts.SetAccount(organization))
	w.h.Settle()
}

// of says which account a session was begun under.
func (w *world) of(session, organization string) {
	for i := range w.sessions {
		if w.sessions[i].ID == session {
			w.sessions[i].Organization = organization
		}
	}
}

func (w *world) claim(folder, session, id string) string {
	w.t.Helper()
	text, e := w.tool(folder, session, inbox.OpClaim, inbox.IDArgs{ID: id})
	if e != nil {
		w.t.Fatal(e)
	}
	return text
}

func TestAClaimGivesAMessageToOneSessionWhicheverItWasFor(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(nextTurn)})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("s", "web", "1")
	id := w.mustSend("s", "box/notes/2", "job")
	contains(t, w.claim("notes", "a", id), "job")
	if r := w.read(id); r.State != "read" || r.Session != "a" || r.SessionAddresses["a"] != "box/notes/1" {
		t.Fatalf("claimed: %+v", r)
	}
	if got := w.turn("notes", "b"); got != "" {
		t.Fatalf("the session it was for still gets it: %q", got)
	}
	// Another session has it only by the user's word, which marks it unread.
	if _, e := w.tool("notes", "b", inbox.OpClaim, inbox.IDArgs{ID: id}); e == nil ||
		!strings.Contains(e.Message, "was already given to notes/1") || !strings.Contains(e.Message, "mark it unread, then claim it") {
		t.Fatalf("a second claim: %v", e)
	}
	w.mark(id, "unread")
	w.claim("notes", "b", id)
	if r := w.read(id); r.Session != "b" {
		t.Fatalf("claimed anew: %+v", r)
	}
	// The one that has it claims it again for nothing.
	before := len(w.read(id).Steps)
	w.claim("notes", "b", id)
	if n := len(w.read(id).Steps); n != before {
		t.Errorf("%d steps, before %d", n, before)
	}
}

// A message is unread again, unclaimed, when its session is gone before the turn
// ended in which it was given it, however it was given; after the turn it stays
// read.
func TestAMessageWhoseSessionIsArchivedInItsTurnWaitsAgainUnclaimed(t *testing.T) {
	t.Parallel()
	for name, given := range map[string]func(w *world, id string){
		"claimed":     func(w *world, id string) { w.claim("notes", "a", id) },
		"read":        func(w *world, id string) { w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: id}) },
		"brought in ": func(w *world, id string) { w.prompt("notes", "a", "hello"); w.ack("notes", "a") },
	} {
		ends := []string{decl.HookUserPromptSubmit} // it comes into the turn
		if name == "claimed" {
			ends = []string{"", decl.HookStop}
		}
		for _, end := range ends {
			w := newWorld(t, opt{folders: toFirst})
			w.open("a", "notes", "1")
			w.open("b", "notes", "2")
			w.open("s", "web", "1")
			id := w.mustSend("s", "notes", "job")
			w.h.Signal("notes", "a", decl.HookUserPromptSubmit, map[string]string{"prompt": "hello"})
			given(w, id)
			if r := w.read(id); r.State != "read" || r.Session != "a" {
				t.Fatalf("%s: %+v", name, r)
			}
			w.h.Advance(time.Second)
			if end != "" {
				w.h.Signal("notes", "a", end, map[string]string{"prompt": "go on"})
			}
			w.end("a")
			r := w.read(id)
			if end == decl.HookStop {
				if r.State != "read" || r.Session != "a" {
					t.Errorf("%s, after %s: %s with %s", name, end, r.State, r.Session)
				}
				continue
			}
			if r.State != "unclaimed" || r.Session != "a" || r.Unclaimed == nil || r.Unclaimed.Reason != "broken_off" || r.Unclaimed.Session != "a" || r.Next != nil {
				t.Errorf("%s: %+v", name, r)
			}
			// It does not come in by itself, and is there for whoever asks.
			if got := w.turn("notes", "b"); got != "" {
				t.Errorf("%s: brought in again: %q", name, got)
			}
			if l := ids(w.list(inbox.ListArgs{})); len(l) != 1 || w.unclaimed() != 1 {
				t.Errorf("%s: list %v, status %v", name, l, w.host("inbox"))
			}
			if got, _ := w.tool("web", "s", "inbox_sent_status", messaging.StatusArgs{ID: id}); !strings.Contains(got, ": unread: the turn that had it ended early, so part of it may be done; the user can ask in its session (notes/1), or in another if that is archived\n") {
				t.Errorf("%s: the sender sees %q", name, got)
			}
			w.claim("notes", "b", id)
			if r := w.read(id); r.State != "read" || r.Session != "b" || r.Unclaimed != nil {
				t.Errorf("%s: claimed by another: %+v", name, r)
			}
		}
	}
}

// What a session answered is settled, and what the user marked since is theirs.
func TestAnAnsweredOrMarkedMessageIsNotBrokenOff(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	answered, marked, moved := w.mustSend("s", "notes/1", "one"), w.mustSend("s", "notes/1", "two"), w.mustSend("s", "notes/1", "three")
	for _, id := range []string{answered, marked, moved} {
		w.claim("notes", "a", id)
	}
	mustReply(t, w, "notes", "a", answered, "done")
	w.mark(marked, "unread")
	if _, err := w.m.Reassign(moved, "web/1", inbox.Source{}, true); err != nil {
		t.Fatal(err)
	}
	w.end("a")
	for id, want := range map[string]string{answered: "answered", marked: "session_gone", moved: "unread"} {
		if r := w.read(id); r.State != want && w.why(id) != want {
			t.Errorf("%s: %s, %+v, want %s", r.Body, r.State, r.Unclaimed, want)
		}
	}
}

// A service that restarts ends its sessions and resumes them: a message stays
// with its session as long as Claude Code can resume it, also over a restart of the
// warden.
func TestAMessageStaysWithASessionThatCanComeBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "job")
	w.claim("notes", "a", id)
	w.stop("a")
	w.h.Advance(3 * time.Hour)
	w.h.Restart()
	if r := w.read(id); r.State != "read" || r.Session != "a" {
		t.Fatalf("three hours after its end: %+v", r)
	}
	w.h.Advance(time.Hour + time.Second)
	if r := w.read(id); r.State != "unclaimed" {
		t.Fatalf("past the time: %+v", r)
	}
}

func TestAMessageOfASessionArchivedWhileTheWardenWasDownWaitsAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "job")
	w.claim("notes", "a", id)
	w.sessions[0].Active, w.sessions[0].Gone = false, true
	w.h.Restart()
	if r := w.read(id); r.State != "unclaimed" {
		t.Fatalf("after the restart: %+v", r)
	}
}

// Marked unread, a message waits as if it had just arrived: one line is given
// again, and a session that had it has it no more.
func TestAMessageMarkedUnreadWaitsAsIfItHadJustArrived(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(`{way = "next_turn", content = "one_line"}`)})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes/1", "job")
	contains(t, w.turn("notes", "a"), "1 unread message")
	w.ack("notes", "a")
	if got := w.turn("notes", "a"); got != "" {
		t.Fatalf("the line again: %q", got)
	}
	w.h.Advance(23 * time.Hour)
	w.claim("notes", "a", id)
	w.mark(id, "unread")
	if r := w.read(id); r.State != "unread" || r.Next == nil {
		t.Fatalf("marked: %+v", r)
	}
	contains(t, w.turn("notes", "a"), "1 unread message")
	w.ack("notes", "a")
	w.h.Advance(2 * time.Hour)
	if n := w.unclaimed(); n != 0 {
		t.Fatalf("its time did not begin anew: %v", n)
	}
	for _, state := range []string{"done", "skipped", "in_progress", "failed"} {
		if r := w.h.Call(coretest.Terminal(), false, inbox.OpMark, inbox.MarkArgs{ID: id, State: state}); r.OK || !strings.Contains(r.Error.Message, "marked read or unread") {
			t.Errorf("marked %s: %+v", state, r.Error)
		}
	}
}

// The messages of an account are there while it is in use, and wait while another
// is; what belongs to none is always there.
func TestAMessageIsThereWhileItsAccountIsInUse(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(`{from = "web", way = "next_turn", session = "notes/1"}`, `{way = "next_turn", session = "notes/2"}`)})
	w.account("A")
	w.open("s", "web", "1")
	w.of("s", "A")
	w.open("b", "notes", "2")
	w.of("b", "B")
	mine := w.mustSend("s", "notes", "of A")
	nobodys := w.mustSend("nestbox", "notes", "of none")
	w.account("B")
	if got := ids(w.list(inbox.ListArgs{All: true, Folder: "*"})); len(got) != 1 || got[0] != nobodys {
		t.Fatalf("listed under B: %v", got)
	}
	got := w.turn("notes", "b")
	contains(t, got, nobodys)
	lacks(t, got, mine)
	w.h.Advance(25 * time.Hour)
	if n := w.unclaimed(); n != 1 { // the one of none
		t.Errorf("counted under B: %v", n)
	}
	if lines := w.c.Impact("notes", core.ImpactDisable); len(lines) != 1 || !strings.HasPrefix(lines[0], "1 unread") {
		t.Errorf("counted for the folder: %q", lines)
	}
	for op, args := range map[string]any{inbox.OpRead: inbox.IDArgs{ID: mine}, inbox.OpClaim: inbox.IDArgs{ID: mine}, inbox.OpMark: inbox.MarkArgs{ID: mine, State: "read"},
		inbox.OpReassign: inbox.ReassignArgs{ID: mine, To: "web"}, "inbox_reply": messaging.ReplyArgs{ID: mine, Text: "x"}, "inbox_sent_status": messaging.StatusArgs{ID: mine}} {
		if _, e := w.tool("notes", "b", op, args); e == nil || e.Code != "not_found" || !strings.Contains(e.Message, "belongs to another account") {
			t.Errorf("%s: %+v", op, e)
		}
	}
	if r := w.h.Call(coretest.Terminal(), true, inbox.KindDelete, inbox.IDArgs{ID: mine}); r.OK || !strings.Contains(r.Error.Message, "belongs to another account") {
		t.Errorf("deleted: %+v", r.Error)
	}
	w.account("A")
	w.open("a2", "notes", "1")
	w.of("a2", "A")
	if r := w.read(mine); w.next(mine) != "next_turn" || r.Session != "a2" {
		t.Fatalf("back under A: %+v", r)
	}
	contains(t, w.turn("notes", "a2"), mine)
}

func TestASessionOfAnotherAccountIsNoTargetForASessionAndIsOneForAnExtension(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\ndeliver = [{way = \"next_turn\"}]\n[[folder]]\nshort = \"web\"\npath = \"/w\"\n"})
	w.account("A")
	w.open("a", "web", "1")
	w.of("a", "A")
	w.open("b", "notes", "1")
	w.of("b", "B")
	cred := w.install("ci", "data", "", "notes")
	if _, e := w.send2("web", "a", "box/notes/1", "x"); e == nil || !strings.Contains(e.Error(), "belongs to another account") {
		t.Errorf("a session writes to it: %v", e)
	}
	free := w.mustSend("nestbox", "web", "to hand over")
	if _, e := w.tool("web", "a", inbox.OpReassign, inbox.ReassignArgs{ID: free, To: "box/notes/1"}); e == nil || e.Code != "message_target_unknown" {
		t.Errorf("a session hands over to it: %v", e)
	}
	got, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, To: "box/notes/1", Text: "built"})
	if e != nil {
		t.Fatal(e)
	}
	if l := ids(w.list(inbox.ListArgs{Folder: "notes"})); len(l) != 0 {
		t.Errorf("listed under A: %v", l)
	}
	w.account("B")
	contains(t, w.turn("notes", "b"), got.ID)
}

// The answer to a session of an account that is not in use waits for it, also when
// the session ended meanwhile; that a session ended by the time alone breaks
// nothing off while its account is not in use.
func TestAnAnswerWaitsForTheAccountOfTheSessionThatAsked(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: toFirst})
	w.account("A")
	w.open("a", "notes", "1")
	w.of("a", "A")
	cred := w.takes("ci", []string{"message"})
	asked := idOf(t, first(w.sendTool("notes", "a", "extension:ci", "who?")))
	w.open("s", "web", "1")
	held := w.mustSend("nestbox", "notes", "in a turn")
	w.claim("notes", "a", held)
	w.account("B")
	w.open("b", "notes", "2")
	w.of("b", "B")
	w.stop("a")
	w.h.Advance(5 * time.Hour)
	back, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, ReplyTo: asked, Text: "amy"})
	if e != nil {
		t.Fatal(e)
	}
	lacks(t, w.turn("notes", "b"), back.ID)
	if l := ids(w.list(inbox.ListArgs{All: true, Folder: "*"})); len(l) != 1 || l[0] != held {
		t.Errorf("listed under B: %v", l)
	}
	if r := w.read(held); r.State != "read" {
		t.Errorf("broken off by the time alone: %+v", r)
	}
	w.account("A")
	if r := w.read(back.ID); r.Next != nil || w.why(back.ID) != "session_gone" {
		t.Errorf("under A: %+v", r)
	}
	if r := w.read(held); r.State != "unclaimed" {
		t.Errorf("its account is in use again: %+v", r)
	}
}

func first[T any](v string, _ T) string { return v }

func TestTheTextOfAFullInboxNamesTheMessagesOfAnotherAccount(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[inbox]\ncapacity = 2\n"})
	w.account("A")
	w.open("a", "web", "1")
	w.of("a", "A")
	w.mustSend("a", "notes", "one")
	w.mustSend("a", "notes", "two")
	_, e := w.send("a", "notes", "three")
	if e == nil || strings.Contains(e.Error(), "another account") {
		t.Fatalf("under A: %v", e)
	}
	w.account("B")
	w.open("b", "web", "2")
	w.of("b", "B")
	if _, e = w.send("b", "notes", "three"); e == nil || !strings.Contains(e.Error(), "2 of them belong to another account.") {
		t.Fatalf("under B: %v", e)
	}
	w.account("A")
	if l := ids(w.list(inbox.ListArgs{})); len(l) != 2 {
		t.Fatalf("held: %v", l)
	}
}

// Room is made with the messages whose retention began first: one whose retention
// began at a conversion, though it was read long before, goes after those.
func TestRoomIsMadeAndTheSweepGoesByWhenTheRetentionBegan(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[inbox]\ncapacity = 3\n"})
	w.open("a", "web", "1")
	var list []string
	for i := range 3 {
		list = append(list, w.mustSend("a", "notes", fmt.Sprint(i)))
		w.mark(list[i], "read")
		w.h.Advance(time.Hour)
	}
	began := func(id string, at time.Time) {
		if err := w.c.Tx(func(tx *store.Tx) error {
			_, err := tx.Exec(`UPDATE inbox_history SET ended_at = ? WHERE msg_id = ?`, at.UnixMilli(), id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	began(list[0], w.h.Clock.Now())
	w.mustSend("a", "notes", "3")
	if l := ids(w.list(inbox.ListArgs{All: true})); len(l) != 3 || strings.Contains(strings.Join(l, " "), list[1]) || !strings.Contains(strings.Join(l, " "), list[0]) {
		t.Fatalf("the second was to go: %v of %v", l, list)
	}
	began(list[0], w.h.Clock.Now().Add(time.Hour))
	w.c.Notify(core.NotifySweep, sweepAt(w, 720*time.Hour))
	w.h.Settle()
	if l := ids(w.list(inbox.ListArgs{All: true})); len(l) != 2 || !strings.Contains(strings.Join(l, " "), list[0]) {
		t.Fatalf("after the sweep: %v of %v", l, list)
	}
}

// The list goes by the account in use, so the login is read before it answers.
func TestTheListAndAReadWaitForTheLoginToBeRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.account("A")
	w.open("s", "web", "1")
	w.of("s", "A")
	id := w.mustSend("s", "notes", "of A")
	reads := 0
	w.c.Contribute(core.LoginReader(func(answer func()) {
		reads++
		w.c.Publish(facts.SetAccount("B"))
		answer()
	}))
	if l := ids(w.list(inbox.ListArgs{All: true})); len(l) != 0 || reads != 1 {
		t.Errorf("listed %v after %d reads", l, reads)
	}
	w.account("A")
	if r := w.h.Call(coretest.Terminal(), false, inbox.OpRead, inbox.IDArgs{ID: id}); r.OK || reads != 2 {
		t.Errorf("read after %d reads: %+v", reads, r)
	}
	w.account("A")
	if got, _ := w.tool("web", "s", "inbox_sent_status", messaging.StatusArgs{}); strings.Contains(got, id) || reads != 3 {
		t.Errorf("what was sent, after %d reads: %s", reads, got)
	}
}

// What nestbox tells an extension of a message has the message's first words, so it
// is shown with the message's account alone; it is handed over whatever the account.
func TestWhatAnExtensionIsToldOfAMessageBelongsToItsAccount(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(nextTurn)})
	w.account("A")
	w.open("a", "notes", "1")
	w.of("a", "A")
	cred := w.takes("ci", []string{"status"})
	got, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, To: "box/notes/1", Text: "secret of A"})
	if e != nil {
		t.Fatal(e)
	}
	w.claim("notes", "a", got.ID)
	w.h.Settle()
	if len(w.handed) != 1 || w.handed[0].Item.Former.State != "done" {
		t.Fatalf("handed over: %+v", w.handed)
	}
	w.account("B")
	item := w.handed[0].ID
	if l := asJSON(w.list(inbox.ListArgs{All: true, Folder: "*"})); strings.Contains(l, "secret") {
		t.Errorf("under B: %s", l)
	}
	if r := w.h.Call(coretest.Terminal(), false, inbox.OpRead, inbox.IDArgs{ID: item}); r.OK {
		t.Errorf("read under B: %+v", r)
	}
	w.account("A")
	if l := ids(w.list(inbox.ListArgs{All: true, Folder: "*"})); len(l) != 1 || !strings.Contains(w.read(item).Body, "secret of A") {
		t.Errorf("under A: %v", l)
	}
}

func TestAMessageInATurnIsNeitherClearedForRoomNorSwept(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[inbox]\ncapacity = 2\n"})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "job")
	w.claim("notes", "a", id)
	w.mustSend("s", "notes", "two")
	if _, err := w.send("s", "notes", "three"); err == nil {
		t.Error("room was made with the message of a turn that runs")
	}
	w.c.Notify(core.NotifySweep, sweepAt(w, 721*time.Hour))
	w.h.Settle()
	if s := w.state(id); s != "read" {
		t.Fatalf("after the sweep: %s", s)
	}
	w.h.Signal("notes", "a", decl.HookStop, nil) // its turn is over, so it makes room
	w.mustSend("s", "notes", "three")
}

// A session goes on under its account after another one is logged in: it is not
// given what belongs to that one.
func TestASessionOfTheAccountBeforeIsNotGivenTheMessagesOfTheOneInUse(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(`{way = "next_turn", session = "notes/2"}`)})
	w.open("a", "notes", "1")
	w.of("a", "A")
	w.open("s", "web", "1")
	w.of("s", "B")
	w.account("B")
	id := w.mustSend("s", "notes", "of B")
	if got := w.turn("notes", "a"); got != "" {
		t.Errorf("given to a session of A: %q", got)
	}
	w.open("b", "notes", "2")
	w.of("b", "B")
	contains(t, w.turn("notes", "b"), id)
}

func TestWhatTheUserMarkedReadStaysReadAndWhatIsBrokenOffStillExpires(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	marked := w.mustSend("s", "notes", "marked")
	w.claim("notes", "a", marked)
	short := func(d *inbox.Draft) { d.ExpiresAt = w.h.Clock.Now().Add(time.Hour) }
	broken, again := w.mustSend("s", "notes", "broken", short), w.mustSend("s", "notes", "again", short)
	w.claim("notes", "a", broken)
	w.claim("notes", "a", again)
	w.mark(marked, "read")
	w.mark(again, "unread")
	w.end("a")
	if s := w.state(marked); s != "read" {
		t.Errorf("marked read: %s", s)
	}
	if s := w.state(broken); s != "unclaimed" {
		t.Errorf("broken off: %s", s)
	}
	w.h.Advance(time.Hour)
	for _, id := range []string{broken, again} {
		if s := w.state(id); s != "expired" {
			t.Errorf("past its validity: %s", s)
		}
	}
}

// Between a text and the hook's report the message is that session's; what the user
// does with it meanwhile counts all the same.
func TestAMessageWhoseReportIsStillToCome(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: toFirst})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "job")
	contains(t, w.turn("notes", "a"), id)
	if _, e := w.tool("notes", "b", inbox.OpClaim, inbox.IDArgs{ID: id}); e == nil || !strings.Contains(e.Message, "just being given to another session") {
		t.Errorf("claimed meanwhile: %v", e)
	}
	if _, err := w.m.Reassign(id, "web", inbox.Source{}, true); err != nil {
		t.Fatal(err)
	}
	w.ack("notes", "a")
	if r := w.read(id); r.State != "unclaimed" || r.To != "box/web" {
		t.Errorf("handed over meanwhile: %s for %s", r.State, r.To)
	}
}

func TestAMessageHandedOverHasTheAccountOfItsNewReceiver(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.of("a", "A")
	w.account("A")
	id := w.mustSend("nestbox", "web", "x")
	seen := func(want bool, when string) {
		t.Helper()
		w.account("B")
		if got := len(ids(w.list(inbox.ListArgs{}))) == 1; got != want {
			t.Errorf("%s: shown under B: %v", when, got)
		}
		w.account("A")
	}
	for _, x := range []struct {
		to    string
		shown bool
	}{{"box/notes/1", false}, {"web", true}} {
		if _, err := w.m.Reassign(id, x.to, inbox.Source{}, true); err != nil {
			t.Fatal(err)
		}
		seen(x.shown, "for "+x.to)
	}
}

func TestAMessageTakenWhoseFolderWentIsUnclaimedAndNamesIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "web", "1")
	w.open("s", "notes", "1")
	id := w.mustSend("s", "web", "job")
	w.claim("web", "a", id)
	w.settings(w.h.Layout.FolderSettings, "[[folder]]\nshort = \"notes\"\npath = \"/n\"\n")
	w.end("a")
	w.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "web", Path: "/w"})
	w.h.Settle()
	if r := w.read(id); r.State != "unclaimed" || !r.TargetRemoved {
		t.Errorf("%+v", r)
	}
}

// A session opened by hand has no turns that nestbox knows, so no message is its own:
// what it reads it only looked at.
func TestASessionOpenedByHandOnlyLooksAtAMessage(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "x")
	raw, _ := json.Marshal(inbox.IDArgs{ID: id})
	if r := w.h.Call(coretest.HandToolOf("pid:7", "/x/notes"), false, coredecl.OpToolCall, coredecl.ToolCallArgs{Name: "inbox_read", Args: raw}); !r.OK {
		t.Fatal(r.Error)
	}
	w.h.Restart()
	if r := w.read(id); r.State != "unclaimed" || r.Session != "" || r.Unclaimed.Reason != "needs_session" || len(r.Looked) != 1 ||
		r.Looked[0].Session != "box/notes" {
		t.Errorf("%+v", r)
	}
}

func TestALookEndsWithAClaimAndRepliesOfAnotherAccountAreNotShown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	w.of("s", "A")
	id := w.mustSend("nestbox", "web", "x")
	w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: id})
	w.claim("notes", "a", id)
	if r := w.read(id); len(r.Looked) != 0 || r.Session != "a" {
		t.Errorf("claimed after a look: %+v", r)
	}
	if _, err := w.m.WriteReply(inbox.Draft{Source: w.source("s"), To: "web", Body: "of A", ReplyTo: id}); err != nil {
		t.Fatal(err)
	}
	if n := len(w.read(id).Replies); n != 1 {
		t.Fatalf("%d replies", n)
	}
	w.account("B")
	if r := w.read(id); len(r.Replies) != 0 {
		t.Errorf("under B: %+v", r.Replies)
	}
}

func TestWhatARemovedExtensionWasToBeToldIsDeleted(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.ends = func(handover.Task) extform.Outcome { return extform.Outcome{Reason: "offline"} }
	cred := w.takes("ci", []string{"status"})
	r, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, To: "notes", Text: "x"})
	if e != nil {
		t.Fatal(e)
	}
	w.mark(r.ID, "read")
	if l := w.ofKind("state"); len(l) != 1 {
		t.Fatalf("before: %v", l)
	}
	if err := coretest.RemoveExtension(w.c.Layout(), "ci"); err != nil {
		t.Fatal(err)
	}
	w.changed("ci")
	if l := ids(w.list(inbox.ListArgs{All: true})); len(l) != 1 || l[0] != r.ID || len(w.ofKind("state")) != 0 {
		t.Errorf("after: %v", l)
	}
}

// Whoever takes, marks or answers a message goes by the account in use, which is
// read first.
func TestWhatIsDoneWithAMessageWaitsForTheLoginToBeRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("s", "web", "1")
	w.of("s", "A")
	w.account("A")
	id := w.mustSend("s", "notes", "of A")
	w.c.Contribute(core.LoginReader(func(answer func()) {
		w.c.Publish(facts.SetAccount("B"))
		answer()
	}))
	w.open("b", "notes", "1")
	for op, args := range map[string]any{inbox.OpClaim: inbox.IDArgs{ID: id}, inbox.OpMark: inbox.MarkArgs{ID: id, State: "read"},
		inbox.OpReassign: inbox.ReassignArgs{ID: id, To: "web"}, "inbox_reply": messaging.ReplyArgs{ID: id, Text: "x"},
		"inbox_send": messaging.SendArgs{To: "box/web/1", Text: "x"}} {
		w.account("A")
		if _, e := w.tool("notes", "b", op, args); e == nil || !strings.Contains(e.Message, "another account") {
			t.Errorf("%s: %+v", op, e)
		}
	}
}

// Whoever or whatever changes a message's state, it is stored since when the message is in it.
func TestAMessageSaysSinceWhenItIsInItsState(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"message"})
	w.ends = func(handover.Task) extform.Outcome {
		return extform.Outcome{End: extform.Fault, Reason: "no token"}
	}
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "job", func(d *inbox.Draft) { d.ExpiresAt = w.h.Clock.Now().Add(5 * time.Hour) })
	item := w.mustSend("s", "extension:ci", "build")
	in := func(id, state string) {
		t.Helper()
		if r := w.read(id); r.State != state || !r.StateChangedAt.Equal(w.h.Clock.Now()) {
			t.Errorf("%s since %s, want %s since %s", r.State, r.StateChangedAt, state, w.h.Clock.Now())
		}
	}
	w.h.Advance(time.Minute)
	in(item, "failed")
	w.h.Advance(time.Hour)
	w.claim("notes", "a", id)
	in(id, "read")
	w.h.Advance(time.Hour)
	w.mark(id, "unread")
	in(id, "unclaimed")
	w.h.AdvanceTo(*w.read(id).ExpiresAt)
	in(id, "expired")
}

// What an extension is told of its own messages is in no list and no count until it failed,
// and takes nobody's room.
func TestWhatAnExtensionIsToldOfItsMessagesIsNoMessageOfTheInbox(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true, settings: "[inbox]\ncapacity = 2\n"})
	w.open("a", "notes", "1")
	x := w.sender("desk", "", "message", "state")
	end := extform.Later
	w.ends = func(handover.Task) extform.Outcome { return extform.Outcome{End: end, Reason: "no such number"} }
	own := x.sends("r-1", `{"text": "mine", "to": "notes", "source_msg_id": "m-1"}`).MessageID
	w.h.Settle()
	w.mark(own, "read")
	w.h.Settle()
	if n := len(w.items("unread")); n != 2 { // unclaimed, and read
		t.Fatalf("%d wait", n)
	}
	host := func() string { return asJSON(w.host("inbox")) }
	if l := w.list(inbox.ListArgs{All: true}); !slices.Equal(ids(l), []string{own}) || l.Total != 1 || !strings.Contains(host(), `"unread":0`) || !strings.Contains(host(), `"failed":0`) {
		t.Errorf("listed while they wait: %+v, %s", l, host())
	}
	// One message is there, and there is room for another, though four are stored.
	w.mustSend("a", "web", "for this there is room")
	w.mustSend("a", "web", "and for this, as the first has ended")
	if n := len(w.h.EventsOf("inbox_full")); n != 0 {
		t.Errorf("the inbox is full, %d times", n)
	}
	if n := len(w.items("unread")); n != 2 {
		t.Errorf("%d wait still", n)
	}
	if _, err := w.send("a", "web", "for this there is none"); err == nil {
		t.Error("two wait, and a third was taken")
	}
	end = extform.Fault
	w.h.Advance(time.Hour)
	l := w.list(inbox.ListArgs{State: "failed"})
	if len(l.Messages) != 2 || l.Messages[0].Kind != "state" || !strings.Contains(host(), `"failed":2`) {
		t.Errorf("failed: %+v, %s", l, host())
	}
}

// Where the inbox is full, a message that ended makes room, and not what an extension was told
// before; nor does the refusal count that among the messages of another account.
func TestWhatAnExtensionWasToldMakesNoRoom(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true, settings: "[inbox]\ncapacity = 2\n"})
	w.open("a", "notes", "1")
	x := w.sender("desk", "", "message", "state")
	own := x.sends("r-1", `{"text": "mine", "to": "notes", "source_msg_id": "m-1"}`).MessageID
	w.h.Advance(time.Minute) // it is told that nobody has it
	told := w.ofKind("state")
	if len(told) != 1 || told[0].State != "read" {
		t.Fatalf("told: %+v", told)
	}
	w.mark(own, "read")
	w.mustSend("a", "web", "one")
	w.mustSend("a", "web", "two")
	if r := w.h.Call(coretest.Terminal(), false, inbox.OpRead, inbox.IDArgs{ID: own}); r.OK {
		t.Error("the message that ended is still there")
	}
	if l := w.ofKind("state"); !slices.ContainsFunc(l, func(r inbox.Row) bool { return r.ID == told[0].ID }) {
		t.Error("what was told is gone in its place")
	}

	// Of an account that is not in use now.
	w = newWorld(t, opt{settings: "[inbox]\ncapacity = 2\n"})
	w.account("A")
	w.open("a", "notes", "1")
	w.of("a", "A")
	cred := w.takes("ci", []string{"status"})
	got, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, To: "box/notes/1", Text: "of A"})
	if e != nil {
		t.Fatal(e)
	}
	w.claim("notes", "a", got.ID)
	w.delete(got.ID)
	if len(w.ofKind("state")) == 0 {
		t.Fatal("it was told nothing")
	}
	w.account("B")
	w.open("b", "web", "1")
	w.of("b", "B")
	w.mustSend("b", "notes", "one")
	w.mustSend("b", "notes", "two")
	if _, err := w.send("b", "notes", "three"); err == nil || strings.Contains(err.Error(), "another account") {
		t.Errorf("a full inbox: %v", err)
	}
}
