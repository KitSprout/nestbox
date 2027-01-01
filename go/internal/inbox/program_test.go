package inbox_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/installed"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/laterpart"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
)

// sender is an extension of the contract that sends to the folder notes alone.
func (w *world) sender(name, rest string, kinds ...string) *contract {
	w.t.Helper()
	x := w.contract(name, rest, kinds...)
	x.send, x.folders = "news", []string{"notes"}
	x.taken()
	return x
}

const people = `, "inbox": {"schemes": [{"scheme": "person", "names": ["person", "people"]}]}`

// ask is a request of the extension's program, as its line stands on a channel or is made by
// a command.
func (x *contract) ask(id, typ, fields string) *envelope.Answer {
	x.w.t.Helper()
	e, _, refused := envelope.FromObject(typ, id, []byte(fields))
	if refused != nil {
		return &envelope.Answer{Error: refused}
	}
	ext, err := coretest.OpenExtension(x.w.c.Layout(), manifest.ThisHost("1.0.0"), x.name)
	if err != nil {
		x.w.t.Fatal(err)
	}
	a, is := messagesOf(x.w).Answer(ext, e)
	if !is {
		x.w.t.Fatalf("%s is not about messages", typ)
	}
	x.w.h.Settle()
	if a.Error == nil { // what goes out fits the contract
		if _, err := envelope.Encode(envelope.Envelope{Type: "answer", ID: id, Body: &a}); err != nil {
			x.w.t.Fatal(err)
		}
	}
	return &a
}

// sends is a send that is taken; its id names the request.
func (x *contract) sends(id, fields string) *envelope.Sent {
	x.w.t.Helper()
	a := x.ask(id, "send", fields)
	if a.Error != nil {
		x.w.t.Fatalf("%s: %+v", fields, a.Error)
	}
	return a.Of.(*envelope.Sent)
}

func (x *contract) wantRefused(what string, a *envelope.Answer, code, says string) {
	x.w.t.Helper()
	if a.Error == nil || a.Error.Code != code || !strings.Contains(a.Error.Message, says) {
		x.w.t.Errorf("%s: %+v, want %s with %q", what, a.Error, code, says)
	}
}

// However an answer is lost, a message is written once: the same request again is answered
// as at the first time, another one with the same own id is told that it was taken before.
func TestAMessageIsWrittenOnceWhateverBecameOfItsAnswer(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	x, other := w.sender("backup", ""), w.sender("nightly", "")
	const run = `{"text": "disk full", "to": "notes", "source_msg_id": "run-1"}`
	first := x.sends("r-1", run)
	if first.Duplicate || first.Delivery != "waits" || w.read(first.MessageID).SourceMsgID != "run-1" {
		t.Fatalf("the first: %+v", first)
	}
	for round, when := range []string{"at once", "after a restart"} {
		if again := x.sends("r-1", run); again.MessageID != first.MessageID || again.Duplicate {
			t.Errorf("%s, the same request: %+v", when, again)
		}
		if again := x.sends(fmt.Sprint("r-2", round), run); again.MessageID != first.MessageID || !again.Duplicate {
			t.Errorf("%s, another request: %+v", when, again)
		}
		w.restart()
	}
	// Ids of requests and of messages are each extension's own.
	if o := other.sends("r-1", run); o.MessageID == first.MessageID || o.Duplicate {
		t.Errorf("another extension: %+v", o)
	}
	// One without an own id is known by its request, which counts for what it said alone.
	bare := x.sends("r-3", `{"text": "again"}`)
	if again := x.sends("r-3", `{"text": "again"}`); again.MessageID != bare.MessageID || again.Duplicate {
		t.Errorf("without an own id: %+v", again)
	}
	if again := x.sends("r-3", `{"text": "something else"}`); again.MessageID == bare.MessageID || again.Duplicate {
		t.Errorf("an id used anew: %+v", again)
	}
	if again := x.sends("r-3", `{"text": "again", "to": "notes"}`); again.MessageID == bare.MessageID || again.Duplicate {
		t.Errorf("an id used anew for the same words to another: %+v", again)
	}
	if n := w.list(inbox.ListArgs{All: true}).Total; n != 5 {
		t.Errorf("%d messages, want 5", n)
	}
	// Taken before: also once a session has it, and when it is no more allowed.
	w.open("a", "notes", "1")
	if _, e := w.tool("notes", "a", "inbox_claim", inbox.IDArgs{ID: first.MessageID}); e != nil {
		t.Fatal(e)
	}
	x.folders = []string{"web"}
	x.taken()
	if again := x.sends("r-1", run); again.MessageID != first.MessageID || again.Duplicate || again.Next != nil {
		t.Errorf("once it was read: %+v", again)
	}
}

// One own id is one message, whichever of its targets the extension says that it is from.
func TestAnOwnIDCountsOnceForAllTargetsOfAnExtension(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	x := w.sender("relay", people, "message", "reply")
	y := w.sender("pigeon", people, "message", "reply")
	amy := x.sends("r-1", `{"text": "hi", "from": "person:amy", "source_msg_id": "7"}`)
	if bob := x.sends("r-2", `{"text": "ho", "from": "person:bob", "source_msg_id": "7"}`); bob.MessageID != amy.MessageID || !bob.Duplicate {
		t.Errorf("from another: %+v", bob)
	}
	if own := x.sends("r-3", `{"text": "he", "source_msg_id": "7"}`); own.MessageID != amy.MessageID || !own.Duplicate {
		t.Errorf("its own: %+v", own)
	}
	if o := y.sends("r-1", `{"text": "hi", "from": "person:amy", "source_msg_id": "7"}`); o.MessageID == amy.MessageID || o.Duplicate {
		t.Errorf("another extension's: %+v", o)
	}
}

// What it may not write to and what is not there have one and the same refusal, so that it
// learns of no folder and no session but those chosen for it.
func TestAnExtensionLearnsOfNoFolderAndNoSessionThatWasNotChosenForIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.open("aaaa", "notes", "1")
	w.open("bbbb", "web", "1")
	x := w.sender("backup", "")
	w.contract("desk", tickets, "message").registers("ticket", "42")
	for _, to := range []string{"web", "attic", "box/web", "box/attic", "web/1", "web/9", "attic/1", "bbbb", "cccc", "entry", "entry/1", "box", "laptop/notes", "laptop/notes/1",
		"ticket:42", "ticket:43", "extension:desk", "extension:nobody", "a b"} {
		a := x.ask("r-"+to, "send", `{"text": "x", "to": "`+to+`"}`)
		if want := "backup may not write to " + to + ": 'nestbox extensions set backup' in a terminal chooses the folders it writes to"; a.Error == nil || a.Error.Code != envelope.NotAllowed ||
			a.Error.Message != want || a.Error.Retry {
			t.Errorf("%s: %+v", to, a.Error)
		}
	}
	if n := len(w.rejected()); n != 19 || len(w.kept) != 19 {
		t.Errorf("%d refusals recorded, %d kept", n, len(w.kept))
	}
	x.wantRefused("no such session of a chosen folder", x.ask("r-1", "send", `{"text": "x", "to": "notes/9"}`), envelope.TargetUnknown, "notes has no session notes/9")
	for i, to := range []string{"notes", "box/notes", "notes/1", "box/notes/1", "aaaa"} {
		if r := w.read(x.sends(fmt.Sprint("s-", i), `{"text": "x", "to": "`+to+`"}`).MessageID); !strings.HasPrefix(r.To, "box/notes") {
			t.Errorf("%s: %s", to, r.To)
		}
	}
	if n := len(w.list(inbox.ListArgs{All: true}).Messages); n != 5 {
		t.Errorf("%d messages written", n)
	}
}

// Without messages.send it answers, and writes to an open session that called it; no other
// session of that folder.
func TestAnExtensionThatSendsNothingOfItsOwnWritesToTheSessionThatCalledIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.open("a", "web", "1")
	w.open("b", "web", "2")
	x := w.contract("desk", "", "message")
	x.wantRefused("to nobody", x.ask("r-1", "send", `{"text": "x"}`), envelope.NotAllowed, "has no messages.send")
	x.wantRefused("to a folder", x.ask("r-2", "send", `{"text": "x", "to": "web"}`), envelope.NotAllowed, "may not write to web")
	x.wantRefused("before a call", x.ask("r-3", "send", `{"text": "x", "to": "web/1"}`), envelope.NotAllowed, "may not write to web/1")
	w.c.Notify(installed.NotifyCalled, installed.Called{Extension: "desk", Session: "a"})
	w.h.Settle()
	if r := w.read(x.sends("r-4", `{"text": "done", "to": "web/1"}`).MessageID); r.To != "box/web/1" {
		t.Errorf("to the one that called: %s", r.To)
	}
	x.wantRefused("its neighbour", x.ask("r-5", "send", `{"text": "x", "to": "web/2"}`), envelope.NotAllowed, "may not write to web/2")
	if l := w.rejected(); len(l) != 4 || l[3].Fields["sender"] != "extension:desk" || l[3].Fields["target"] != "box/web/2" {
		t.Errorf("recorded: %+v", l)
	}
	w.end("a")
	x.wantRefused("once it ended", x.ask("r-6", "send", `{"text": "x", "to": "web/1"}`), envelope.NotAllowed, "may not write to web/1")
}

// Who may ask is what the user agreed to, and no more than that.
func TestAnExtensionAsksOnlyWithWhatTheUserAgreedTo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	x := w.sender("backup", "")
	const send = `{"text": "x"}`
	x.sends("r-1", send)
	// Its file breaks, or loses the entry, while its service runs: what was agreed to counts.
	write(t, x.dir+"/nestbox-extension.json", "{")
	x.sends("r-2", send)
	x.rest, x.send = `, "commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["./take.sh"]}]`, "news"
	x.manifest()
	x.sends("r-3", send)
	x.rest = `, ` + laterpart.Field
	x.manifest()
	x.wantRefused("one that rests", x.ask("r-4", "send", send), envelope.NotAllowed, laterpart.Says)
	// One with commands alone, and one whose folder has messages that nobody was asked about.
	y := w.contract("plain", "", "message")
	only := `{"interface": 2, "name": "plain", "version": "1.0.0", "brief": "b", "commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["./take.sh"]}]`
	write(t, y.dir+"/nestbox-extension.json", only+"}")
	if err := coretest.SaveExtension(w.c.Layout(), "plain", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: y.dir}}); err != nil {
		t.Fatal(err)
	}
	w.changed("plain")
	y.wantRefused("commands alone", y.ask("r-1", "send", send), envelope.NotAllowed, "has no messages")
	write(t, y.dir+"/nestbox-extension.json", only+`, "messages": {"send": "s"}}`)
	y.wantRefused("not agreed to", y.ask("r-2", "send", send), envelope.NotAllowed, "another manifest than the user agreed to")
	z := w.contract("later", "", "message")
	z.send = "news"
	z.manifest()
	z.wantRefused("send that was not agreed to", z.ask("r-1", "send", send), envelope.NotAllowed, "has no messages.send")
	// Agreed to for interface 1, and its author wrote its folder for 2 since: it sends as it was allowed.
	w.install("former", extform.HandlingData, "", "notes")
	if err := coretest.ChangeExtension(w.c.Layout(), "former", func(r *extform.Row) {
		r.Source.Address, r.Manifest = z.dir, `{"interface": 1, "messages": {"send": "news", "subscribe": []}}`
	}); err != nil {
		t.Fatal(err)
	}
	w.changed("former")
	f := &contract{w: w, name: "former", dir: z.dir}
	f.sends("r-1", strings.Replace(send, `{`, `{"to": "notes", `, 1))
	if n := w.list(inbox.ListArgs{All: true}).Total; n != 4 {
		t.Errorf("%d messages", n)
	}
}

// A target's message is from the target, by the extension; the group it was sent to is kept
// and an item can ask for it; the answers find their ways by the messages' ids.
func TestATargetsMessageIsFromItAndTheAnswersFindTheirWay(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true, folders: folderOf("notes", `{from = "extension:relay", to = "group:team", way = "manual"}`, `{from = "person:amy", way = "next_turn", session = "notes/1"}`, nextTurn) +
		folderOf("web", nextTurn)})
	w.open("a", "notes", "1")
	x := w.sender("relay", people, "message", "reply")
	x.handling = extform.HandlingRequest
	x.taken()
	x.registers("person", "amy")
	got := x.sends("r-1", `{"text": "Is it ready?", "to": "notes", "from": "person:amy", "source_msg_id": "mail-7", "title": "The report", "labels": ["work"],
		"sender": {"title": "Amy", "account_id": "u-17", "mail": "amy@example.com", "device": "laptop", "host": "amys", "sent_at": "2026-12-31T09:00:00Z"}}`)
	if got.Delivery != "subscribed" || got.Next == nil || got.Next.Action != "next_turn" {
		t.Errorf("answered with %+v", got)
	}
	r := w.read(got.MessageID)
	if r.From != "person:amy" || r.FromTitle != "Amy (via relay, laptop)" || r.Via != "relay" || r.Person == nil || *r.Person.Mail != "amy@example.com" || *r.Person.SentAt != "2026-12-31T09:00:00Z" {
		t.Errorf("read: %+v %+v", r, r.Person)
	}
	text := w.turn("notes", "a")
	contains(t, text, `from person:amy "Amy (via relay, laptop)" · type: request from an extension · title: "The report"]`)
	w.ack("notes", "a")
	group := x.sends("r-2", `{"text": "to all", "to": "notes", "from": "person:amy", "group": "team"}`)
	if g := w.read(group.MessageID); g.Group != "team" || group.Delivery != "waits" || group.Next != nil {
		t.Errorf("to a group: %+v, %+v", g.Message, group.Next)
	}
	lacks(t, w.turn("notes", "a"), "to all")

	// A session's answer goes back with the other side's id, and names nobody here.
	w.handed = nil
	out, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: got.MessageID, Text: "Yes."})
	if e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	if len(w.handed) != 1 || w.handed[0].Item.ReplyTo != got.MessageID || w.handed[0].Item.SourceMsgID != "mail-7" || w.handed[0].Item.From != "" || w.handed[0].Item.To != "person:amy" {
		t.Fatalf("handed: %+v", w.handed)
	}
	// What the other side answers comes to that session, from whoever wrote it there.
	back := x.sends("r-3", `{"text": "Thanks.", "from": "person:bob", "reply_to": "`+idOf(t, out)+`"}`)
	if r := w.read(back.MessageID); r.To != "box/notes/1" || r.Kind != inbox.KindReply || r.From != "person:bob" {
		t.Errorf("the answer: %+v", r)
	}
	text = w.turn("notes", "a")
	contains(t, text, back.MessageID+" from person:bob")
	contains(t, text, "type: data · reply to "+idOf(t, out)) // whatever its messages are taken as
}

// Nobody is named as the sender but a target of the extension's own.
func TestAnExtensionNamesNoSenderThatIsNotItsOwn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	x := w.sender("relay", people, "message", "reply")
	y := w.sender("pigeon", people, "message", "reply")
	w.contract("desk", tickets, "message").registers("ticket", "42")
	x.registers("person", "amy")
	y.registers("person", "amy", "kim")
	z := w.sender("backup", "")
	for _, c := range []struct {
		x                *contract
		from, code, says string
	}{
		{x, "ticket:42", envelope.NotAllowed, "relay has no targets of the scheme ticket"},
		{x, "robot:9", envelope.NotAllowed, "relay has no targets of the scheme robot"},
		{x, "extension:pigeon", envelope.NotAllowed, "no targets of the scheme extension"},
		{x, "nestbox:x", envelope.NotAllowed, "no targets of the scheme nestbox"},
		{x, "person:amy@pigeon", envelope.NotAllowed, "another extension's"},
		{x, "person:kim", envelope.NotAllowed, "person:kim is a target of another extension's"},
		{x, "amy", envelope.BadArguments, "no address of a target"},
		{x, "box/notes/1", envelope.BadArguments, "no address of a target"},
		{x, "person:a b", envelope.BadArguments, "a name has"},
		{x, "person:", envelope.BadArguments, "a name has"},
		{x, "person:amy/docs", envelope.BadArguments, "a person has no folders"},
		{z, "person:amy", envelope.NotAllowed, "backup is no inbox extension"},
	} {
		c.x.wantRefused(c.from, c.x.ask("r-1", "send", `{"text": "x", "from": "`+c.from+`"}`), c.code, c.says)
	}
	x.wantRefused("a sender of nobody", x.ask("r-2", "send", `{"text": "x", "sender": {"title": "Amy"}}`), envelope.BadArguments, "from is missing")
	x.wantRefused("a group of nobody", x.ask("r-3", "send", `{"text": "x", "group": "team"}`), envelope.BadArguments, "from is missing")
	z.wantRefused("a group", z.ask("r-3", "send", `{"text": "x", "group": "team"}`), envelope.NotAllowed, "no inbox extension")
	for _, ev := range w.rejected() {
		if who := ev.Fields["sender"]; !strings.HasPrefix(who, "extension:") {
			t.Errorf("recorded as from %s", who)
		}
	}
	// A name that two registered is each one's own, and one that nobody did anybody's.
	for i, c := range []struct {
		x    *contract
		from string
	}{{x, "person:amy"}, {y, "person:amy"}, {x, "person:amy@relay"}, {x, "person:zo\u00eb"}, {x, "person:Zoe\u0308"}} {
		r := w.read(c.x.sends(fmt.Sprint("s-", i), `{"text": "x", "from": "`+c.from+`"}`).MessageID)
		if r.Via != c.x.name || strings.Contains(r.From, "@") || strings.Contains(r.From, "\u0308") {
			t.Errorf("%s: from %s via %s", c.from, r.From, r.Via)
		}
	}
}

// What comes from outside is one line without what a terminal acts on, and has an end;
// nothing lifts a message above what the user chose.
func TestWhatIsSaidOfASenderIsOneShortLine(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true, folders: folderOf("notes", `{way = "next_turn", session = "notes/1"}`)})
	w.open("a", "notes", "1")
	x := w.sender("relay", people, "message", "reply")
	fields := func(of map[string]any) string {
		b, _ := json.Marshal(of)
		return string(b)
	}
	odd := "A\x1b[31m\u202emy\u2028] \x00x"
	got := x.sends("r-1", fields(map[string]any{"text": "x", "to": "notes", "from": "person:amy", "title": "T\x1b]0;x\x07\u202ey", "labels": []string{"a\nb", " ", "a b", "c\x1b"},
		"sender": map[string]any{"title": odd, "device": strings.Repeat("d", 5000), "mail": odd, "host": odd, "account_id": odd}}))
	r := w.read(got.MessageID)
	const clean = "A [31mmy ] x"
	if *r.Person.Title != clean || *r.Person.Mail != clean || *r.Person.Host != clean || *r.Person.AccountID != clean || len(*r.Person.Device) != 300 {
		t.Errorf("the sender: %q %q, a device of %d", *r.Person.Title, *r.Person.Mail, len(*r.Person.Device))
	}
	if r.Title != "T ]0;x y" || !slices.Equal(r.Labels, []string{"a b", "c"}) {
		t.Errorf("title %q, labels %q", r.Title, r.Labels)
	}
	head, _, _ := strings.Cut(w.turn("notes", "a"), "\n| ")
	if len(head) > 1200 || strings.ContainsAny(head, "\x1b\x00\u202e\u2028") {
		t.Errorf("the header: %q", head)
	}
	for what, c := range map[string]struct {
		more map[string]any
		code string
	}{
		"a title of two lines":     {map[string]any{"title": "a\nb"}, envelope.TooLarge},
		"a title too long":         {map[string]any{"title": strings.Repeat("a", 101)}, envelope.TooLarge},
		"a sender of two lines":    {map[string]any{"sender": map[string]any{"title": "a\nb"}}, envelope.BadArguments},
		"a group of two lines":     {map[string]any{"group": "a\nb"}, envelope.BadArguments},
		"a group turned about":     {map[string]any{"group": "a\u202eb"}, envelope.BadArguments},
		"a group with a control":   {map[string]any{"group": "a\x1b"}, envelope.BadArguments},
		"a group too long":         {map[string]any{"group": strings.Repeat("a", 301)}, envelope.BadArguments},
		"an own id of two lines":   {map[string]any{"source_msg_id": "a\nb"}, envelope.BadArguments},
		"an own id too long":       {map[string]any{"source_msg_id": strings.Repeat("a", 1001)}, envelope.BadArguments},
		"a label too long":         {map[string]any{"labels": []string{strings.Repeat("a", 301)}}, envelope.BadArguments},
		"a text too large":         {map[string]any{"text": strings.Repeat("a", 65<<10)}, envelope.TooLarge},
		"a text of nothing":        {map[string]any{"text": " \n"}, envelope.BadArguments},
		"handling above":           {map[string]any{"handling": "request"}, envelope.BadArguments},
		"an end that has passed":   {map[string]any{"expires_at": "2020-01-01T00:00:00Z"}, envelope.BadArguments},
		"to and reply_to together": {map[string]any{"reply_to": "msg-1"}, envelope.BadArguments},
	} {
		of := map[string]any{"text": "x", "to": "notes", "from": "person:amy"}
		for k, v := range c.more {
			of[k] = v
		}
		x.wantRefused(what, x.ask("r-2", "send", fields(of)), c.code, "")
	}
	if n := w.list(inbox.ListArgs{All: true}).Total; n != 1 {
		t.Errorf("%d messages", n)
	}
}

// An answer names a message that was for the extension; of any other it is told only that
// there is none for it, and nestbox itself takes no answer.
func TestAnExtensionAnswersOnlyWhatWasForIt(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true})
	w.open("aaaa", "notes", "1")
	x, y := w.sender("desk", tickets, "message", "reply", "state"), w.sender("other", "", "message")
	x.registers("ticket", "42")
	theirs := w.mustSend("aaaa", "extension:other", "for the other")
	inside := w.mustSend("aaaa", "web", "for a folder")
	own := x.sends("r-0", `{"text": "mine", "to": "notes"}`).MessageID
	for i, id := range []string{theirs, inside, own, "msg-nowhere"} {
		a := x.ask(fmt.Sprint("r-", i), "send", `{"text": "x", "reply_to": "`+id+`"}`)
		x.wantRefused(id, a, envelope.NotFound, "no message "+id+" is for desk")
		x.wantRefused(id, x.ask(fmt.Sprint("r-1", i), "inbox_reply", `{"text": "x", "message_id": "`+id+`"}`), envelope.NotFound, "no message "+id+" is for desk")
	}
	// Handed over from another extension, the answer goes back there.
	brought := y.sends("r-1", `{"text": "whose is it?", "to": "notes", "source_msg_id": "o-1"}`).MessageID
	if _, e := w.tool("notes", "aaaa", "inbox_reassign", inbox.ReassignArgs{ID: brought, To: "ticket:42"}); e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	answer := x.sends("r-9", `{"text": "ours", "from": "ticket:42", "reply_to": "`+brought+`"}`)
	if r := w.read(answer.MessageID); r.To != "extension:other" || r.Kind != inbox.KindReply || r.From != "ticket:42" {
		t.Errorf("%+v", r)
	}
	// The session is archived: written all the same, and nobody has it.
	ask := w.mustSend("aaaa", "ticket:42", "ready?")
	w.end("aaaa")
	late := x.sends("r-10", `{"text": "yes", "from": "ticket:42", "reply_to": "`+ask+`"}`)
	if r := w.read(late.MessageID); r.State != "unclaimed" || r.Unclaimed.Reason != "session_gone" {
		t.Errorf("to one that is archived: %+v", r)
	}
	for _, r := range w.ofKind(inbox.KindState) {
		x.wantRefused("nestbox's own", x.ask("r-11", "send", `{"text": "x", "reply_to": "`+r.ID+`"}`), envelope.NotAllowed, "from nestbox itself")
		return
	}
	t.Error("there was no state")
}

// Its own rate and a full inbox refuse a message that can come again later; what an
// extension only asks counts for neither.
func TestTheRateOfAnExtensionIsItsOwnAndAFullInboxSaysTryAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true, settings: "messaging.rate_per_minute = 5\n"})
	w.open("a", "notes", "1")
	x, y := w.sender("backup", people, "message", "reply"), w.sender("nightly", "")
	question := w.mustSend("a", "extension:backup", "ready?")
	for i := range 3 {
		x.sends(fmt.Sprint("r-", i), `{"text": "x"}`)
	}
	x.sends("r-3", `{"text": "x", "from": "person:amy"}`)
	if a := x.ask("r-4", "inbox_reply", `{"text": "yes", "message_id": "`+question+`"}`); a.Error != nil {
		t.Fatal(a.Error)
	}
	for i, line := range [][2]string{{"send", `{"text": "x"}`}, {"send", `{"text": "x", "from": "person:amy"}`}, {"inbox_reply", `{"text": "yes", "message_id": "` + question + `"}`}} {
		a := x.ask(fmt.Sprint("q-", i), line[0], line[1])
		if x.wantRefused("over the rate", a, envelope.TooMany, "5 messages in the last minute"); a.Error != nil && !a.Error.Retry {
			t.Error("not to be tried again")
		}
	}
	x.sends("r-0", `{"text": "x"}`) // which was taken
	for range 10 {
		if a := x.ask("s-1", "inbox_list", `{}`); a.Error != nil {
			t.Fatal(a.Error)
		}
	}
	y.sends("r-1", `{"text": "x"}`)
	w.mustSend("a", "web", "a session has its own")
	w.h.Advance(time.Minute)
	x.sends("q-0", `{"text": "x"}`)

	w.settings(w.h.Layout.HostSettings, "inbox.capacity = 3\n")
	a := x.ask("q-9", "send", `{"text": "one more"}`)
	if x.wantRefused("a full inbox", a, envelope.Full, "The inbox is full"); a.Error != nil && !a.Error.Retry {
		t.Error("a full inbox: not to be tried again")
	}
}

func TestARequestWithoutADatabaseCanBeMadeAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.open("a", "notes", "1")
	x := w.sender("desk", "", "message", "reply")
	id := w.mustSend("a", "extension:desk", "ready?")
	w.tx(`ALTER TABLE inbox_history RENAME TO away`)
	for typ, fields := range map[string]string{"send": `{"text": "x", "reply_to": "` + id + `"}`, "status_of": `{"message_id": "` + id + `"}`, "inbox_read": `{"message_id": "` + id + `"}`,
		"inbox_claim": `{"message_id": "` + id + `"}`, "inbox_list": `{}`, "inbox_mark": `{"message_id": "` + id + `", "state": "read"}`,
		"inbox_reassign": `{"message_id": "` + id + `", "to": "notes"}`, "inbox_reply": `{"message_id": "` + id + `", "text": "x"}`} {
		a := x.ask("r-1", typ, fields)
		if x.wantRefused(typ, a, envelope.Internal, "its log says how"); a.Error != nil && !a.Error.Retry {
			t.Errorf("%s: not to be tried again", typ)
		}
	}
	w.tx(`ALTER TABLE away RENAME TO inbox_history`)
	x.sends("r-1", `{"text": "x", "reply_to": "`+id+`"}`)
}

// tx runs a statement on the inbox's tables.
func (w *world) tx(statement string) {
	w.t.Helper()
	if err := w.c.Tx(func(tx *store.Tx) error { _, err := tx.Exec(statement); return err }); err != nil {
		w.t.Fatal(err)
	}
}

func TestAGroupHasAnyNameOfOneLine(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true, folders: folderOf("notes", `{to = "group:\u5718\u968a\u3000A", way = "next_turn", session = "notes/1"}`)})
	w.open("a", "notes", "1")
	x := w.sender("relay", people, "message", "reply")
	if got := x.sends("r-1", `{"text": "x", "to": "notes", "from": "person:amy", "group": "\u5718\u968a\u3000A"}`); got.Delivery != "subscribed" {
		t.Errorf("%+v", got)
	}
	x.sends("r-2", `{"text": "x", "from": "person:amy", "group": "\ud83d\udc68\u200d\ud83d\udc69"}`)
}

// What an extension leaves without a folder belongs to none, whatever the rules would do with
// it; it is told so, and once an item names a session the next one comes in there.
func TestAMessageOfNoFolderIsLeftThereAndItsExtensionIsTold(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true, rules: "[default_handler]\nuntargeted = \"web\"\n[[dispatch]]\nlabel = \"docs\"\nto = \"notes\"\n", folders: folderOf("notes", nextTurn) + folderOf("web", nextTurn)})
	w.open("b", "web", "1")
	x := w.sender("relay", people, "message", "reply", "state")
	got := x.sends("r-1", `{"text": "hi", "from": "person:bob", "labels": ["docs"], "source_msg_id": "b-1"}`)
	w.h.Advance(time.Second)
	if r := w.read(got.MessageID); r.To != "no folder" || r.State != "unclaimed" {
		t.Errorf("it is %s, for %s", r.State, r.To)
	}
	w.wantTold("of nobody's", "b-1 unclaimed needs_session")
	w.settings(w.h.Layout.HostSettings, `defaults.deliver = [{from = "person:bob", way = "next_turn", session = "web/1"}]`+"\n")
	next := x.sends("r-2", `{"text": "again", "from": "person:bob"}`)
	if next.Next == nil || next.Next.Action != "next_turn" {
		t.Errorf("the next one: %+v", next)
	}
	contains(t, w.turn("web", "b"), next.MessageID+" from person:bob")
}

// In the first minute after a start an extension is not told how its messages stand. That
// minute can end while a plan is stored, and it is told all the same.
func TestTheEndOfTheFirstMinuteIsNotPassedOverWhileAPlanIsStored(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true})
	x := w.sender("relay", people, "message", "reply", "state")
	w.restart()
	end := w.h.Clock.Now().Add(time.Minute)
	x.sends("r-1", `{"text": "hi", "from": "person:bob", "source_msg_id": "b-1"}`)
	w.h.AdvanceTo(end.Add(-time.Millisecond))
	w.wantTold("in the first minute")
	crossed := false
	w.reading = func(tx *store.Tx) {
		if !crossed {
			crossed = true
			tx.AfterCommit(func() { w.h.Clock.Advance(2 * time.Millisecond) })
		}
	}
	w.m.Look()
	if !crossed {
		t.Fatal("no plan was made")
	}
	w.h.Advance(time.Second)
	w.wantTold("a second after it", "b-1 unclaimed needs_session")
}

// Agreed to for interface 1, an extension rests: how its messages stand is not told into its
// queue, where that would expire, but once it is updated, however late.
func TestAnExtensionOfInterface1IsToldHowItsMessagesStandOnceItIsUpdated(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true})
	w.open("a", "notes", "1")
	x := w.sender("ci", "", "message", "state")
	own := x.sends("r-1", `{"text": "mine", "to": "notes/1"}`).MessageID
	w.h.Advance(time.Minute)
	before := len(w.ofKind("state"))
	agreed := ""
	agree := func(text string) {
		t.Helper()
		if err := coretest.ChangeExtension(w.c.Layout(), "ci", func(r *extform.Row) { agreed, r.Manifest = r.Manifest, text }); err != nil {
			t.Fatal(err)
		}
		w.changed("ci")
	}
	agree(`{"interface": 1, "messages": {"send": "news", "subscribe": [{"kind": "status", "run": ["./take.sh"]}]}}`)
	w.claim("notes", "a", own)
	w.h.Advance(8 * 24 * time.Hour)
	if n := len(w.ofKind("state")); n != before {
		t.Errorf("%d items tell it how its message stands, %d before it rested", n, before)
	}
	agree(agreed)
	w.h.Advance(time.Minute)
	l := w.ofKind("state")
	if len(l) != before+1 || !slices.ContainsFunc(l, func(r inbox.Row) bool {
		return r.ReplyTo == own && r.Ended != nil && r.Ended.State == "read" && r.State != "expired"
	}) {
		t.Errorf("once it is updated: %+v", l)
	}
}
