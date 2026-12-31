package inbox_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/manifest/envelope"
)

// status asks how a message of the extension's stands, by either id.
func (x *contract) status(field, id string) string {
	x.w.t.Helper()
	a := x.ask("q", "status_of", `{"`+field+`": "`+id+`"}`)
	if a.Error != nil {
		return a.Error.Code
	}
	s := a.Of.(*envelope.Status)
	out := s.State + " " + s.Reason
	if s.Next != nil {
		out += " " + s.Next.Action
	}
	if s.StateChangedAt.IsZero() || s.MessageID == "" {
		x.w.t.Errorf("no time or no id: %+v", s)
	}
	return strings.Join(strings.Fields(out+" "+s.ReplyID), " ")
}

// An extension asks how a message stands that it sent or brought in, by either id; of
// another's and of one inside this host it is told that it wrote none.
func TestAnExtensionAsksHowItsOwnMessagesStand(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true, folders: folderOf("notes", `{from = "person:amy", way = "next_turn", session = "notes/1"}`)})
	w.open("a", "notes", "1")
	x, y := w.sender("relay", people, "message", "reply"), w.sender("backup", "")
	want := func(when, field, id, state string) {
		t.Helper()
		if got := x.status(field, id); got != state {
			t.Errorf("%s: %q, want %q", when, got, state)
		}
	}
	amy := x.sends("r-1", `{"text": "hi", "to": "notes", "from": "person:amy", "source_msg_id": "m-1"}`).MessageID
	nobody := x.sends("r-2", `{"text": "at night", "source_msg_id": "m-2", "expires_at": "2h"}`).MessageID
	gone := x.sends("r-3", `{"text": "a third"}`).MessageID
	want("it waits for a turn", "message_id", amy, "unread next_turn")
	want("by the own id", "source_msg_id", "m-1", "unread next_turn")
	want("of no folder", "source_msg_id", "m-2", "unclaimed needs_session")
	w.turn("notes", "a")
	w.ack("notes", "a")
	want("given to a session", "message_id", amy, "read")
	text, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: amy, Text: "hello"})
	if e != nil {
		t.Fatal(e)
	}
	want("answered", "source_msg_id", "m-1", "read "+idOf(t, text))
	w.h.Advance(3 * time.Hour)
	want("past its validity", "message_id", nobody, "expired")
	w.delete(gone)
	want("deleted", "message_id", gone, envelope.NotFound)

	theirs := y.sends("r-1", `{"text": "x", "source_msg_id": "m-9"}`).MessageID
	inside := w.mustSend("a", "extension:relay", "for it, not from it")
	for _, c := range [][2]string{{"message_id", theirs}, {"source_msg_id", "m-9"}, {"message_id", inside}, {"message_id", idOf(t, text)}, {"message_id", "msg-none"}, {"source_msg_id", "none"}} {
		want("another's "+c[1], c[0], c[1], envelope.NotFound)
	}
	x.wantRefused("both ids", x.ask("r-9", "status_of", `{"message_id": "a", "source_msg_id": "b"}`), envelope.BadArguments, "one of message_id and source_msg_id")
}

// A folder that takes requests of other sessions is given an extension's message as
// information; one that nothing brings in waits for whoever asks.
func TestAnExtensionsMessageIsInformationWhateverTheFolderTakesFromSessions(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true, folders: folderOf("notes", `{from = "extension:backup", way = "next_turn", session = "notes/1"}`) + "peer_messages = \"request\"\n"})
	w.open("a", "notes", "1")
	x := w.sender("backup", "")
	got := x.sends("r-1", `{"text": "backup failed", "to": "notes"}`)
	contains(t, w.turn("notes", "a"), got.MessageID+" from extension backup · type: data]")
}

func (x *contract) list(fields string) (out []string, l *envelope.InboxListed) {
	x.w.t.Helper()
	a := x.ask("l", "inbox_list", fields)
	if a.Error != nil {
		x.w.t.Fatal(a.Error)
	}
	l = a.Of.(*envelope.InboxListed)
	for _, r := range l.Rows {
		out = append(out, r.ID+" "+r.State)
	}
	return out, l
}

// A program lists what is for its extension, reads, claims, marks, reassigns and answers it;
// what it did itself it is not handed, nor told of.
func TestAProgramLooksAfterTheMessagesOfItsExtension(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true, folders: toFirst})
	w.open("a", "notes", "1")
	w.title("a", "Quarterly plan")
	busy := true
	w.ends = func(handover.Task) extform.Outcome {
		if busy {
			return extform.Outcome{End: extform.Later, Reason: "not now"}
		}
		return extform.Outcome{End: extform.Done}
	}
	x := w.sender("desk", tickets, "message", "reply")
	x.registers("ticket", "42")
	mine := func() (ids []string) { // those of desk that its program was given
		for _, h := range w.handed {
			if h.Extension == "desk" {
				ids = append(ids, h.ID)
			}
		}
		return ids
	}
	other := w.contract("other", "", "message")
	theirs := w.mustSend("a", "extension:other", "for another")
	first := w.mustSend("a", "extension:desk", "are you there?")
	forTicket := w.mustSend("a", "ticket:42", "ready?")
	third := w.mustSend("a", "extension:desk", "and now?")

	got, l := x.list(`{}`)
	if !slices.Equal(got, []string{first + " unread", forTicket + " unread", third + " unread"}) || l.Total != 3 || l.Truncated {
		t.Fatalf("listed %q %+v", got, l)
	}
	if r := l.Rows[0]; r.From != "box/notes/1" || r.FromTitle != "Quarterly plan" || r.To != "extension:desk" || r.Excerpt != "are you there?" || r.Next == nil || r.Next.Action != "retry" {
		t.Errorf("the first: %+v", r)
	}
	if r := l.Rows[1]; r.From != "" || r.FromTitle != "" || r.To != "ticket:42" || r.Next == nil || r.Next.Action != "queued" {
		t.Errorf("one for a target: %+v", r)
	}
	// Whom it is not told of, it cannot find out by asking for them.
	if got, _ := x.list(`{"from": "notes"}`); !slices.Equal(got, []string{first + " unread", third + " unread"}) {
		t.Errorf("of notes: %q", got)
	}
	if got, l := x.list(`{"limit": 1}`); !slices.Equal(got, []string{third + " unread"}) || l.Total != 3 || !l.Truncated {
		t.Errorf("one: %q %+v", got, l)
	}

	read := x.ask("r-1", "inbox_read", `{"message_id": "`+forTicket+`"}`).Of.(*envelope.InboxMessage).Message
	if read.Text != "ready?" || read.From != "" || read.State != "unread" || w.state(forTicket) != "unread" || len(w.read(forTicket).Looked) != 0 {
		t.Errorf("read: %+v", read)
	}
	claimed := x.ask("r-2", "inbox_claim", `{"message_id": "`+first+`"}`).Of.(*envelope.InboxMessage).Message
	if claimed.State != "read" || claimed.Text != "are you there?" {
		t.Errorf("claimed: %+v", claimed)
	}
	if a := x.ask("r-2", "inbox_claim", `{"message_id": "`+first+`"}`); a.Error != nil { // whose answer was lost
		t.Errorf("claimed again: %+v", a.Error)
	}
	// The answer reaches the session that asked, and neither is handed over any more.
	a := x.ask("r-3", "inbox_reply", `{"message_id": "`+forTicket+`", "text": "Yes.", "title": "Re"}`)
	if a.Error != nil {
		t.Fatal(a.Error)
	}
	answer := a.Of.(*envelope.InboxSent).MessageID
	if again := x.ask("r-3", "inbox_reply", `{"message_id": "`+forTicket+`", "text": "Yes.", "title": "Re"}`); again.Error != nil || again.Of.(*envelope.InboxSent).MessageID != answer {
		t.Errorf("answered twice: %+v", again)
	}
	contains(t, w.turn("notes", "a"), answer+" from extension desk")
	if s := w.state(forTicket); s != "answered" {
		t.Errorf("the one answered is %s", s)
	}
	x.ask("r-4", "inbox_mark", `{"message_id": "`+third+`", "state": "read"}`)
	w.handed, busy = nil, false
	w.h.Advance(2 * time.Hour)
	if got := mine(); len(got) != 0 {
		t.Errorf("handed all the same: %q", got)
	}
	if got, _ := x.list(`{"all": true}`); !slices.Equal(got, []string{third + " read", forTicket + " answered", first + " read"}) {
		t.Errorf("all: %q", got)
	}
	if got, _ := x.list(`{"state": "answered"}`); !slices.Equal(got, []string{forTicket + " answered"}) {
		t.Errorf("the answered: %q", got)
	}
	// Marked unread it is handed over, and to a chosen folder alone it is given.
	x.ask("r-5", "inbox_mark", `{"message_id": "`+third+`", "state": "unread"}`)
	w.h.Advance(time.Hour) // the longest wait: it said later before
	if got := mine(); !slices.Equal(got, []string{third}) || w.state(third) != "read" {
		t.Errorf("marked unread: %q, %s", got, w.state(third))
	}
	x.wantRefused("to a folder not chosen", x.ask("r-6", "inbox_reassign", `{"message_id": "`+third+`", "to": "web"}`), envelope.NotAllowed, "desk may not write to web")
	x.wantRefused("to another extension", x.ask("r-6", "inbox_reassign", `{"message_id": "`+third+`", "to": "extension:other"}`), envelope.NotAllowed, "may not write to")
	for range 2 { // the second time as its answer was lost
		if a := x.ask("r-7", "inbox_reassign", `{"message_id": "`+third+`", "to": "notes"}`); a.Error != nil || a.Of.(*envelope.InboxSent).MessageID != third {
			t.Errorf("reassigned: %+v", a.Error)
		}
	}
	if r := w.read(third); r.To != "box/notes" || r.State == "read" || r.From != "box/notes/1" {
		t.Errorf("reassigned: %+v", r)
	}
	for i, typ := range []string{"inbox_read", "inbox_claim", "inbox_mark", "inbox_reassign", "inbox_reply"} {
		more := map[string]string{"inbox_mark": `, "state": "read"`, "inbox_reassign": `, "to": "notes"`, "inbox_reply": `, "text": "x"`}[typ]
		for _, id := range []string{theirs, third, answer, "msg-none"} { // another's, one given away, its own to a session, none
			x.wantRefused(typ, x.ask(fmt.Sprint("n-", i), typ, `{"message_id": "`+id+`"`+more+`}`), envelope.NotFound, "no message "+id+" is for desk")
		}
	}
	if got, _ := other.list(`{"all": true}`); len(got) != 1 {
		t.Errorf("the other's: %q", got)
	}
}

// Of what nestbox tells an extension of its own message a list has only what failed, and gives
// the state and nothing of where that message is now.
func TestAListedStateNamesNeitherAFolderNorASession(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true})
	w.open("sess-77", "web", "1")
	end := extform.Later
	w.ends = func(handover.Task) extform.Outcome { return extform.Outcome{End: end} }
	x := w.sender("desk", "", "message", "state")
	own := x.sends("r-1", `{"text": "where to?", "source_msg_id": "m-1"}`).MessageID
	if _, e := w.tool("web", "sess-77", "inbox_reassign", inbox.ReassignArgs{ID: own, To: "web/1"}); e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	if _, l := x.list(`{"all": true}`); len(l.Rows) != 0 || l.Total != 0 || len(w.ofKind("state")) == 0 {
		t.Errorf("listed while they wait: %+v", l)
	}
	end = extform.Fault
	w.h.Advance(time.Hour)
	_, l := x.list(`{}`)
	if len(l.Rows) == 0 {
		t.Fatal("no state")
	}
	for _, r := range l.Rows {
		if r.Kind != "state" || r.State != "failed" || r.ReplyTo != own || r.SourceMsgID != "m-1" || r.Excerpt != "" || r.From != "" {
			t.Errorf("%+v", r)
		}
		m := x.ask("r-2", "inbox_read", `{"message_id": "`+r.ID+`"}`).Of.(*envelope.InboxMessage).Message
		if s := fmt.Sprintf("%+v", m); strings.Contains(s, "web") || strings.Contains(s, "sess-77") || m.Text != "" {
			t.Errorf("whole: %s", s)
		}
		x.wantRefused("a state to a folder", x.ask("r-3", "inbox_reassign", `{"message_id": "`+r.ID+`", "to": "notes"}`), envelope.NotAllowed, "handed to no other")
	}
}

// What it brought to an end itself it is not told of, and a session that has it is.
func TestAnExtensionIsNotToldWhatItDidItself(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true, folders: folderOf("notes", nextTurn)})
	w.open("a", "notes", "1")
	x := w.sender("desk", "", "message", "state")
	own := x.sends("r-1", `{"text": "mine", "to": "notes/1", "source_msg_id": "m-1"}`).MessageID
	if _, e := w.tool("notes", "a", "inbox_reassign", inbox.ReassignArgs{ID: own, To: "extension:desk"}); e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	w.handed = nil
	w.ends = func(handover.Task) extform.Outcome { return extform.Outcome{End: extform.Later} }
	x.ask("r-2", "inbox_mark", `{"message_id": "`+own+`", "state": "unread"}`)
	x.ask("r-3", "inbox_claim", `{"message_id": "`+own+`"}`)
	w.h.Advance(time.Hour)
	w.wantTold("its own marks")
}

// How its messages come in is read from the lists, for each folder it may send to and for
// those of none.
func TestHowTheMessagesOfAnExtensionComeInIsReadFromTheLists(t *testing.T) {
	t.Parallel()
	w := newWorld(t, listsOf(`{from = "extension:desk", way = "scheduled", timing = {at = ["09:00", "18:00"], days = ["mon"]}, session = "notes/2"}`,
		`{from = "extension:desk", to = "group:x", way = "manual"}, {from = "extension:desk", way = "automatic", session = "new"}`, "-"))
	x := w.sender("desk", "")
	ways := func() string {
		t.Helper()
		var out []string
		all := w.ways(x.name, "notes", "web")
		for _, list := range []string{"", "notes", "web"} {
			out = append(out, fmt.Sprintf("%s: %s %v %s", list, all[list].Way, all[list].Timing, all[list].Session))
		}
		return strings.Join(out, "\n")
	}
	const host = "scheduled map[at:[09:00 18:00] days:[mon]] box/notes/2"
	if got, want := ways(), ": "+host+"\nnotes: automatic map[] new\nweb: manual map[] "; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	w.settings(w.h.Layout.HostSettings, "")
	if got := ways(); !strings.HasPrefix(got, ": manual map[] \n") {
		t.Errorf("without a list of the host's:\n%s", got)
	}
}

func (w *world) ways(name string, folders ...string) map[string]extform.DeliveryWay {
	return messagesOf(w).Ways(name, folders)
}

func messagesOf(w *world) installed.Messages {
	return core.Extensions(w.c).(interface{ Messages() installed.Messages }).Messages()
}

// A mark whose answer was lost and that comes again hands nothing over twice; another one
// does, after the wait that a later has. The end that the sender gave the message stays.
func TestAMarkThatComesAgainIsOne(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true, folders: toFirst})
	w.open("a", "notes", "1")
	x := w.sender("desk", "", "message")
	id := w.mustSend("a", "extension:desk", "one", func(d *inbox.Draft) { d.ExpiresAt = w.c.Now().Add(time.Hour) })
	end := *w.read(id).ExpiresAt
	for i, c := range []struct {
		request string
		handed  int
		wait    time.Duration
	}{{"r-1", 2, time.Minute}, {"r-1", 2, time.Minute}, {"r-2", 3, 5 * time.Minute}} {
		before := len(w.handed)
		a := x.ask(c.request, "inbox_mark", `{"message_id": "`+id+`", "state": "unread"}`)
		if w.h.Advance(c.wait - time.Second); a.Error != nil || len(w.handed) != before {
			t.Errorf("%d, %s: handed over before the wait ended, %+v", i, c.request, a.Error)
		}
		if w.h.Advance(time.Second); len(w.handed) != c.handed {
			t.Errorf("%d, %s: handed %d times, want %d", i, c.request, len(w.handed), c.handed)
		}
	}
	if r := w.read(id); !r.ExpiresAt.Equal(end) {
		t.Errorf("valid until %s, not %s", r.ExpiresAt, end)
	}
	// By the user it is at once, and the waits begin anew.
	before := len(w.handed)
	if w.mark(id, "unread"); len(w.handed) != before+1 {
		t.Errorf("marked by the user: handed %d times, want %d", len(w.handed), before+1)
	}
	x.ask("r-3", "inbox_mark", `{"message_id": "`+id+`", "state": "unread"}`)
	if w.h.Advance(time.Minute); len(w.handed) != before+2 {
		t.Errorf("by its program after that: handed %d times, want %d", len(w.handed), before+2)
	}
	// The same id for another receiver is another request.
	x.folders = []string{"notes", "web"}
	x.taken()
	x.ask("r-9", "inbox_reassign", `{"message_id": "`+id+`", "to": "notes"}`)
	if _, e := w.tool("notes", "a", "inbox_reassign", inbox.ReassignArgs{ID: id, To: "extension:desk"}); e != nil {
		t.Fatal(e)
	}
	if a := x.ask("r-9", "inbox_reassign", `{"message_id": "`+id+`", "to": "web"}`); a.Error != nil || w.read(id).To != "box/web" {
		t.Errorf("to another: %+v, %s", a.Error, w.read(id).To)
	}
}

// What tells an extension of an event is its program's to look after as any item, but that no
// list has it until it failed, that it goes to nobody else, takes no answer, and that the
// opening of an event which has ended since does not come after its end.
func TestAProgramLooksAfterTheEventsOfItsExtension(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true})
	x := w.contract("alarm", "", bothEnds)
	x.send, x.folders = "alarms", []string{"notes"}
	x.taken()
	back := w.away("alarm")
	w.down("notes")
	w.down("web")
	waits := w.items("unread")
	if len(waits) != 2 {
		t.Fatalf("%q wait", waits)
	}
	for _, all := range []string{`{}`, `{"all": true}`, `{"state": "unread"}`} {
		if got, l := x.list(all); len(got) != 0 || l.Total != 0 {
			t.Errorf("%s lists %q", all, got)
		}
	}
	opened, web := waits[0], waits[1]
	if a := x.ask("r-1", "inbox_read", `{"message_id": "`+opened+`"}`); a.Error != nil {
		t.Fatalf("read: %+v", a.Error)
	} else if m := a.Of.(*envelope.InboxMessage).Message; m.Kind != "event" || m.State != "unread" || m.From != "" || !strings.HasPrefix(m.Text, "box, folder notes: Not online") {
		t.Errorf("read: %+v", m)
	} else if e := m.Event; e == nil || e.Code != "folder_down" || e.Folder != "notes" || e.State != "open" || e.CreatedAt.IsZero() {
		t.Errorf("the event of it: %+v", e)
	}
	x.wantRefused("handed to a folder", x.ask("r-2", "inbox_reassign", `{"message_id": "`+opened+`", "to": "notes"}`), envelope.NotAllowed, opened+" tells alarm of an event; it is handed to no other")
	x.wantRefused("answered", x.ask("r-3", "inbox_reply", `{"message_id": "`+opened+`", "text": "seen"}`), envelope.NotAllowed, "from nestbox itself")
	// Claimed, it is not handed over, and the end of the event still is.
	if a := x.ask("r-4", "inbox_claim", `{"message_id": "`+opened+`"}`); a.Error != nil {
		t.Fatalf("claimed: %+v", a.Error)
	} else if m := a.Of.(*envelope.InboxMessage).Message; m.Event == nil || m.Event.Code != "folder_down" {
		t.Errorf("claimed without its event: %+v", m)
	}
	back()
	w.wantGiven("one claimed", "alarm folder_down web open")
	w.up("notes")
	w.wantGiven("the end of the one claimed", "alarm folder_down notes closed")
	x.wantRefused("the opening after its end", x.ask("r-5", "inbox_mark", `{"message_id": "`+opened+`", "state": "unread"}`), envelope.NotAllowed, opened+" tells alarm of an event that has ended since")
	w.h.Advance(time.Hour)
	w.wantGiven("after its end")
	// Of one that is open it can be given the opening once more.
	if a := x.ask("r-6", "inbox_mark", `{"message_id": "`+web+`", "state": "unread"}`); a.Error != nil {
		t.Errorf("marked: %+v", a.Error)
	}
	w.h.Advance(time.Hour) // as above
	w.wantGiven("made unread", "alarm folder_down web open")
	// A failed one is listed.
	w.ends = func(handover.Task) extform.Outcome {
		return extform.Outcome{End: extform.Fault, Reason: "no such number"}
	}
	w.up("web")
	w.h.Advance(time.Minute)
	if got, l := x.list(`{}`); len(got) != 1 || !strings.HasSuffix(got[0], " failed") || l.Rows[0].Kind != "event" {
		t.Errorf("a failed one: %q", got)
	}
}

// One that failed for good and that its program marks unread may fail once more before that
// ends it, as one that is new.
func TestAFailedItemThatItsProgramGivesBackHasTwoTries(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true, folders: toFirst})
	w.open("a", "notes", "1")
	x := w.sender("desk", "", "message")
	w.ends = func(handover.Task) extform.Outcome { return extform.Outcome{End: extform.Fault, Reason: "no"} }
	id := w.mustSend("a", "extension:desk", "one")
	w.h.Advance(2 * time.Hour)
	if s := w.state(id); s != "failed" || len(w.handed) != 2 {
		t.Fatalf("%s after %d", s, len(w.handed))
	}
	x.ask("r-1", "inbox_mark", `{"message_id": "`+id+`", "state": "unread"}`)
	w.h.Advance(3 * time.Hour)
	if s := w.state(id); s != "failed" || len(w.handed) != 4 {
		t.Errorf("%s after %d", s, len(w.handed))
	}
}
