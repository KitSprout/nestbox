package inbox_test

import (
	"os"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/extension"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/messaging"
)

// inboxExt installs an inbox extension that carries messages to people for
// the sessions of from (none: of every folder), with its own limit maxKB (0:
// none), taking state changes with state; it returns the credential.
func (w *world) inboxExt(name string, state bool, maxKB int, from ...string) string {
	w.t.Helper()
	lay := w.c.Layout()
	hash, err := extension.IssueCredential(lay, name)
	if err != nil {
		w.t.Fatal(err)
	}
	s := extension.Sending{Credential: hash, Handling: extension.HandlingData, From: extension.Allowed{All: len(from) == 0, Folders: from},
		Subscribe: []extension.Take{{Kind: "message", Run: []string{"./relay"}}, {Kind: "reply", Run: []string{"./relay"}}},
		Inbox:     &extension.Inbox{Kinds: []string{extension.KindPerson}, MaxTextKB: maxKB}}
	if state {
		s.Subscribe = append(s.Subscribe, extension.Take{Kind: "state", Run: []string{"./relay"}})
	}
	if err := extension.Save(lay, name, extension.Record{Source: extension.Source{Kind: extension.FromFolder, Address: "/x/" + name}, Messages: &s}); err != nil {
		w.t.Fatal(err)
	}
	return extension.Credential(lay, name)
}

// people registers an extension's people.
func (w *world) people(name, cred string, people ...extension.Person) *api.Error {
	w.t.Helper()
	r := w.h.Call(coretest.Other(), false, inbox.OpAPIPeople, extension.PeopleArgs{From: name, Credential: cred, People: people})
	w.h.Settle()
	if !r.OK {
		return r.Error
	}
	return nil
}

func (w *world) progress(a extension.ProgressArgs) *api.Error {
	w.t.Helper()
	r := w.h.Call(coretest.Other(), false, inbox.OpAPIProgress, a)
	if !r.OK {
		return r.Error
	}
	return nil
}

func (w *world) targets() inbox.TargetsReply {
	w.t.Helper()
	var out inbox.TargetsReply
	w.h.Decode(w.h.Call(coretest.Terminal(), false, inbox.OpTargets, inbox.TargetsArgs{}), &out)
	return out
}

func TestWithoutAnInboxExtensionNothingOfPeopleRunsAndAPersonIsNamedNowhere(t *testing.T) {
	w := newWorld(t, opt{keep: true})
	w.open("a", "notes", "1")
	cred := w.takes("notes2", []string{"message"})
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
	// An extension that is no inbox extension registers nobody and writes no person's message.
	if e := w.people("notes2", cred, extension.Person{Name: "amy"}); e == nil || e.Exit != api.ExitNotAllowed {
		t.Fatalf("people: %v", e)
	}
	if _, e := w.apiSend(inbox.APISendArgs{From: "notes2", Credential: cred, To: "notes", Text: "x", Person: &extension.PersonInput{Name: "amy"}}); e == nil ||
		e.Exit != api.ExitNotAllowed {
		t.Fatalf("--person: %v", e)
	}
	if len(w.handed) != 0 {
		t.Fatalf("handed: %+v", w.handed)
	}
}

func TestASessionWritesToPeopleThroughTheInboxExtensionOneMessageToEachOrNone(t *testing.T) {
	w := newWorld(t, opt{keep: true})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	cred := w.inboxExt("relay", false, 1, "notes")
	if e := w.people("relay", cred, extension.Person{Name: "amy", Title: "Amy", Folders: []string{"docs"}}, extension.Person{Name: "bob"}); e != nil {
		t.Fatal(e)
	}
	got := w.targets()
	if len(got.Extensions) != 1 || got.Extensions[0].Name != "relay" || len(got.Rows) != 6 || got.Rows[3].Target != "person:amy" ||
		*got.Rows[3].Via != "relay" || *got.Rows[3].Title != "Amy" || got.Rows[4].Target != "person:amy/docs" || got.Rows[5].Title != nil {
		t.Fatalf("targets: %+v", got)
	}
	text, e := w.tool("notes", "a", "inbox_targets", struct{}{})
	if e != nil || !strings.Contains(text, "person:amy/docs (Amy)") {
		t.Fatalf("the tool: %q %v", text, e)
	}
	// Each target is checked first; one refused refuses all.
	for name, c := range map[string][2]any{
		"unknown":    {[]string{"person:amy", "person:zed"}, "call inbox_targets"},
		"other host": {[]string{"person:amy", "laptop/notes"}, "person:laptop/notes"},
		"too large":  {[]string{"web", "person:bob"}, "over the 1 KB extension relay allows"},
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
	if l := w.list(inbox.ListArgs{All: true, Folder: "*", State: "done"}); len(l.Messages) != 0 || len(w.handed) != 0 {
		t.Fatalf("written after a refusal: %+v", l.Messages)
	}
	// Who may write to people is the extension's row.
	if _, e := w.sendTool("web", "b", "person:amy", "hi"); e == nil || !strings.Contains(e.Message, "may not write to people through extension relay") {
		t.Fatalf("another folder: %v", e)
	}
	text, e = w.tool("notes", "a", "inbox_send", map[string]any{"to": []string{"person:amy/docs", "person:bob"}, "text": "lunch?"})
	w.h.Settle()
	if e != nil || strings.Count(text, "msg-") != 2 {
		t.Fatalf("two: %q %v", text, e)
	}
	if len(w.handed) != 2 || w.handed[0].Extension != "relay" || w.handed[0].Form.To != "person:amy/docs" || w.handed[0].Form.Kind != "message" ||
		w.handed[1].Form.To != "person:bob" || w.handed[0].Form.From != "box/notes/1" {
		t.Fatalf("handed: %+v", w.handed)
	}
	id := w.handed[0].ID
	if r := w.read(id); r.Via != "relay" || r.Target.Type != "person" || r.Remote == nil || r.Remote.State != "held" || r.State != "done" {
		t.Fatalf("the message: %+v", r)
	}
	// The extension says how far it has come; the sender sees it.
	if e := w.progress(extension.ProgressArgs{From: "relay", Credential: cred, ID: id, State: "delivered", Note: "on\nher phone"}); e != nil {
		t.Fatal(e)
	}
	if r := w.read(id).Remote; r.State != "delivered" || r.Note != "on her phone" {
		t.Fatalf("remote: %+v", r)
	}
	status, _ := w.tool("notes", "a", "inbox_sent_status", messaging.StatusArgs{ID: id})
	contains(t, status, "at the person: delivered (on her phone)")
	if e := w.progress(extension.ProgressArgs{From: "relay", Credential: cred, ID: id, State: "lost"}); e == nil || e.Exit != api.ExitUsage {
		t.Fatalf("a state outside the list: %v", e)
	}
	plain := w.mustSend("a", "web", "x")
	if e := w.progress(extension.ProgressArgs{From: "relay", Credential: cred, ID: plain, State: "read"}); e == nil || e.Exit != api.ExitNotAllowed {
		t.Fatalf("not handed to it: %v", e)
	}
	// A second inbox extension registering the same name makes it ambiguous.
	cred2 := w.inboxExt("pigeon", false, 0)
	if e := w.people("pigeon", cred2, extension.Person{Name: "amy"}); e != nil {
		t.Fatal(e)
	}
	if _, e := w.sendTool("notes", "a", "person:amy", "hi"); e == nil || e.Code != "message_target_ambiguous" || !strings.Contains(e.Message, "pigeon and relay") {
		t.Fatalf("ambiguous: %v", e)
	}
	// A list with a bad name is refused whole.
	if e := w.people("pigeon", cred2, extension.Person{Name: "ok"}, extension.Person{Name: "a b"}); e == nil || e.Exit != api.ExitUsage ||
		!strings.Contains(e.Message, "person 2 (a b)") {
		t.Fatalf("a bad list: %v", e)
	}
}

func TestAPersonsMessageComesInAndTheAnswersAndStateChangesGoBackThroughItsExtension(t *testing.T) {
	w := newWorld(t, opt{keep: true})
	w.open("a", "notes", "1")
	cred := w.inboxExt("relay", true, 0)
	got, e := w.apiSend(inbox.APISendArgs{From: "relay", Credential: cred, To: "notes", Text: "the report is ready", ID: "srv-9",
		Person: &extension.PersonInput{Name: "amy", Title: "Amy", Device: "laptop"}})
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
	// Reading it hands its new state back: information only, it is done once read.
	if _, e := w.tool("notes", "a", "inbox_read", inbox.IDArgs{ID: got.ID}); e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	if len(w.handed) != 1 || w.handed[0].Form.Kind != "state" || w.handed[0].Form.State != "done" || w.handed[0].Form.ReplyTo != got.ID ||
		w.handed[0].Form.SourceMsgID != "srv-9" {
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
		switch {
		case h.Form.Kind == "reply":
			reply = h.Form.To == "person:amy" && h.Form.SourceMsgID == "srv-9" && h.Form.Text == "thanks"
		case h.Form.Kind == "status":
			t.Fatalf("a status item for a person's message: %+v", h)
		}
	}
	if !reply {
		t.Fatalf("after the reply %q: %+v", text, w.handed)
	}
	// The other side answers the reply.
	replyID := idOf(t, text)
	back, e := w.apiSend(inbox.APISendArgs{From: "relay", Credential: cred, ReplyTo: replyID, Text: "welcome",
		Person: &extension.PersonInput{Name: "amy"}})
	if e != nil || w.read(back.ID).To != "box/notes/1" || w.read(back.ID).Kind != "reply" {
		t.Fatalf("the answer: %+v %v", back, e)
	}
	// Deleting it tells the extension too.
	n := len(w.handed)
	r := w.h.Call(coretest.Terminal(), true, inbox.OpDelete, inbox.IDArgs{ID: back.ID})
	var p change.Proposed
	w.h.Decode(r, &p)
	if ok := w.h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID}); !ok.OK {
		t.Fatal(ok.Error)
	}
	w.h.Settle()
	if len(w.handed) <= n || w.handed[len(w.handed)-1].Form.State != "deleted" {
		t.Fatalf("deleted: %+v", w.handed[n:])
	}
	// Removed: its people go, and a reply to what it brought in is refused.
	if e := w.people("relay", cred, extension.Person{Name: "amy"}); e != nil {
		t.Fatal(e)
	}
	if err := os.Remove(w.c.Layout().ExtensionRecord("relay")); err != nil {
		t.Fatal(err)
	}
	w.changed("relay")
	if got := w.targets(); len(got.Extensions) != 0 || len(got.Rows) != 3 {
		t.Fatalf("targets after the removal: %+v", got)
	}
	if _, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: got.ID, Text: "again"}); e == nil || e.Code != "message_extension_removed" {
		t.Fatalf("a reply after the removal: %v", e)
	}
}

func TestAPersonsMessageWithoutAStateEntryHandsNothingBack(t *testing.T) {
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	cred := w.inboxExt("relay", false, 0)
	got, e := w.apiSend(inbox.APISendArgs{From: "relay", Credential: cred, Text: "hi", Person: &extension.PersonInput{Name: "amy"}})
	if e != nil || w.read(got.ID).To != "entry (untargeted)" {
		t.Fatalf("untargeted: %+v %v", got, e)
	}
	w.mark(got.ID, "done")
	if len(w.handed) != 0 {
		t.Fatalf("handed: %+v", w.handed)
	}
}
