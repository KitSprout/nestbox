package inbox_test

import (
	"fmt"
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
	if e != nil || got.Schema != extension.APISendSchema || got.Delivery != inbox.DeliveryWaits {
		t.Fatalf("send: %+v %v", got, e)
	}
	row := w.read(got.ID)
	if row.Source.Type != inbox.SourceExtension || row.From != "extension:backup" || row.To != "no folder" || row.State != "unclaimed" {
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
	// Without a target it belongs to no folder, however many it may send to.
	cred2 := w.install("two", extension.HandlingData, "", "notes", "web")
	if _, e := w.apiSend(inbox.APISendArgs{From: "two", Credential: cred2, Text: "x"}); e != nil {
		t.Fatalf("no target: %+v", e)
	}
	if _, e := w.apiSend(inbox.APISendArgs{From: "two", Credential: cred2, To: "box/web", Text: "x"}); e != nil {
		t.Fatal(e)
	}
}

func TestAnExtensionsMessageComesInWhereTheFolderSubscribesToItAsTheUserChoseToTakeIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: folderOf("notes", `{from = "extension:backup", way = "next_turn", session = "notes/1"}`) +
		folderOf("web", `{from = "extension:ci", way = "next_turn", session = "web/1"}`)})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	cred := w.install("backup", extension.HandlingData, "", "notes")
	got, e := w.apiSend(inbox.APISendArgs{From: "backup", Credential: cred, To: "notes", Text: "backup failed"})
	if e != nil || got.Delivery != inbox.DeliverySubscribed {
		t.Fatalf("send: %+v %v", got, e)
	}
	text := w.turn("notes", "a")
	contains(t, text, "[nestbox message "+got.ID+" from extension backup · type: data]")
	contains(t, text, "information only")
	lacks(t, text, "inbox_mark")
	w.ack("notes", "a")
	if s := w.state(got.ID); s != "read" {
		t.Fatalf("data brought in whole: %s", s)
	}
	// A task carries the user's words.
	ci := w.install("ci", extension.HandlingTask, "find the cause and tell me", "web")
	task, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: ci, To: "web", Text: "build 41 failed"})
	if e != nil {
		t.Fatal(e)
	}
	text = w.turn("web", "b")
	contains(t, text, "from extension ci · type: task, as the user wrote for this extension]")
	contains(t, text, `"find the cause and tell me"`)
	lacks(t, text, "inbox_mark")
	w.ack("web", "b")
	if s := w.state(task.ID); s != "read" {
		t.Fatalf("a task brought in: %s", s)
	}
	// A request reads as one from an extension.
	w.install("ci", extension.HandlingRequest, "", "web")
	if _, e = w.apiSend(inbox.APISendArgs{From: "ci", Credential: extension.Credential(w.c.Layout(), "ci"), To: "web", Text: "run the tests"}); e != nil {
		t.Fatal(e)
	}
	contains(t, w.turn("web", "b"), "type: request from an extension]")
}

func TestOneMessageLoweredToDataComesInAsInformationOnlyAndCannotBeRaised(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: folderOf("web", `{from = "extension:ci", way = "next_turn", session = "web/1"}`)})
	w.open("b", "web", "1")
	ci := w.install("ci", extension.HandlingTask, "find the cause and tell me", "web")
	// Lowered: data, without the user's words, and kept so on the message.
	low, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: ci, To: "web", Text: "the answer is 42", Handling: "data"})
	if e != nil {
		t.Fatal(e)
	}
	text := w.turn("web", "b")
	contains(t, text, "[nestbox message "+low.ID+" from extension ci · type: data]")
	lacks(t, text, "find the cause and tell me")
	lacks(t, text, "inbox_mark")
	w.ack("web", "b")
	if s := w.state(low.ID); s != "read" {
		t.Fatalf("a lowered message brought in whole: %s", s)
	}
	if m := w.read(low.ID); m.Handling != "data" {
		t.Fatalf("handling kept: %+v", m.Message)
	}
	// The next one without it is a task again.
	task, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: ci, To: "web", Text: "build 41 failed"})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, w.turn("web", "b"), "type: task, as the user wrote for this extension]")
	if m := w.read(task.ID); m.Handling != "" {
		t.Fatalf("not lowered: %+v", m.Message)
	}
	// Nothing raises a message above the user's choice.
	for _, h := range []string{"task", "request", "anything"} {
		if _, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: ci, To: "web", Text: "x", Handling: h}); e == nil || e.Exit != api.ExitUsage {
			t.Fatalf("%s: %+v", h, e)
		}
	}
}

func TestASessionRepliesToAnExtensionsMessageWhichIsThenDoneAndTheExtensionAnswersThatReply(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: toFirst})
	w.open("a", "notes", "1")
	cred := w.install("ci", extension.HandlingRequest, "", "notes")
	got, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, To: "notes", Text: "which branch?"})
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
	if s := w.state(got.ID); s != "answered" {
		t.Fatalf("the answered message: %s", s)
	}
	row := w.read(reply)
	if row.To != "extension:ci" || row.Kind != inbox.KindReply || row.State != "read" {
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
	if s := w.state(back.ID); s != "read" {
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
	w := newWorld(t, opt{folders: toFirst})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	own := w.mustSend("a", "notes", "for the others")
	lacks(t, w.turn("notes", "a"), own)
	w.settings(w.h.Layout.FolderSettings, folderOf("notes", `{way = "next_turn", session = "notes/2"}`))
	contains(t, w.turn("notes", "b"), own)
	direct := w.mustSend("a", "notes/2", "by the short address")
	if row := w.read(direct); row.To != "box/notes/2" {
		t.Fatalf("short address: %+v", row.Target)
	}
}

func TestAReplyMakesWhatItAnswersReadAndAnswered(t *testing.T) {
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
	if r := w.read(first); r.State != "answered" || r.Session != "c" {
		t.Fatalf("answered by another than the one that has it: %s, with %s", r.State, r.Session)
	}
	text, e := w.tool("web", "c", "inbox_reply", messaging.ReplyArgs{ID: first, Text: "done it"})
	if e != nil {
		t.Fatal(e)
	}
	if r := w.read(first); r.State != "answered" || r.Session != "c" || len(r.Replies) != 2 {
		t.Fatalf("the claimer's reply: %+v", r)
	}
	// The reply is read once the session it is for has read it.
	reply := idOf(t, text)
	if _, e := w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: reply}); e != nil {
		t.Fatal(e)
	}
	if s := w.state(reply); s != "read" {
		t.Fatalf("a reply read whole: %s", s)
	}
	// A request that was read is read, however long ago.
	second := w.mustSend("a", "web/1", "two")
	if _, e := w.tool("web", "b", inbox.OpRead, inbox.IDArgs{ID: second}); e != nil {
		t.Fatal(e)
	}
	count := func() any { return w.unclaimed() }
	if count() != 0 {
		t.Fatalf("counted at once: %v", count())
	}
	w.h.Advance(25 * time.Hour)
	if w.state(second) != "read" || count() != 0 {
		t.Fatalf("after a day: %s, %v", w.state(second), count())
	}
}

// deliveryOf asks how ci's messages come in, and what would make that as a says.
func (w *world) deliveryOf(a inbox.DeliveryArgs) inbox.DeliveryReply {
	w.t.Helper()
	a.Extension = "ci"
	var out inbox.DeliveryReply
	w.h.Decode(w.h.Call(coretest.Terminal(), false, inbox.OpDelivery, a), &out)
	return out
}

const ciNext = `{from = "extension:ci", way = "next_turn"}`

// The extension's items are found by their from: one the user gave more fields is kept
// as it is, or taken away whole; from a list of several senders only the extension's
// name goes.
func TestTheDeliveryQuestionFindsTheExtensionsItemsByTheirFrom(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: folderOf("notes", `{from = "extension:ci", kind = "reply", way = "next_turn"}`) +
		folderOf("web", `{from = ["extension:ci", "notes"], way = "next_turn", content = "one_line"}`)})
	if kept := w.deliveryOf(inbox.DeliveryArgs{Folders: []string{"notes", "web"}, Way: "automatic", Keep: true}); len(kept.Edits) != 0 {
		t.Fatalf("kept: %s", asJSON(kept))
	}
	want := `[{"key":"folder.deliver","folder":"notes","value":"[]"},` +
		`{"key":"folder.deliver","folder":"web","value":"[{ content = \"one_line\", from = [\"notes\"], way = \"next_turn\" }]"}]`
	if gone := w.deliveryOf(inbox.DeliveryArgs{}); asJSON(gone.Edits) != want {
		t.Fatalf("taken away: %s", asJSON(gone.Edits))
	}
}

// The way the messages come in is asked for with them: the answer says how they come in
// now, which settings would change that, and where a folder's permission mode stops a
// turn of its own or denies the question.
func TestTheDeliveryQuestionSaysHowAnExtensionsMessagesComeInAndWhatWouldChangeThat(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "defaults.deliver = [{from = \"notes\", way = \"next_turn\"}]\n",
		modes: map[string]string{"notes": "default", "web": "dontAsk"},
		folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\n" +
			folderOf("web", `{way = "manual", kind = "reply"}`, `{from = "extension:ci", way = "scheduled", timing = {every = "30m"}}`, nextTurn)})
	now := w.deliveryOf(inbox.DeliveryArgs{Folders: []string{"web"}, Way: "scheduled", Every: "30m"})
	if asJSON(now.Ways) != `{"entry":{"way":"manual"},"notes":{"way":"manual"},"web":{"way":"scheduled","every":"30m"}}` ||
		asJSON(now.Halts) != `["notes"]` || asJSON(now.Refuses) != `["web"]` || len(now.Edits) != 0 {
		t.Fatalf("as it is: %s", asJSON(now))
	}
	const reply = `{ kind = \"reply\", way = \"manual\" }, `
	const mine = `{ from = \"notes\", way = \"next_turn\" }`
	for _, c := range []struct {
		name string
		a    inbox.DeliveryArgs
		want string
	}{
		// A folder on the host's default takes a copy of it first.
		{"both asked first", inbox.DeliveryArgs{Folders: []string{"notes", "web"}, Way: "ask_first"},
			`{"key":"folder.deliver","folder":"notes","value":"[` + mine + `, { from = \"extension:ci\", way = \"ask_first\" }]"},` +
				`{"key":"folder.deliver","folder":"web","value":"[` + reply + `{ from = \"extension:ci\", way = \"ask_first\" }, { way = \"next_turn\" }]"}`},
		{"the entry, kept in the folder", inbox.DeliveryArgs{Folders: []string{"entry", "web"}, Way: "automatic", Keep: true},
			`{"key":"entry.deliver","value":"[` + mine + `, { from = \"extension:ci\", way = \"automatic\" }]"}`},
		// Where another item would bring them in, manual is an item of its own.
		{"manual", inbox.DeliveryArgs{Folders: []string{"web"}},
			`{"key":"folder.deliver","folder":"web","value":"[` + reply + `{ from = \"extension:ci\", way = \"manual\" }, { way = \"next_turn\" }]"}`},
	} {
		if got := w.deliveryOf(c.a); asJSON(got.Edits) != "["+c.want+"]" {
			t.Errorf("%s: %s", c.name, asJSON(got.Edits))
		}
	}
	for _, bad := range []inbox.DeliveryArgs{{Way: "next_turn", Every: "30m"}, {Way: "scheduled"}, {Way: "scheduled", Every: "7m"}, {Way: "start"}, {Way: "new"}} {
		bad.Extension = "ci"
		if w.h.Call(coretest.Terminal(), false, inbox.OpDelivery, bad).OK {
			t.Errorf("%+v was taken", bad)
		}
	}
}

// A row left alone writes nothing to the lists of the folders that the extension sent to:
// one without an item for it, an empty one and one that follows the host's stay so. A
// folder newly chosen gets the way shown, and no list is touched of one that is neither.
func TestAWayThatNobodyChoseLeavesTheListsAsTheyAre(t *testing.T) {
	t.Parallel()
	const auto = `{from = "extension:ci", way = "automatic"}`
	folder := func(name, list string) string {
		if list == "-" {
			return "[[folder]]\nshort = \"" + name + "\"\npath = \"/" + name + "\"\n"
		}
		return folderOf(name, list)
	}
	const edit = `{"key":"folder.deliver","folder":"%s","value":"[{ from = \"extension:ci\", way = \"%s\" }]"}`
	both := []string{"notes", "web"}
	for name, c := range map[string]struct {
		host, web string // the lists; "-" for none of its own
		a         inbox.DeliveryArgs
		want      string
	}{
		"an empty list":                {web: ``, a: inbox.DeliveryArgs{Folders: both, Had: both, Way: "automatic", Keep: true}},
		"no item for it":               {web: `{from = "notes", way = "next_turn"}`, a: inbox.DeliveryArgs{Folders: both, Had: both, Way: "manual", Keep: true}},
		"it follows the host's":        {host: `{way = "next_turn"}`, web: "-", a: inbox.DeliveryArgs{Folders: both, Had: both, Way: "automatic", Keep: true}},
		"newly chosen beside another":  {web: ``, a: inbox.DeliveryArgs{Folders: both, Had: []string{"notes"}, Way: "automatic", Keep: true}, want: fmt.Sprintf(edit, "web", "automatic")},
		"newly chosen, shown manual":   {web: ``, a: inbox.DeliveryArgs{Folders: both, Had: []string{"notes"}, Way: "manual", Keep: true}},
		"newly chosen, has an item":    {web: auto, a: inbox.DeliveryArgs{Folders: both, Had: []string{"notes"}, Way: "manual", Keep: true}},
		"the first ones":               {web: ``, a: inbox.DeliveryArgs{Folders: []string{"web"}, Had: []string{}, Way: "automatic", Keep: true}, want: fmt.Sprintf(edit, "web", "automatic")},
		"the row changed":              {web: ``, a: inbox.DeliveryArgs{Folders: both, Had: both, Way: "ask_first"}, want: fmt.Sprintf(edit, "notes", "ask_first") + "," + fmt.Sprintf(edit, "web", "ask_first")},
		"no longer chosen":             {web: auto, a: inbox.DeliveryArgs{Folders: []string{"notes"}, Had: both, Way: "automatic", Keep: true}, want: `{"key":"folder.deliver","folder":"web","value":"[]"}`},
		"an item in one it is not for": {web: auto, a: inbox.DeliveryArgs{Folders: []string{"notes"}, Had: []string{"notes"}, Way: "ask_first"}, want: fmt.Sprintf(edit, "notes", "ask_first")},
	} {
		w := newWorld(t, opt{settings: "defaults.deliver = [" + c.host + "]\n", folders: folder("notes", auto) + folder("web", c.web)})
		if got := asJSON(w.deliveryOf(c.a).Edits); got != "["+c.want+"]" {
			t.Errorf("%s: %s, want [%s]", name, got, c.want)
		}
	}
}

// When only the way changes, an item the user gave more fields keeps those the way
// takes, and one shared with other senders keeps them and gets a copy for the extension.
func TestAChangedWayKeepsTheItemsOtherFields(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: folderOf("notes", `{from = "extension:ci", way = "next_turn", content = "one_line", session = "notes/1"}`) +
		folderOf("web", `{from = ["extension:ci", "notes"], way = "next_turn", content = "one_line"}`)})
	got := w.deliveryOf(inbox.DeliveryArgs{Folders: []string{"notes", "web"}, Way: "scheduled", Every: "1h"})
	want := `[{"key":"folder.deliver","folder":"notes","value":"[{ content = \"one_line\", from = \"extension:ci\", session = \"notes/1\", timing = { every = \"1h\" }, way = \"scheduled\" }]"},` +
		`{"key":"folder.deliver","folder":"web","value":"[{ content = \"one_line\", from = \"extension:ci\", timing = { every = \"1h\" }, way = \"scheduled\" }, ` +
		`{ content = \"one_line\", from = [\"notes\"], way = \"next_turn\" }]"}]`
	if asJSON(got.Edits) != want {
		t.Fatalf("edits: %s", asJSON(got.Edits))
	}
}

// A choice in the menu keeps each item of the user's for the extension, reaches all its
// messages, and does not take them from the session that has them.
func TestAChosenWayReachesEveryMessageAndDropsNoItem(t *testing.T) {
	t.Parallel()
	for list, want := range map[string]string{
		`{from = "extension:ci", label = "urgent", way = "automatic", session = "notes/1"}, {from = "extension:ci", way = "next_turn", session = "notes/1"}`: `[{ from = "extension:ci", label = "urgent", session = "notes/1", timing = { every = "30m" }, way = "scheduled" }, ` +
			`{ from = "extension:ci", session = "notes/1", timing = { every = "30m" }, way = "scheduled" }]`,
		`{from = "extension:ci", kind = "reply", way = "next_turn"}`: `[{ from = "extension:ci", kind = "reply", timing = { every = "30m" }, way = "scheduled" }, ` +
			`{ from = "extension:ci", timing = { every = "30m" }, way = "scheduled" }]`,
		`{way = "next_turn", session = "notes/1"}`: `[{ from = "extension:ci", session = "notes/1", timing = { every = "30m" }, way = "scheduled" }, { session = "notes/1", way = "next_turn" }]`,
	} {
		w := newWorld(t, opt{folders: folderOf("notes", list) + webs})
		got := w.deliveryOf(inbox.DeliveryArgs{Folders: []string{"notes"}, Way: "scheduled", Every: "30m"}).Edits
		if len(got) != 1 || got[0].Value != want {
			t.Errorf("%s:\n%s\nwant\n%s", list, asJSON(got), want)
			continue
		}
		w.settings(w.h.Layout.FolderSettings, "[[folder]]\nshort = \"notes\"\npath = \"/n\"\ndeliver = "+got[0].Value+"\n"+webs)
		if way := w.deliveryOf(inbox.DeliveryArgs{Folders: []string{"notes"}, Way: "scheduled", Every: "30m"}); way.Ways["notes"].Way != "scheduled" || len(way.Edits) != 0 {
			t.Errorf("%s: afterwards %s", list, asJSON(way))
		}
	}
}

// Taken away, an extension goes from the host's list there, and every folder that
// follows that one goes on following it.
func TestAnExtensionThatGoesLeavesTheHostsListAndDetachesNoFolder(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "defaults.deliver = [{from = \"extension:ci\", way = \"automatic\", session = \"notes/1\"}, {way = \"next_turn\"}]\n"})
	if got := asJSON(w.deliveryOf(inbox.DeliveryArgs{}).Edits); got != `[{"key":"defaults.deliver","value":"[{ way = \"next_turn\" }]"}]` {
		t.Error(got)
	}
	if got := w.deliveryOf(inbox.DeliveryArgs{Folders: []string{"notes"}, Way: "next_turn"}).Edits; len(got) != 1 || got[0].Folder != "notes" {
		t.Errorf("another folder is changed: %s", asJSON(got))
	}
}
