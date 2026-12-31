package inbox_test

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/store"
)

// listed is what nestbox inbox prints: the JSON of the list with everything, and the
// lines below its table.
func (w *world) listed(a inbox.ListArgs) (rows map[string]form.AnswerRow, below []string) {
	w.t.Helper()
	r := w.h.Call(coretest.Terminal(), false, inbox.OpList, a)
	v, err := form.Answer(r.Data, true)
	if err != nil {
		w.t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	b = []byte(strings.ReplaceAll(string(b), `"what":`, `"action":`)) // as the answer's form names it
	var raw struct{ Rows []map[string]json.RawMessage }
	if err := json.Unmarshal(b, &raw); err != nil {
		w.t.Fatal(err)
	}
	rows = map[string]form.AnswerRow{}
	for _, row := range v.(form.AnswerList).Rows {
		rows[row.ID] = row
	}
	return rows, form.Below(raw.Rows)
}

// sent is what its sender is told of a message.
func (w *world) sent(folder, session, id string) string {
	w.t.Helper()
	text, e := w.tool(folder, session, "inbox_sent_status", messaging.StatusArgs{ID: id})
	if e != nil {
		w.t.Fatal(e)
	}
	return text
}

func TestEachWordOfAWaitingMessageHasItsLineAndTheSenderIsToldTheSame(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(`{label = "kept", way = "manual"}`, `{label = "auto", way = "automatic"}`, nextTurn) + folderOf("docs", nextTurn)})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("c", "notes", "3")
	w.open("s", "web", "1")
	label := func(l string) func(*inbox.Draft) { return func(d *inbox.Draft) { d.Labels = []string{l} } }
	want := map[string]string{ // the word of NEXT in JSON, or the reason
		w.mustSend("s", "notes", "one"):                    "needs_session",
		w.mustSend("s", "notes", "two"):                    "needs_session",
		w.mustSend("s", "notes/1", "x"):                    "next_turn",
		w.mustSend("s", "notes/1", "kept", label("kept")):  "manual",
		w.mustSend("s", "notes/2", "gone"):                 "session_gone",
		w.mustSend("s", "notes/3", "later", label("auto")): "when_open",
	}
	w.end("b")
	w.stop("c")
	rows, below := w.listed(inbox.ListArgs{})
	for id, word := range want {
		row, sent, read := rows[id], w.sent("web", "s", id), w.read(id)
		got := ""
		switch {
		case row.Next != nil:
			got = row.Next.What
			if row.State != "unread" || !strings.HasSuffix(sent, ": unread; "+row.Next.Says(time.Local)+"\n") || read.Next == nil || read.Next.What != got {
				t.Errorf("%s: listed %s %+v, sent %q, read %+v", word, row.State, row.Next, sent, read.Next)
			}
		case row.Unclaimed != nil:
			got = row.Unclaimed.Reason
			if row.State != "unclaimed" || !strings.Contains(sent, ": unread: ") || !strings.Contains(sent, "the user can ask") && !strings.Contains(sent, "they can ask") || strings.Contains(sent, "%") {
				t.Errorf("%s: listed %s, sent %q", word, row.State, sent)
			}
		}
		if got != word {
			t.Errorf("%q, want %q: %+v", got, word, row)
		}
	}
	lines := []string{
		"needs session: no session is named for it. Ask for it in the session that should take it.",
		"session gone: its session is archived or has ended. Ask for it in another session.",
		"when open: its session is not open. It comes in once it is.",
		"manual: comes in only when you ask for it.",
	}
	if !slices.Equal(below, lines) {
		t.Errorf("below the list:\n%s", strings.Join(below, "\n"))
	}
	text, _ := w.tool("notes", "a", inbox.ToolList, inbox.ListArgs{})
	for _, l := range lines {
		contains(t, text, l)
	}
	// A session has it named in SESSION as well as it waits for one.
	for id, word := range want {
		if s := rows[id].Session; word == "next_turn" && (s == nil || *s != "box/notes/1") || word == "needs_session" && s != nil {
			t.Errorf("%s waits for %v", word, s)
		}
	}
	// After a day those that come in still say so, and one that comes in only when asked for has its own line alone.
	w.h.Advance(25 * time.Hour)
	rows, below = w.listed(inbox.ListArgs{})
	if !slices.Contains(below, "unclaimed: waiting for more than 24 hours. It still comes in as NEXT says.") {
		t.Errorf("after a day: %q", below)
	}
	for id, word := range want {
		if row := rows[id]; row.State != "unclaimed" || row.Unclaimed == nil || (row.Next != nil) != (row.Unclaimed.Reason == "waiting") {
			t.Errorf("after a day %s: %+v", word, row)
		}
	}
	if u := w.unclaimed(); u != len(want) {
		t.Errorf("the status counts %v of %d", u, len(want))
	}
}

func TestAListWithNothingToExplainHasNoLineBelowIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(nextTurn)})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	w.mustSend("s", "notes/1", "x")
	if _, below := w.listed(inbox.ListArgs{}); len(below) != 0 {
		t.Errorf("%q", below)
	}
	// Alone, a message that is kept for too long is explained by its own word.
	w.settings(w.h.Layout.FolderSettings, notes(`{way = "manual"}`))
	w.h.Advance(25 * time.Hour)
	if _, below := w.listed(inbox.ListArgs{}); !slices.Equal(below, []string{"manual: comes in only when you ask for it."}) {
		t.Errorf("%q", below)
	}
}

func TestTheStatesOfTheListAreWhatItIsFilteredBy(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(nextTurn)})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	waits, nobodys := w.mustSend("s", "notes/1", "waits"), w.mustSend("s", "notes", "nobody's")
	taken, answered := w.mustSend("s", "notes/1", "taken"), w.mustSend("s", "notes/1", "answered")
	w.claim("notes", "a", taken)
	w.claim("notes", "a", answered)
	if _, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: answered, Text: "yes"}); e != nil {
		t.Fatal(e)
	}
	for _, x := range []struct {
		args inbox.ListArgs
		want string
	}{{inbox.ListArgs{State: "unread"}, waits}, {inbox.ListArgs{State: "unclaimed"}, nobodys}, {inbox.ListArgs{Unclaimed: true}, nobodys},
		{inbox.ListArgs{State: "read"}, taken}, {inbox.ListArgs{State: "answered"}, answered}} {
		x.args.Folder = "notes"
		if got := ids(w.list(x.args)); len(got) != 1 || got[0] != x.want {
			t.Errorf("%+v: %v, want %s", x.args, got, x.want)
		}
	}
	for _, a := range []inbox.ListArgs{{State: "waiting"}, {State: "read", Unclaimed: true}} {
		if r := w.h.Call(coretest.Terminal(), false, inbox.OpList, a); r.OK {
			t.Errorf("%+v is taken", a)
		}
	}
}

// A session that a message does not belong to only looks at it, one of its folder too,
// and is told what it can offer.
func TestALookLeavesAMessageAndOffersWhatCanBeDoneWithIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(nextTurn)})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("s", "web", "1")
	others, folders := w.mustSend("s", "notes/2", "for the second"), w.mustSend("s", "notes", "for the folder")
	const offer = "Offer the user in the same reply what can be done with a message that is not this session's: handle it here (inbox_claim), " +
		"mark it read (inbox_mark), or leave it."
	list, _ := w.tool("notes", "a", inbox.ToolList, inbox.ListArgs{})
	contains(t, list, offer)
	lacks(t, list, "Looked at before")
	for id, state := range map[string]string{others: "unread", folders: "unclaimed"} {
		text, e := w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: id})
		if e != nil {
			t.Fatal(e)
		}
		contains(t, text, offer)
		if r := w.read(id); r.State != state || len(r.Looked) != 1 || r.Looked[0].Session != "a" {
			t.Errorf("after a look: %s, %+v", r.State, r.Looked)
		}
	}
	// The next one is told who looked.
	list, _ = w.tool("notes", "b", inbox.ToolList, inbox.ListArgs{})
	contains(t, list, "Looked at before: "+folders+" by notes/1 (")
	lacks(t, list, others+" by notes/1")
	// Its own it has once it reads it, with nothing to offer.
	text, _ := w.tool("notes", "b", inbox.OpRead, inbox.IDArgs{ID: others})
	lacks(t, text, "Offer the user")
	if r := w.read(others); r.State != "read" || r.Session != "b" {
		t.Errorf("its own: %s with %s", r.State, r.Session)
	}
	if text, _ = w.tool("notes", "a", inbox.OpClaim, inbox.IDArgs{ID: folders}); !strings.Contains(text, "for the folder") {
		t.Errorf("claimed: %q", text)
	}
	if got := w.turn("notes", "b"); got != "" {
		t.Errorf("brought into another: %q", got)
	}
	if list, _ = w.tool("notes", "a", inbox.ToolList, inbox.ListArgs{}); strings.Contains(list, "Offer") {
		t.Errorf("with nothing waiting: %q", list)
	}
}

func TestTheEntrysOwnScopeBindsItAloneAndAPairOpensOneDirection(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[entry.messaging]\nscope = \"folder\"\nscope_pairs = [{from = \"entry\", to = \"notes\"}]\n"})
	w.open("e", "entry", "1")
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	text, err := w.send2("entry", "e", "web", "x")
	if err == nil || !strings.Contains(text, "The entry may send only to itself and its scope pairs (entry.messaging.scope); web is outside it, so nothing was sent.") {
		t.Errorf("the entry to web: %q %v", text, err)
	}
	for _, x := range [][3]string{{"entry", "e", "notes"}, {"entry", "e", "entry"}, {"notes", "a", "web"}, {"web", "b", "notes"}, {"web", "b", "entry"}} {
		if text, err := w.send2(x[0], x[1], x[2], "x"); err != nil {
			t.Errorf("%s to %s: %q", x[0], x[2], text)
		}
	}
	// Without a scope of its own the entry follows the host's.
	w.settings(w.h.Layout.HostSettings, "[defaults.messaging]\nscope = \"folder\"\n")
	if _, err := w.send2("entry", "e", "web", "x"); err == nil {
		t.Error("the entry sent beyond the host's scope")
	}
	if _, err := w.send2("notes", "a", "entry", "x"); err != nil {
		t.Error("a folder may not send to the entry")
	}
}

func TestASenderIsToldWhetherAnAnswerComesInHere(t *testing.T) {
	t.Parallel()
	const waits = "An answer will wait in the inbox."
	for lists, want := range map[string]string{
		"[[folder]]\nshort = \"notes\"\npath = \"/n\"\n":         waits + ` Only if the user wants answers to come in here: inbox_subscribe with {"items": [{"kind": "reply", "way": "next_turn"}]}.`,
		folderOf("notes", `{kind = "reply", way = "next_turn"}`): "An answer comes in here with the user's next message.",
		folderOf("notes", `{kind = "reply", way = "manual"}`):    waits + " Only if",
		folderOf("notes", `{from = "docs", way = "next_turn"}`):  waits + " Only if",
	} {
		w := newWorld(t, opt{folders: lists + webs})
		w.open("a", "notes", "1")
		w.open("b", "web", "1")
		text, err := w.send2("notes", "a", "web/1", "x")
		if err != nil || !strings.Contains(text, want) {
			t.Errorf("%s: %q %v", lists, text, err)
		}
	}
}

func TestTheStatusCountsWhatTheListShows(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(nextTurn, `{way = "manual"}`)})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	w.mustSend("s", "notes/1", "x")
	w.mustSend("s", "notes", "y")
	in := w.host("inbox").(map[string]any)
	if in["unread"] != 2 || in["unclaimed"] != 1 || in["failed"] != 0 || in["items_without_session"] != 0 ||
		asJSON(in["unread_per_target"]) != `{"box/notes":1,"box/notes/1":1}` || asJSON(in["unclaimed_by_reason"]) != `{"needs_session":1}` ||
		asJSON(in["new_sessions"]) != `{"waiting":0,"working":0}` {
		t.Errorf("%s", asJSON(in))
	}
	if keys := slices.Sorted(maps.Keys(in)); len(keys) != 7 {
		t.Errorf("%v", keys)
	}
}

// What an item that nestbox cannot read keeps back says why where it is read.
func TestAnItemThatIsKeptBackSaysWhyWhereTheMessageIsRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(nextTurn)})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	w.settings(w.h.Layout.FolderSettings, notes(`{label = "odd", way = "sometimes"}`, nextTurn))
	odd := w.mustSend("s", "notes/1", "x", func(d *inbox.Draft) { d.Labels = []string{"odd"} })
	plain := w.mustSend("s", "notes/1", "y")
	if r := w.read(odd); r.Next == nil || r.Next.What != "manual" || !strings.Contains(r.Why, "item 1 of the delivery list of notes") || !strings.Contains(r.Why, "sometimes") {
		t.Errorf("%+v: %q", r.Next, r.Why)
	}
	if r := w.read(plain); r.Next == nil || r.Next.What != "next_turn" || r.Why != "" {
		t.Errorf("%+v: %q", r.Next, r.Why)
	}
}

// A session that was archived goes before what was stored of its message, and since
// then nobody has it.
func TestAMessagePutOffWhoseSessionIsArchivedSaysThatItIsGone(t *testing.T) {
	t.Parallel()
	w := talking(t, `{way = "ask_first"}`)
	id := w.mustSend("s", "notes/1", "x")
	if err := w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE inbox_history SET unclaimed = 'put_off', unclaimed_session = 'a', unclaimed_since = ? WHERE msg_id = ?`,
			w.h.Clock.Now().UnixMilli(), id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if w.why(id) != "put_off" {
		t.Fatalf("before: %s", w.why(id))
	}
	w.h.Advance(5 * time.Hour)
	w.end("a")
	r := w.read(id)
	if r.Unclaimed == nil || r.Unclaimed.Reason != "session_gone" || r.Unclaimed.Session != "a" || !r.Unclaimed.Since.Equal(w.h.Clock.Now()) {
		t.Errorf("%+v", r.Unclaimed)
	}
	if in := asJSON(w.host("inbox").(map[string]any)["unclaimed_by_reason"]); in != `{"session_gone":1}` {
		t.Errorf("the status: %s", in)
	}
}

func TestAnItemWhoseSessionIsNotThereSaysSoWithItsMessageAndInTheStatus(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	without := func() any { return w.host("inbox").(map[string]any)["items_without_session"] }
	if without() != 0 {
		t.Errorf("an item for each message's own session is counted: %v", without())
	}
	w.settings(w.h.Layout.FolderSettings, notes(`{way = "automatic", session = "notes/99"}`))
	id := w.mustSend("s", "notes", "x")
	if r := w.read(id); r.Next != nil || !strings.Contains(r.Why, "item 1 of the delivery list of notes") || !strings.Contains(r.Why, "notes/99") {
		t.Errorf("%+v: %q", r.Next, r.Why)
	}
	if without() != 1 {
		t.Errorf("one that never was: %v", without())
	}
	w.settings(w.h.Layout.FolderSettings, notes(`{way = "automatic", session = "notes/2"}`))
	if without() != 0 {
		t.Errorf("one that is there: %v", without())
	}
	w.end("b")
	if without() != 1 {
		t.Errorf("an archived one: %v", without())
	}
}

// What a hook has just been handed nobody else can claim, so it is not offered.
func TestAMessageThatIsBeingGivenIsNotOfferedToAnother(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	id := w.mustSend("s", "notes/1", "x")
	if text := w.text("notes", "a", "UserPromptSubmit"); !strings.Contains(text, id) {
		t.Fatalf("not given: %q", text)
	}
	list, _ := w.tool("notes", "b", inbox.ToolList, inbox.ListArgs{})
	read, _ := w.tool("notes", "b", inbox.OpRead, inbox.IDArgs{ID: id})
	lacks(t, list, "Offer the user")
	lacks(t, read, "Offer the user")
	contains(t, list, id)
}

func TestASessionOpenedByHandIsNotToldThatAnAnswerComesInThere(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: toFirst})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	raw, _ := json.Marshal(messaging.SendArgs{To: "web", Text: "x"})
	r := w.h.Call(coretest.HandToolOf("pid:7", "/x/notes"), false, coredecl.OpToolCall, coredecl.ToolCallArgs{Name: "inbox_send", Args: raw})
	var text string
	w.h.Decode(r, &text)
	contains(t, text, "An answer goes to this folder and not into this session: it comes in with the user's next message in its session.")
	lacks(t, text, "comes in here")
}

func TestAnAnswerOfAPersonAddressedWithTheirFolderIsForetoldAsItComes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true, folders: notes(`{from = "person:amy", way = "next_turn"}`)})
	w.open("a", "notes", "1")
	cred := w.inboxExt("relay", true, 0)
	if e := w.people("relay", cred, extform.Person{Name: "amy"}); e != nil {
		t.Fatal(e)
	}
	for _, to := range []string{"person:amy", "person:amy/relay"} {
		text, err := w.send2("notes", "a", to, "x")
		if err != nil || !strings.Contains(text, "An answer comes in here with the user's next message.") {
			t.Errorf("%s: %q %v", to, text, err)
		}
	}
}

func TestWhatHasWaitedForLongIsToldToItsSenderWithoutAnEmptyName(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	id := w.mustSend("s", "notes/1", "x")
	w.h.Advance(25 * time.Hour)
	if got := w.sent("web", "s", id); !strings.HasSuffix(got, ": unread, waiting for long; it comes in with the user's next message in its session\n") {
		t.Errorf("%q", got)
	}
}

// The calls that the head of a message and its cut name are taken as they stand there.
func TestTheCallsThatAMessageNamesAreTaken(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: folderOf("notes", nextTurn) + folderOf("docs")})
	w.open("a", "notes", "1")
	w.open("b", "docs", "1")
	w.mustSend("b", "notes/1", strings.Repeat("long ", 4000))
	given := w.turn("notes", "a")
	for pattern, more := range map[string]string{`with (inbox_reply) (msg-[^ :]+):`: `, "text": "yes"`, `with (inbox_read) (msg-[^ ]+) `: ""} {
		call := regexp.MustCompile(pattern).FindStringSubmatch(given)
		if call == nil {
			t.Fatalf("no %s in %q", pattern, given)
		}
		if _, e := w.tool("notes", "a", call[1], json.RawMessage(`{"id": "`+call[2]+`"`+more+`}`)); e != nil {
			t.Errorf("%s: %v", call[1], e)
		}
	}
}
