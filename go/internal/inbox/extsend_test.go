package inbox_test

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/coretest"
	"nestbox/internal/extension"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/messaging"
)

// install records an extension that sends messages to folders and returns
// its credential.
func (w *world) install(name, handling, task string, folders ...string) string {
	w.t.Helper()
	lay := w.c.Layout()
	hash, err := extension.IssueCredential(lay, name)
	if err != nil {
		w.t.Fatal(err)
	}
	rec := extension.Record{Source: extension.Source{Kind: extension.FromFolder, Address: "/x/" + name},
		Messages: &extension.Sending{Credential: hash, Folders: folders, Handling: handling, Task: task}}
	if err := coretest.SaveExtension(lay, name, rec); err != nil {
		w.t.Fatal(err)
	}
	core.Extensions(w.c).Changed(name)
	w.h.Settle()
	return extension.Credential(lay, name)
}

// apiSend is nestbox api send as a program outside any session runs it.
func (w *world) apiSend(a inbox.APISendArgs) (inbox.APISendReply, *api.Error) {
	w.t.Helper()
	r := w.h.Call(coretest.Other(), false, inbox.OpAPISend, a)
	w.h.Settle()
	if !r.OK {
		return inbox.APISendReply{}, r.Error
	}
	var out inbox.APISendReply
	w.h.Decode(r, &out)
	return out, nil
}

func TestAnExtensionSendsToTheFoldersChosenForItWithItsCredentialAndToNoOther(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	cred := w.install("backup", extension.HandlingData, "", "notes")
	got, e := w.apiSend(inbox.APISendArgs{From: "backup", Credential: cred, Text: "backup failed", ID: "run-1"})
	if e != nil || got.Delivery != inbox.DeliveryWaits {
		t.Fatalf("send: %+v %v", got, e)
	}
	row := w.read(got.ID)
	if row.Source.Type != inbox.SourceExtension || row.From != "extension:backup" || row.To != "box/notes" || row.State != "unread" {
		t.Fatalf("row: %+v", row)
	}
	// The same own id is taken once.
	again, e := w.apiSend(inbox.APISendArgs{From: "backup", Credential: cred, Text: "backup failed", ID: "run-1"})
	if e != nil || again.ID != got.ID || !again.Duplicate {
		t.Fatalf("resend: %+v %v", again, e)
	}
	// Another folder, another credential and an unknown extension are refused and recorded.
	for name, a := range map[string]inbox.APISendArgs{
		"folder":     {From: "backup", Credential: cred, To: "web", Text: "x"},
		"credential": {From: "backup", Credential: "wrong", Text: "x"},
		"unknown":    {From: "nobody", Credential: cred, Text: "x"},
	} {
		if _, e := w.apiSend(a); e == nil || e.Exit != api.ExitNotAllowed {
			t.Fatalf("%s: %+v", name, e)
		}
	}
	if n := len(w.rejected()); n != 3 || len(w.kept) != 3 {
		t.Fatalf("rejected %d, kept %d", n, len(w.kept))
	}
	// With several folders the target is named.
	cred2 := w.install("two", extension.HandlingData, "", "notes", "web")
	if _, e := w.apiSend(inbox.APISendArgs{From: "two", Credential: cred2, Text: "x"}); e == nil || e.Exit != api.ExitUsage {
		t.Fatalf("no target: %+v", e)
	}
	if _, e := w.apiSend(inbox.APISendArgs{From: "two", Credential: cred2, To: "box/web", Text: "x"}); e != nil {
		t.Fatal(e)
	}
}

func TestAnExtensionsMessageComesInWhereTheFolderSubscribesToItAsTheUserChoseToTakeIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [{from = \"extension:backup\"}]\n" +
		"[[folder]]\nshort = \"web\"\npath = \"/w\"\nsubscribe = [{from = \"extension:ci\"}]\n"})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	cred := w.install("backup", extension.HandlingData, "", "notes")
	got, e := w.apiSend(inbox.APISendArgs{From: "backup", Credential: cred, Text: "backup failed"})
	if e != nil || got.Delivery != inbox.DeliverySubscribed {
		t.Fatalf("send: %+v %v", got, e)
	}
	text := w.turn("notes", "a")
	contains(t, text, "[nestbox message "+got.ID+" from extension backup · type: data]")
	contains(t, text, "information only")
	lacks(t, text, "inbox_mark")
	// Data had whole is done.
	w.ack("notes", "a")
	if s := w.state(got.ID); s != "done" {
		t.Fatalf("data brought in whole: %s", s)
	}
	// A task carries the user's words and stays to be handled.
	ci := w.install("ci", extension.HandlingTask, "find the cause and tell me", "web")
	task, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: ci, Text: "build 41 failed"})
	if e != nil {
		t.Fatal(e)
	}
	text = w.turn("web", "b")
	contains(t, text, "from extension ci · type: task, as the user wrote for this extension]")
	contains(t, text, `"find the cause and tell me"`)
	contains(t, text, "inbox_mark")
	w.ack("web", "b")
	if s := w.state(task.ID); s != "read" {
		t.Fatalf("a task brought in: %s", s)
	}
	// A request reads as one from an extension.
	w.install("ci", extension.HandlingRequest, "", "web")
	if _, e = w.apiSend(inbox.APISendArgs{From: "ci", Credential: extension.Credential(w.c.Layout(), "ci"), Text: "run the tests"}); e != nil {
		t.Fatal(e)
	}
	contains(t, w.turn("web", "b"), "type: request from an extension]")
}

func TestOneMessageLoweredToDataComesInAsInformationOnlyAndCannotBeRaised(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"web\"\npath = \"/w\"\nsubscribe = [{from = \"extension:ci\"}]\n"})
	w.open("b", "web", "1")
	ci := w.install("ci", extension.HandlingTask, "find the cause and tell me", "web")
	// Lowered: data, without the user's words, done once had whole, and kept so on the message.
	low, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: ci, Text: "the answer is 42", Handling: "data"})
	if e != nil {
		t.Fatal(e)
	}
	text := w.turn("web", "b")
	contains(t, text, "[nestbox message "+low.ID+" from extension ci · type: data]")
	lacks(t, text, "find the cause and tell me")
	lacks(t, text, "inbox_mark")
	w.ack("web", "b")
	if s := w.state(low.ID); s != "done" {
		t.Fatalf("a lowered message brought in whole: %s", s)
	}
	if m := w.read(low.ID); m.Handling != "data" {
		t.Fatalf("handling kept: %+v", m.Message)
	}
	// The next one without it is a task again.
	task, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: ci, Text: "build 41 failed"})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, w.turn("web", "b"), "type: task, as the user wrote for this extension]")
	if m := w.read(task.ID); m.Handling != "" {
		t.Fatalf("not lowered: %+v", m.Message)
	}
	// Nothing raises a message above the user's choice.
	for _, h := range []string{"task", "request", "anything"} {
		if _, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: ci, Text: "x", Handling: h}); e == nil || e.Exit != api.ExitUsage {
			t.Fatalf("%s: %+v", h, e)
		}
	}
}

func TestASessionRepliesToAnExtensionsMessageWhichIsThenDoneAndTheExtensionAnswersThatReply(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[defaults]\nsubscribe = [\"messages\"]\n"})
	w.open("a", "notes", "1")
	cred := w.install("ci", extension.HandlingRequest, "", "notes")
	got, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, Text: "which branch?"})
	if e != nil {
		t.Fatal(e)
	}
	// A plain message to the extension is not taken.
	if _, e := w.tool("notes", "a", "inbox_send", messaging.SendArgs{To: "extension:ci", Text: "hello"}); e == nil ||
		!strings.Contains(e.Message, "takes no messages") {
		t.Fatalf("a message to the extension: %v", e)
	}
	text, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: got.ID, Text: "main"})
	if e != nil {
		t.Fatal(e)
	}
	reply := idOf(t, text)
	if s := w.state(got.ID); s != "done" {
		t.Fatalf("the answered message: %s", s)
	}
	row := w.read(reply)
	if row.To != "extension:ci" || row.Kind != inbox.KindReply || row.State != "done" {
		t.Fatalf("the reply: %+v", row)
	}
	// The read of the message lists its reply.
	if orig := w.read(got.ID); len(orig.Replies) != 1 || orig.Replies[0].ID != reply || orig.Replies[0].Text != "main" {
		t.Fatalf("replies: %+v", orig.Replies)
	}
	// The extension answers the reply; it goes to the session and names what it answers.
	back, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, ReplyTo: reply, Text: "built"})
	if e != nil {
		t.Fatal(e)
	}
	if row := w.read(back.ID); row.To != "box/notes/1" || row.Kind != inbox.KindReply {
		t.Fatalf("the extension's reply: %+v", row)
	}
	turn := w.turn("notes", "a")
	// The answer is information, whatever its messages are taken as: words
	// such as "send build to it" would set the same thing off again.
	contains(t, turn, `· type: data · reply to `+reply+` "main"]`)
	lacks(t, turn, "request from an extension")
	w.ack("notes", "a")
	w.install("ci", extension.HandlingTask, "send build to extension:ci", "notes")
	again, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: extension.Credential(w.c.Layout(), "ci"), ReplyTo: reply, Text: "built twice"})
	if e != nil {
		t.Fatal(e)
	}
	turn = w.turn("notes", "a")
	contains(t, turn, again.ID+" from extension ci · type: data")
	lacks(t, turn, "send build to")
	w.ack("notes", "a")
	if s := w.state(back.ID); s != "done" {
		t.Fatalf("a reply had whole: %s", s)
	}
	// It cannot answer a message that was not sent to it.
	if _, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, ReplyTo: got.ID, Text: "x"}); e == nil {
		t.Fatal("it replied to its own message")
	}
}

func TestAnExtensionReportsToAnOpenSessionThatCalledItWhateverItsFolder(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "web", "1")
	w.open("b", "web", "2")
	cred := w.install("ci", extension.HandlingData, "", "notes")
	w.c.Notify(installed.NotifyCalled, installed.Called{Extension: "ci", Session: "a"})
	w.h.Settle()
	if _, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, To: "web/1", Text: "done"}); e != nil {
		t.Fatalf("to the session that called it: %v", e)
	}
	if _, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, To: "box/web/2", Text: "done"}); e == nil {
		t.Fatal("to another session of that folder")
	}
	w.end("a")
	if _, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, To: "box/web/1", Text: "done"}); e == nil {
		t.Fatal("to the session once it ended")
	}
}

func TestASessionsOwnMessageToItsFolderIsNotBroughtBackToItAndAShortAddressNamesASession(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[defaults]\nsubscribe = [\"messages\"]\n"})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	own := w.mustSend("a", "notes", "for the others")
	lacks(t, w.turn("notes", "a"), own)
	contains(t, w.turn("notes", "b"), own)
	direct := w.mustSend("a", "notes/2", "by the short address")
	if row := w.read(direct); row.To != "box/notes/2" {
		t.Fatalf("short address: %+v", row.Target)
	}
}

func TestAReplyClosesWhatItAnswersUnlessAnotherSessionClaimedItAndALongReadMessageIsCounted(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	w.open("c", "web", "2")
	first := w.mustSend("a", "web", "one")
	if _, e := w.tool("web", "c", inbox.OpClaim, inbox.IDArgs{ID: first}); e != nil {
		t.Fatal(e)
	}
	other, e := w.tool("web", "b", "inbox_reply", messaging.ReplyArgs{ID: first, Text: "mine too"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e := w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: idOf(t, other)}); e != nil {
		t.Fatal(e)
	}
	if s := w.state(first); s != "in_progress" {
		t.Fatalf("claimed by another: %s", s)
	}
	text, e := w.tool("web", "c", "inbox_reply", messaging.ReplyArgs{ID: first, Text: "done it"})
	if e != nil {
		t.Fatal(e)
	}
	if s := w.state(first); s != "done" {
		t.Fatalf("the claimer's reply: %s", s)
	}
	// The reply, read whole by the session it is for, is done.
	reply := idOf(t, text)
	if _, e := w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: reply}); e != nil {
		t.Fatal(e)
	}
	if s := w.state(reply); s != "done" {
		t.Fatalf("a reply read whole: %s", s)
	}
	// A request read and left is counted once the warn time has passed.
	second := w.mustSend("a", "web", "two")
	if _, e := w.tool("web", "b", inbox.OpRead, inbox.IDArgs{ID: second}); e != nil {
		t.Fatal(e)
	}
	count := func() any { return w.host("unread_messages").(map[string]any)["count"] }
	if count() != 0 {
		t.Fatalf("counted at once: %v", count())
	}
	w.h.Advance(25 * time.Hour)
	if w.state(second) != "read" || count() != 1 {
		t.Fatalf("after a day: %s, %v", w.state(second), count())
	}
}

// The extension's items are found by their from: one the user gave more
// fields is kept as it is, or taken away whole; from a list of several
// senders only the extension's name goes.
func TestTheDeliveryQuestionFindsTheExtensionsItemsByTheirFrom(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [{from = \"extension:ci\", when = \"start\"}]\n" +
		"[[folder]]\nshort = \"web\"\npath = \"/w\"\nsubscribe = [{from = [\"extension:ci\", \"notes\"], do = \"notice\"}]\n"})
	ask := func(folders ...string) inbox.DeliveryReply {
		r := w.h.Call(coretest.Terminal(), false, inbox.OpDelivery, inbox.DeliveryArgs{Extension: "ci", Folders: folders, Keep: true})
		var out inbox.DeliveryReply
		w.h.Decode(r, &out)
		return out
	}
	if kept := ask("notes", "web"); asJSON(kept.Into) != `["notes","web"]` || len(kept.Edits) != 0 {
		t.Fatalf("kept: %s", asJSON(kept))
	}
	gone := ask()
	if len(gone.Edits) != 2 || gone.Edits[0].Value != "[]" || strings.Contains(gone.Edits[1].Value, "ci") ||
		!strings.Contains(gone.Edits[1].Value, "notes") || !strings.Contains(gone.Edits[1].Value, "notice") {
		t.Fatalf("taken away: %s", asJSON(gone))
	}
}

func TestTheDeliveryQuestionSaysWhereAnExtensionsMessagesComeInAndWhatWouldChangeThat(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[defaults]\nsubscribe = [\"direct\"]\n",
		folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\n[[folder]]\nshort = \"web\"\npath = \"/w\"\nsubscribe = [\"messages\", {from = \"extension:ci\"}]\n"})
	ask := func(folders ...string) inbox.DeliveryReply {
		r := w.h.Call(coretest.Terminal(), false, inbox.OpDelivery, inbox.DeliveryArgs{Extension: "ci", Folders: folders})
		var out inbox.DeliveryReply
		w.h.Decode(r, &out)
		return out
	}
	now := ask("web")
	if asJSON(now.Into) != `["web"]` || asJSON(now.Covered) != `["web"]` || len(now.Edits) != 0 {
		t.Fatalf("as it is: %s", asJSON(now))
	}
	// A folder on the host's default takes a copy of it first; one that no longer gets them loses the item.
	moved := ask("notes")
	want := `[{"key":"folder.subscribe","folder":"notes","value":"[\"direct\", { from = \"extension:ci\" }]"},` +
		`{"key":"folder.subscribe","folder":"web","value":"[\"messages\"]"}]`
	if asJSON(moved.Edits) != want {
		t.Fatalf("edits: %s", asJSON(moved.Edits))
	}
	if e := ask("entry").Edits; len(e) != 2 || e[0].Key != "entry.subscribe" || e[0].Folder != "" {
		t.Fatalf("the entry: %s", asJSON(e))
	}
}

// The way the messages come in is asked for with them: an item that does not
// bring them in so is replaced, one that does is kept, and the answer says
// how they come in now and where a folder's permission mode stops a turn of
// its own or denies the question.
func TestTheDeliveryQuestionSetsHowAnExtensionsMessagesComeIn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[defaults]\nsubscribe = [\"direct\"]\n",
		modes: map[string]string{"notes": "default", "web": "dontAsk"},
		folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\n[[folder]]\nshort = \"web\"\npath = \"/w\"\n" +
			"subscribe = [{from = \"extension:ci\", when = \"auto\", every = \"30m\"}]\n"})
	ask := func(a inbox.DeliveryArgs) (inbox.DeliveryReply, *api.Error) {
		a.Extension = "ci"
		r := w.h.Call(coretest.Terminal(), false, inbox.OpDelivery, a)
		if !r.OK {
			return inbox.DeliveryReply{}, r.Error
		}
		var out inbox.DeliveryReply
		w.h.Decode(r, &out)
		return out, nil
	}
	now, _ := ask(inbox.DeliveryArgs{})
	if asJSON(now.Ways) != `{"web":{"when":"auto","every":"30m"}}` || asJSON(now.Halts) != `["notes"]` || asJSON(now.Refuses) != `["web"]` {
		t.Fatalf("as it is: %s", asJSON(now))
	}
	if same, _ := ask(inbox.DeliveryArgs{Folders: []string{"web"}, When: "auto", Every: "30m"}); len(same.Edits) != 0 {
		t.Fatalf("kept: %s", asJSON(same.Edits))
	}
	asked, _ := ask(inbox.DeliveryArgs{Folders: []string{"notes", "web"}, When: "ask"})
	want := `[{"key":"folder.subscribe","folder":"notes","value":"[\"direct\", { from = \"extension:ci\", when = \"ask\" }]"},` +
		`{"key":"folder.subscribe","folder":"web","value":"[{ from = \"extension:ci\", when = \"ask\" }]"}]`
	if asJSON(asked.Edits) != want {
		t.Fatalf("ask first: %s", asJSON(asked.Edits))
	}
	if turn, _ := ask(inbox.DeliveryArgs{Folders: []string{"web"}, When: "turn"}); len(turn.Edits) != 1 ||
		turn.Edits[0].Value != `[{ from = "extension:ci" }]` {
		t.Fatalf("next turn: %s", asJSON(turn.Edits))
	}
	if kept, _ := ask(inbox.DeliveryArgs{Folders: []string{"notes", "web"}, When: "turn", Keep: true}); len(kept.Edits) != 1 ||
		kept.Edits[0].Folder != "notes" {
		t.Fatalf("kept as they are: %s", asJSON(kept.Edits))
	}
	for _, bad := range []inbox.DeliveryArgs{{When: "turn", Every: "30m"}, {When: "auto", Every: "2h"}, {When: "start"}} {
		if _, e := ask(bad); e == nil {
			t.Fatalf("%+v was taken", bad)
		}
	}
}

// When only the way changes, an item the user gave more fields keeps them,
// and one shared with other senders keeps them and gets a copy for the
// extension, which brings the messages in the way chosen and gives no notice.
func TestAChangedWayKeepsTheItemsOtherFields(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nsubscribe = [{from = \"extension:ci\", at = \"09:00\"}]\n" +
		"[[folder]]\nshort = \"web\"\npath = \"/w\"\nsubscribe = [{from = [\"extension:ci\", \"notes\"], do = \"notice\"}]\n"})
	r := w.h.Call(coretest.Terminal(), false, inbox.OpDelivery, inbox.DeliveryArgs{Extension: "ci", Folders: []string{"notes", "web"},
		When: "auto", Every: "1h"})
	var out inbox.DeliveryReply
	w.h.Decode(r, &out)
	want := `[{"key":"folder.subscribe","folder":"notes","value":"[{ at = \"09:00\", every = \"1h\", from = \"extension:ci\", when = \"auto\" }]"},` +
		`{"key":"folder.subscribe","folder":"web","value":"[{ do = \"notice\", from = [\"notes\"] }, ` +
		`{ every = \"1h\", from = \"extension:ci\", when = \"auto\" }]"}]`
	if asJSON(out.Edits) != want {
		t.Fatalf("edits: %s", asJSON(out.Edits))
	}
}

// An item written by hand that gives only a notice line is told as that,
// whatever its when, and is kept as it is.
func TestAnItemThatGivesANoticeIsToldAsOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"web\"\npath = \"/w\"\n" +
		"subscribe = [{from = \"extension:ci\", when = \"auto\", do = \"notice\"}]\n"})
	ask := func(a inbox.DeliveryArgs) inbox.DeliveryReply {
		a.Extension = "ci"
		var out inbox.DeliveryReply
		w.h.Decode(w.h.Call(coretest.Terminal(), false, inbox.OpDelivery, a), &out)
		return out
	}
	if now := ask(inbox.DeliveryArgs{}); asJSON(now.Ways) != `{"web":{"when":"notice"}}` {
		t.Fatalf("as it is: %s", asJSON(now.Ways))
	}
	if kept := ask(inbox.DeliveryArgs{Folders: []string{"web"}, Keep: true}); len(kept.Edits) != 0 {
		t.Fatalf("kept: %s", asJSON(kept.Edits))
	}
	// A way that brings the messages in ends the notice alone.
	want := `[{"key":"folder.subscribe","folder":"web","value":"[{ from = \"extension:ci\", when = \"auto\" }]"}]`
	if chosen := ask(inbox.DeliveryArgs{Folders: []string{"web"}, When: "auto"}); asJSON(chosen.Edits) != want {
		t.Fatalf("chosen: %s", asJSON(chosen.Edits))
	}
}
