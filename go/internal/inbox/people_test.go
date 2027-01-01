package inbox_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
)

// inboxExt installs an inbox extension that carries messages to people for
// the sessions of from (none: of every folder), with its own limit maxKB (0:
// none), taking state changes with state; it returns the credential.
func (w *world) inboxExt(name string, state bool, maxKB int, from ...string) string {
	w.t.Helper()
	lay := w.c.Layout()
	hash, err := coretest.IssueCredential(lay, name)
	if err != nil {
		w.t.Fatal(err)
	}
	s := extform.Sending{Credential: hash, Folders: []string{"notes", "web"}, Handling: extform.HandlingData, From: extform.Allowed{All: len(from) == 0, Folders: from},
		Subscribe: []manifest.Take{{Kind: "message", Run: []string{"./relay"}}, {Kind: "reply", Run: []string{"./relay"}}},
		Inbox:     &manifest.Inbox{Schemes: []manifest.Scheme{{Scheme: manifest.SchemePerson, Names: []string{"person", "people"}}}, MaxTextKB: maxKB}}
	if state {
		s.Subscribe = append(s.Subscribe, manifest.Take{Kind: "state", Run: []string{"./relay"}})
	}
	if err := coretest.SaveExtension(lay, name, extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: "/x/" + name}, Messages: &s}); err != nil {
		w.t.Fatal(err)
	}
	return extform.Credential(lay, name)
}

// people registers the people of an extension, by their names.
func (w *world) people(name string, people ...string) {
	w.t.Helper()
	(&contract{w: w, name: name}).registers(manifest.SchemePerson, people...)
}

// What an extension registered stays while it rests, whatever else changes;
// once its manifest has no inbox any more it goes.
func TestTheTargetsOfAnExtensionThatRestsStay(t *testing.T) {
	w := newWorld(t, opt{keep: true})
	dir := t.TempDir()
	write := func(more string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(`{"interface": 2, "name": "link", "version": "1.0.0", "brief": "b",
			"commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]`+more+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`, "messages": {"subscribe": [{"kind": "message", "run": ["sh"]}]}, "inbox": {"schemes": [{"scheme": "ticket", "names": ["ticket", "tickets"]}]}`)
	if err := coretest.SaveExtension(w.c.Layout(), "link", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir}}); err != nil {
		t.Fatal(err)
	}
	if err := w.c.Tx(func(tx *store.Tx) error {
		return core.Extensions(w.c).SetTargets(tx, "link", "ticket", []extform.Target{{Scheme: "ticket", Name: "42"}})
	}); err != nil {
		t.Fatal(err)
	}
	changed := func() (n int) {
		t.Helper()
		core.Extensions(w.c).Changed("link")
		w.h.Settle()
		if err := w.c.Tx(func(tx *store.Tx) error {
			all, err := core.Extensions(w.c).Targets(tx)
			n = len(all["link"])
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := changed(); n != 1 {
		t.Errorf("%d while it rests", n)
	}
	if got := w.targets(); strings.Contains(fmt.Sprint(got), "ticket") || len(got.Extensions) != 0 {
		t.Errorf("sessions are shown what they cannot write to yet: %+v", got)
	}
	// While its manifest cannot be read, nothing is known against them.
	write(`, "messages": `)
	if n := changed(); n != 1 {
		t.Errorf("%d while its manifest is broken", n)
	}
	if err := os.Rename(dir, dir+"-away"); err != nil {
		t.Fatal(err)
	}
	if n := changed(); n != 1 {
		t.Errorf("%d while its folder is away", n)
	}
	if err := os.Rename(dir+"-away", dir); err != nil {
		t.Fatal(err)
	}
	write(`, "optional": ["messages", "inbox"], "messages": {"subscribe": [{"kind": "message", "run": ["sh"]}]}, "inbox": {"schemes": [{"scheme": "ticket", "names": ["ticket", "tickets"]}]}`)
	if n := changed(); n != 1 {
		t.Errorf("%d while its inbox is passed over", n)
	}
	write(`, "messages": {"subscribe": [{"kind": "message", "run": ["sh"]}]}, "inbox": {"schemes": [{"scheme": "note", "names": ["note", "notes"]}]}`)
	if n := changed(); n != 0 {
		t.Errorf("%d of a scheme that it declares no more", n)
	}
	if err := w.c.Tx(func(tx *store.Tx) error {
		return core.Extensions(w.c).SetTargets(tx, "link", "note", []extform.Target{{Scheme: "note", Name: "ideas"}})
	}); err != nil {
		t.Fatal(err)
	}
	write("")
	if n := changed(); n != 0 {
		t.Errorf("%d without an inbox", n)
	}
}

func TestASessionWhoseIDHasAColonIsWrittenToAndAnswered(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.open("a", "notes", "1")
	w.open("pid:629", "web", "1")
	w.inboxExt("relay", false, 0)
	if _, e := w.sendTool("notes", "a", "pid:629", "hi"); e != nil {
		t.Errorf("written to: %v", e)
	}
	id := w.mustSend("pid:629", "notes", "are you there?")
	if _, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: id, Text: "yes"}); e != nil {
		t.Errorf("answered: %v", e)
	}
}

func TestAnAddressOfASchemeThatNobodyDeclaresIsNoOtherHost(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.open("a", "notes", "1")
	for _, installed := range []bool{false, true} {
		if installed {
			w.inboxExt("relay", false, 0) // it registered nobody
			if got := w.targets(); len(got.Extensions) != 0 {
				t.Errorf("one without targets is listed: %+v", got.Extensions)
			}
		}
		for _, to := range []string{"ticket:42", "ticket:42/docs", "ticket:42/docs/2"} {
			_, e := w.sendTool("notes", "a", to, "hi")
			if e == nil || e.Message != "This host has no folder or session "+to+"; nothing was sent." {
				t.Errorf("%s, an inbox extension %v: %v", to, installed, e)
			}
		}
	}
	for _, ev := range w.h.EventsOf("message_rejected") {
		if s := fmt.Sprint(ev); strings.Contains(s, "box/ticket") {
			t.Errorf("recorded as a folder of this host: %s", s)
		}
	}
}

// progress is how far the extension says that a message has come; false for one that was not
// handed to it.
func (w *world) progress(extension, id, state, note string) (handed bool) {
	w.t.Helper()
	if err := w.c.Tx(func(tx *store.Tx) (err error) {
		handed, err = core.Extensions(w.c).(interface {
			Progressed(tx *store.Tx, name, id, state, note string) (bool, error)
		}).Progressed(tx, extension, id, state, note)
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	return handed
}

func (w *world) targets() inbox.TargetsReply {
	w.t.Helper()
	var out inbox.TargetsReply
	w.h.Decode(w.h.Call(coretest.Terminal(), false, inbox.OpTargets, inbox.TargetsArgs{}), &out)
	return out
}

func TestWithoutAnInboxExtensionNothingOfPeopleRunsAndAPersonIsNamedNowhere(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.open("a", "notes", "1")
	if _, e := w.sendTool("notes", "a", "person:amy", "hi"); e == nil || e.Code != "message_target_unknown" ||
		!strings.Contains(e.Message, "This host has no folder or session person:amy") || strings.Contains(e.Message, "inbox_targets") {
		t.Fatalf("to a person: %v", e)
	}
	// Another host's folder is kept as not supported yet, as before.
	text, e := w.sendTool("notes", "a", "laptop/notes", "hi")
	if e != nil || !strings.Contains(text, "Not supported yet") {
		t.Fatalf("another host: %q %v", text, e)
	}
	if got := w.targets(); len(got.Extensions) != 0 || len(got.Rows) != 3 || got.Rows[0].Target != "entry" || got.Rows[1].Via != nil {
		t.Fatalf("targets: %+v", got)
	}
	// An extension that is no inbox extension writes no person's message.
	w.takes("notes2", []string{"message"})
	if _, e := w.apiSend(sent{From: "notes2", To: "notes", Text: "x", Of: "person:amy"}); e == nil || e.Exit != api.ExitNotAllowed {
		t.Fatalf("a person's: %v", e)
	}
	if len(w.handed) != 0 {
		t.Fatalf("handed: %+v", w.handed)
	}
}

func TestASessionWritesToPeopleThroughTheInboxExtensionOneMessageToEachOrNone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	w.inboxExt("relay", false, 1, "notes")
	if err := w.c.Tx(func(tx *store.Tx) error {
		return core.Extensions(w.c).SetTargets(tx, "relay", "person", []extform.Target{{Scheme: "person", Name: "amy", Title: "Amy"}, {Scheme: "person", Name: "bob"}})
	}); err != nil {
		t.Fatal(err)
	}
	got := w.targets()
	if len(got.Extensions) != 1 || got.Extensions[0].Name != "relay" || len(got.Rows) != 5 || got.Rows[3].Target != "person:amy" ||
		*got.Rows[3].Via != "relay" || *got.Rows[3].Title != "Amy" || got.Rows[4].Target != "person:bob" || got.Rows[4].Title != nil {
		t.Fatalf("targets: %+v", got)
	}
	text, e := w.tool("notes", "a", "inbox_targets", struct{}{})
	if e != nil || !strings.Contains(text, "person:amy  relay  Amy") {
		t.Fatalf("the tool: %q %v", text, e)
	}
	// Each target is checked first; one refused refuses all.
	for name, c := range map[string][2]any{
		"unknown":   {[]string{"person:amy", "person:zed"}, "call inbox_targets"},
		"a folder":  {[]string{"person:bob", "person:amy/notes"}, "A person has no folders: write person:amy"},
		"too large": {[]string{"web", "person:bob"}, "over the 1 KB extension relay allows"},
	} {
		body := "hi"
		if name == "too large" {
			body = strings.Repeat("x", 2000)
		}
		_, e := w.tool("notes", "a", "inbox_send", map[string]any{"to": c[0], "text": body})
		w.h.Settle()
		if e == nil || !strings.Contains(e.Message, c[1].(string)) {
			t.Errorf("%s: %v", name, e)
		}
	}
	if l := w.list(inbox.ListArgs{All: true, Folder: "*", State: "read"}); len(l.Messages) != 0 || len(w.handed) != 0 {
		t.Fatalf("written after a refusal: %+v", l.Messages)
	}
	// Who may write to people is the extension's row.
	if _, e := w.sendTool("web", "b", "person:amy", "hi"); e == nil || !strings.Contains(e.Message, "may not write to people through extension relay") {
		t.Fatalf("another folder: %v", e)
	}
	text, e = w.tool("notes", "a", "inbox_send", map[string]any{"to": []string{"person:amy", "person:bob"}, "text": "lunch?"})
	w.h.Settle()
	if e != nil || strings.Count(text, "msg-") != 2 {
		t.Fatalf("two: %q %v", text, e)
	}
	if len(w.handed) != 2 || w.handed[0].Extension != "relay" || w.handed[0].Item.To != "person:amy" || w.handed[0].Item.Kind != "message" ||
		w.handed[1].Item.To != "person:bob" || w.handed[0].Item.From != "" {
		t.Fatalf("handed: %+v", w.handed)
	}
	id := w.handed[0].ID
	if r := w.read(id); r.Via != "relay" || r.Target.Type != "person" || r.Remote == nil || r.Remote.State != "held" || r.State != "read" {
		t.Fatalf("the message: %+v", r)
	}
	// The extension says how far it has come; the sender sees it.
	if !w.progress("relay", id, "delivered", "on her phone") {
		t.Fatal("not handed to it")
	}
	if r := w.read(id).Remote; r.State != "delivered" || r.Note != "on her phone" {
		t.Fatalf("remote: %+v", r)
	}
	status, _ := w.tool("notes", "a", "inbox_sent_status", messaging.StatusArgs{ID: id})
	contains(t, status, "delivery: delivered (on her phone)")
	if !w.progress("relay", id, "unclaimed", "no session") || w.read(id).Remote.State != "unclaimed" || w.read(id).Remote.Note != "no session" {
		t.Fatalf("then: %+v", w.read(id).Remote)
	}
	if w.progress("other", id, "read", "") || w.progress("relay", "msg-nosuch", "read", "") || w.progress("relay", w.mustSend("a", "web", "x"), "read", "") {
		t.Fatal("a message that was not handed to it")
	}
	// A list of one is that one target.
	text, e = w.tool("notes", "a", "inbox_send", map[string]any{"to": []string{"person:amy"}, "text": "hi"})
	w.h.Settle()
	if e != nil || !strings.Contains(text, "sent to person:amy") || len(w.handed) != 3 || w.handed[2].Item.To != "person:amy" {
		t.Fatalf("%q %v %+v", text, e, w.handed)
	}
	// A second inbox extension registering the same name makes it ambiguous.
	w.inboxExt("pigeon", false, 0)
	w.people("pigeon", "amy")
	if _, e := w.sendTool("notes", "a", "person:amy", "hi"); e == nil || e.Code != "message_target_ambiguous" || !strings.Contains(e.Message, "pigeon and relay") {
		t.Fatalf("ambiguous: %v", e)
	}
}

func TestAPersonsMessageComesInAndTheAnswersAndStateChangesGoBackThroughItsExtension(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true})
	w.open("a", "notes", "1")
	w.inboxExt("relay", true, 0)
	got, e := w.apiSend(sent{From: "relay", To: "notes", Text: "the report is ready", ID: "srv-9",
		Of: "person:amy", Sender: &envelope.Sender{Title: "Amy", Device: "laptop"}})
	if e != nil {
		t.Fatal(e)
	}
	row := w.read(got.ID)
	if row.Source.Type != "person" || row.From != "person:amy" || row.FromTitle != "Amy (via relay, laptop)" || row.Via != "relay" ||
		row.Person == nil || *row.Person.Device != "laptop" || row.Person.Mail != nil || row.Remote != nil {
		t.Fatalf("the row: %+v", row)
	}
	if l := w.list(inbox.ListArgs{From: "person:amy", Folder: "*"}); len(l.Messages) != 1 {
		t.Fatalf("by sender: %+v", l.Messages)
	}
	// Taking it hands its new state back: it is read once a session has it.
	if _, e := w.tool("notes", "a", "inbox_claim", inbox.IDArgs{ID: got.ID}); e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	if len(w.handed) != 2 || w.handed[0].Item.State != "unclaimed" || w.handed[1].Item.Kind != "state" || w.handed[1].Item.State != "read" ||
		w.handed[1].Item.ReplyTo != got.ID || w.handed[1].Item.SourceMsgID != "srv-9" {
		t.Fatalf("the state item: %+v", w.handed)
	}
	// The session's reply goes back as an item of the kind reply.
	text, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: got.ID, Text: "thanks"})
	w.h.Settle()
	if e != nil {
		t.Fatal(e)
	}
	var reply bool
	for _, h := range w.handed[1:] {
		if h.Item.Kind == "reply" {
			reply = h.Item.To == "person:amy" && h.Item.SourceMsgID == "srv-9" && h.Item.Text == "thanks"
		}
	}
	if !reply {
		t.Fatalf("after the reply %q: %+v", text, w.handed)
	}
	// The other side answers the reply.
	replyID := idOf(t, text)
	back, e := w.apiSend(sent{From: "relay", ReplyTo: replyID, Text: "welcome",
		Of: "person:amy"})
	if e != nil || w.read(back.ID).To != "box/notes/1" || w.read(back.ID).Kind != "reply" {
		t.Fatalf("the answer: %+v %v", back, e)
	}
	// Deleting it tells the extension too.
	n := len(w.handed)
	r := w.h.Call(coretest.Terminal(), true, inbox.KindDelete, inbox.IDArgs{ID: back.ID})
	var p change.Proposed
	w.h.Decode(r, &p)
	if ok := w.h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID}); !ok.OK {
		t.Fatal(ok.Error)
	}
	w.h.Settle()
	if len(w.handed) <= n || w.handed[len(w.handed)-1].Item.State != "deleted" {
		t.Fatalf("deleted: %+v", w.handed[n:])
	}
	// Removed: its people go, and a reply to what it brought in is refused.
	w.people("relay", "amy")
	if err := coretest.RemoveExtension(w.c.Layout(), "relay"); err != nil {
		t.Fatal(err)
	}
	w.changed("relay")
	if got := w.targets(); len(got.Extensions) != 0 || len(got.Rows) != 3 {
		t.Fatalf("targets after the removal: %+v", got)
	}
	if _, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: got.ID, Text: "again"}); e == nil || e.Code != "message_extension_removed" {
		t.Fatalf("a reply after the removal: %v", e)
	}
	// So is one to what came from a target of a scheme that nobody declares any more.
	if err := w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE inbox_messages SET source_address = 'ticket:9' WHERE id = ?`, got.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: got.ID, Text: "again"}); e == nil || e.Code != "message_extension_removed" {
		t.Fatalf("a reply to another scheme's: %v", e)
	}
}

func TestAPersonsMessageWithoutAStateEntryHandsNothingBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.inboxExt("relay", false, 0)
	got, e := w.apiSend(sent{From: "relay", Text: "hi", Of: "person:amy"})
	if e != nil || w.read(got.ID).To != "no folder" {
		t.Fatalf("untargeted: %+v %v", got, e)
	}
	w.mark(got.ID, "read")
	if len(w.handed) != 0 {
		t.Fatalf("handed: %+v", w.handed)
	}
	// The same own id from two inbox extensions is two messages.
	w.inboxExt("relay", false, 0)
	w.inboxExt("pigeon", false, 0)
	one, e1 := w.apiSend(sent{From: "relay", Text: "x", ID: "7", Of: "person:amy"})
	two, e2 := w.apiSend(sent{From: "pigeon", Text: "x", ID: "7", Of: "person:amy"})
	if e1 != nil || e2 != nil || two.Duplicate || one.ID == two.ID {
		t.Fatalf("%+v %v %+v %v", one, e1, two, e2)
	}
}

func TestTheRefusalsOfAnInboxExtensionSayWhatToDo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.open("a", "notes", "1")
	w.inboxExt("relay", false, 1)
	w.people("relay", "amy")
	if _, e := w.sendTool("notes", "a", "extension:relay", "hi"); e != nil {
		t.Fatalf("to the extension itself: %v", e)
	}
	if _, e := w.sendTool("notes", "a", "person:amy", strings.Repeat("x", 2000)); e == nil || !strings.Contains(e.Message, "shorten the message or split it") {
		t.Fatalf("too large: %v", e)
	}
	_, e := w.tool("notes", "a", "inbox_send", map[string]any{"to": []string{"web", "person:zed"}, "text": "x"})
	if e == nil || !strings.HasPrefix(e.Message, "To person:zed: ") {
		t.Fatalf("which target: %v", e)
	}
	// An entry that takes only some labels says so.
	lay := w.c.Layout()
	s, _ := coretest.SendingOf(lay, "relay")
	s.Subscribe[0].Label = []string{"urgent"}
	if err := coretest.SaveExtension(lay, "relay", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: "/x/relay"}, Messages: &s}); err != nil {
		t.Fatal(err)
	}
	if _, e := w.sendTool("notes", "a", "person:amy", "hi"); e == nil || !strings.Contains(e.Message, "takes only messages labelled urgent") {
		t.Fatalf("labels: %v", e)
	}
	// Removed before it took a message: the progress says so.
	w.ends = func(handover.Task) extform.Outcome {
		return extform.Outcome{End: extform.Later, Reason: "offline"}
	}
	text, e := w.sendTool("notes", "a", "person:amy", "hi", "urgent")
	if e != nil {
		t.Fatal(e)
	}
	id := idOf(t, text)
	if err := coretest.RemoveExtension(w.c.Layout(), "relay"); err != nil {
		t.Fatal(err)
	}
	w.changed("relay")
	if r := w.read(id); r.State != "failed" || r.Remote == nil || r.Remote.State != "failed" || r.Remote.Note != "the extension was removed" {
		t.Fatalf("%+v", r)
	}
}

func TestAPersonsMessageComesInWhereASubscriptionNamesThePerson(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: folderOf("notes", `{from = "person:amy", way = "next_turn", session = "notes/1"}`) + webs})
	w.open("a", "notes", "1")
	w.inboxExt("relay", false, 0)
	amy, e := w.apiSend(sent{From: "relay", To: "notes", Text: "from amy", Of: "person:amy", Sender: &envelope.Sender{Title: "Amy"}})
	if e != nil || amy.Delivery != inbox.DeliverySubscribed {
		t.Fatalf("%+v %v", amy, e)
	}
	bob, e := w.apiSend(sent{From: "relay", To: "notes", Text: "from bob", Of: "person:bob"})
	if e != nil || bob.Delivery != inbox.DeliveryWaits {
		t.Fatalf("%+v %v", bob, e)
	}
	text := w.turn("notes", "a")
	contains(t, text, "from person:amy \"Amy (via relay)\"")
	lacks(t, text, "from bob")
}

// An item that names a session is for that one alone: an answer to another waits in the
// inbox, as its sender is told, until an item for replies brings it in there.
func TestAPersonsAnswerWaitsUntilAnItemForRepliesBringsItIntoTheSessionThatWrote(t *testing.T) {
	t.Parallel()
	const kims = `{from = "person:kim", way = "automatic", session = "notes/3"}`
	w := lineWorld(t, "defaults.deliver = ["+kims+"]\n")
	w.idle("n3", "notes", "3", 0)
	w.inboxExt("pigeon", false, 0)
	w.people("pigeon", "kim")
	asked := func() (told, answer string) {
		t.Helper()
		told, e := w.sendTool("notes", "n1", "person:kim", "which branch?")
		if e != nil {
			t.Fatal(e)
		}
		r, e := w.apiSend(sent{From: "pigeon", ReplyTo: idOf(t, told), Text: "main", Of: "person:kim"})
		if e != nil {
			t.Fatal(e)
		}
		return told, r.ID
	}
	const waits = "An answer will wait in the inbox."
	told, first := asked()
	contains(t, told, waits)
	w.wantLines(0, "without an item for replies")
	if s, next := w.state(first), w.next(first); s != "unread" || next != "manual" {
		t.Errorf("the answer is %s, next %q", s, next)
	}
	w.mark(first, "read")
	w.settings(w.h.Layout.HostSettings, "defaults.deliver = ["+kims+`, {from = "person:kim", kind = "reply", way = "automatic"}]`+"\n")
	told, second := asked()
	lacks(t, told, waits)
	w.wantLines(1, "with one")
	contains(t, w.lineTaken("notes", "n1"), second)
}

// While no item brings an answer in, the sender is told that it would wait; once the
// extension is removed, the person is no target any more.
func TestAPersonIsWrittenToWhileTheirExtensionIsInstalled(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.inboxExt("relay", false, 0)
	w.people("relay", "amy")
	text, e := w.sendTool("notes", "a", "person:amy", "lunch?")
	if e != nil {
		t.Fatal(e)
	}
	contains(t, text, "An answer will wait in the inbox.")
	if err := coretest.RemoveExtension(w.c.Layout(), "relay"); err != nil {
		t.Fatal(err)
	}
	w.changed("relay")
	if text, e := w.sendTool("notes", "a", "person:amy", "lunch?"); e == nil || e.Code != "message_target_unknown" {
		t.Errorf("after the removal: %q %v", text, e)
	}
}
