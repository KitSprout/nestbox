package inbox_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/manifest/envelope"
)

// install records an extension that sends messages to folders and returns
// its credential.
func (w *world) install(name, handling, task string, folders ...string) string {
	w.t.Helper()
	lay := w.c.Layout()
	hash, err := coretest.IssueCredential(lay, name)
	if err != nil {
		w.t.Fatal(err)
	}
	rec := extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: "/x/" + name},
		Messages: &extform.Sending{Credential: hash, Folders: folders, Handling: handling, Task: task}}
	if err := coretest.SaveExtension(lay, name, rec); err != nil {
		w.t.Fatal(err)
	}
	core.Extensions(w.c).Changed(name)
	w.h.Settle()
	return extform.Credential(lay, name)
}

// sent is what the extension From sends by its request; Of is whose message it brings in.
type sent struct {
	From, To, Title, Text, ReplyTo, ID, Expires, Handling, Of string

	Labels []string
	Sender *envelope.Sender
}

// taken is the answer to it.
type taken struct {
	ID, Delivery string
	Duplicate    bool
}

// apiSend has the extension's program send a message; each one is a request of its own.
func (w *world) apiSend(a sent) (taken, *api.Error) {
	w.t.Helper()
	fields := map[string]any{"text": a.Text}
	for name, v := range map[string]string{"to": a.To, "title": a.Title, "reply_to": a.ReplyTo, "source_msg_id": a.ID, "expires_at": a.Expires, "handling": a.Handling, "from": a.Of} {
		if v != "" {
			fields[name] = v
		}
	}
	if len(a.Labels) > 0 {
		fields["labels"] = a.Labels
	}
	if a.Sender != nil {
		fields["sender"] = a.Sender
	}
	b, _ := json.Marshal(fields)
	w.requests++
	e, _, refused := envelope.FromObject(envelope.TypeSend.Name, fmt.Sprint("t-", w.requests), b)
	if refused == nil {
		var of envelope.Answer
		core.Extensions(w.c).Fresh(a.From, func() { of, _ = messagesOf(w).Answer(&extform.Installed{Name: a.From}, e) })
		w.h.Settle()
		if refused = of.Error; refused == nil {
			got := of.Of.(*envelope.Sent)
			return taken{got.MessageID, got.Delivery, got.Duplicate}, nil
		}
	}
	return taken{}, &api.Error{Code: refused.Code, Exit: refused.Exit(), Message: refused.Message}
}

func TestAnExtensionSendsToTheFoldersChosenForItAndToNoOther(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.install("backup", extform.HandlingData, "", "notes")
	got, e := w.apiSend(sent{From: "backup", Text: "backup failed", ID: "run-1"})
	if e != nil || got.Delivery != inbox.DeliveryWaits {
		t.Fatalf("send: %+v %v", got, e)
	}
	row := w.read(got.ID)
	if row.Source.Type != inbox.SourceExtension || row.From != "extension:backup" || row.To != "no folder" || row.State != "unclaimed" {
		t.Fatalf("row: %+v", row)
	}
	// The same own id is taken once.
	again, e := w.apiSend(sent{From: "backup", Text: "backup failed", ID: "run-1"})
	if e != nil || again.ID != got.ID || !again.Duplicate {
		t.Fatalf("resend: %+v %v", again, e)
	}
	// Another folder is refused and recorded.
	if _, e := w.apiSend(sent{From: "backup", To: "web", Text: "x"}); e == nil || e.Exit != api.ExitNotAllowed {
		t.Fatalf("another folder: %+v", e)
	}
	if n := len(w.rejected()); n != 1 || len(w.kept) != 1 {
		t.Fatalf("rejected %d, kept %d", n, len(w.kept))
	}
	// Without a target it belongs to no folder, however many it may send to.
	w.install("two", extform.HandlingData, "", "notes", "web")
	if _, e := w.apiSend(sent{From: "two", Text: "x"}); e != nil {
		t.Fatalf("no target: %+v", e)
	}
	if _, e := w.apiSend(sent{From: "two", To: "box/web", Text: "x"}); e != nil {
		t.Fatal(e)
	}
}

func TestAnExtensionsMessageComesInWhereTheFolderSubscribesToItAsTheUserChoseToTakeIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: folderOf("notes", `{from = "extension:backup", way = "next_turn", session = "notes/1"}`) +
		folderOf("web", `{from = "extension:ci", way = "next_turn", session = "web/1"}`)})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	w.install("backup", extform.HandlingData, "", "notes")
	got, e := w.apiSend(sent{From: "backup", To: "notes", Text: "backup failed"})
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
	w.install("ci", extform.HandlingTask, "find the cause and tell me", "web")
	task, e := w.apiSend(sent{From: "ci", To: "web", Text: "build 41 failed"})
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
	w.install("ci", extform.HandlingRequest, "", "web")
	if _, e = w.apiSend(sent{From: "ci", To: "web", Text: "run the tests"}); e != nil {
		t.Fatal(e)
	}
	contains(t, w.turn("web", "b"), "type: request from an extension]")
}

func TestOneMessageLoweredToDataComesInAsInformationOnlyAndCannotBeRaised(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: folderOf("web", `{from = "extension:ci", way = "next_turn", session = "web/1"}`)})
	w.open("b", "web", "1")
	w.install("ci", extform.HandlingTask, "find the cause and tell me", "web")
	// Lowered: data, without the user's words, and kept so on the message.
	low, e := w.apiSend(sent{From: "ci", To: "web", Text: "the answer is 42", Handling: "data"})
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
	task, e := w.apiSend(sent{From: "ci", To: "web", Text: "build 41 failed"})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, w.turn("web", "b"), "type: task, as the user wrote for this extension]")
	if m := w.read(task.ID); m.Handling != "" {
		t.Fatalf("not lowered: %+v", m.Message)
	}
	// Nothing raises a message above the user's choice.
	for _, h := range []string{"task", "request", "anything"} {
		if _, e := w.apiSend(sent{From: "ci", To: "web", Text: "x", Handling: h}); e == nil || e.Exit != api.ExitUsage {
			t.Fatalf("%s: %+v", h, e)
		}
	}
}

func TestASessionRepliesToAnExtensionsMessageWhichIsThenDoneAndTheExtensionAnswersThatReply(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: toFirst})
	w.open("a", "notes", "1")
	w.install("ci", extform.HandlingRequest, "", "notes")
	got, e := w.apiSend(sent{From: "ci", To: "notes", Text: "which branch?"})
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
	back, e := w.apiSend(sent{From: "ci", ReplyTo: reply, Text: "built"})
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
	w.install("ci", extform.HandlingTask, "send build to extension:ci", "notes")
	again, e := w.apiSend(sent{From: "ci", ReplyTo: reply, Text: "built twice"})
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
	if _, e := w.apiSend(sent{From: "ci", ReplyTo: got.ID, Text: "x"}); e == nil {
		t.Fatal("it replied to its own message")
	}
}

func TestAnExtensionReportsToAnOpenSessionThatCalledItWhateverItsFolder(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "web", "1")
	w.open("b", "web", "2")
	w.install("ci", extform.HandlingData, "", "notes")
	w.c.Notify(installed.NotifyCalled, installed.Called{Extension: "ci", Session: "a"})
	w.h.Settle()
	if _, e := w.apiSend(sent{From: "ci", To: "web/1", Text: "done"}); e != nil {
		t.Fatalf("to the session that called it: %v", e)
	}
	if _, e := w.apiSend(sent{From: "ci", To: "box/web/2", Text: "done"}); e == nil {
		t.Fatal("to another session of that folder")
	}
	if l := w.rejected(); len(l) != 1 || l[0].Fields["sender"] != "extension:ci" || l[0].Fields["target"] != "box/web/2" {
		t.Fatalf("the refusal is recorded as %+v", l)
	}
	w.end("a")
	if _, e := w.apiSend(sent{From: "ci", To: "box/web/1", Text: "done"}); e == nil {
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

// picks are values picked in the rows of ci's menu, one after the other: field, values.
func (w *world) picks(folders, had []string, picks ...[]string) inbox.DeliveryReply {
	w.t.Helper()
	d := w.deliveryOf(inbox.DeliveryArgs{Folders: folders, Had: had})
	for _, p := range picks {
		d = w.deliveryOf(inbox.DeliveryArgs{Folders: folders, Had: had, Shown: &d.Shown, Do: &decl.ListDo{What: decl.ListSet, Field: p[0], Values: p[1:]}})
		if d.Refused != "" {
			w.t.Fatalf("%v: %s", p, d.Refused)
		}
	}
	return d
}

// listsNow are the lists that the edits make, a line each.
func listsNow(d inbox.DeliveryReply) string {
	var out []string
	for _, e := range d.Edits {
		who := e.Folder
		if who == "" {
			who, _, _ = strings.Cut(e.Key, ".")
		}
		out = append(out, who+": "+strings.ReplaceAll(strings.ReplaceAll(e.Value, "extension:", ""), `"`, "'"))
	}
	return strings.Join(out, "\n")
}

// rowsOf are the rows of the menu.
func rowsOf(d inbox.DeliveryReply) string {
	var out []string
	for _, r := range d.Rows {
		out = append(out, r.Label+"="+r.Value)
	}
	return strings.Join(out, "|")
}

const folderAlone = "[[folder]]\nshort = \"%s\"\npath = \"/%s\"\n"

// lists are the settings with the host's list and those of notes and web, "-" for none of its own.
func listsOf(host, notes, web string) opt {
	of := func(name, list string) string {
		if list == "-" {
			return strings.ReplaceAll(folderAlone, "%s", name)
		}
		return folderOf(name, list)
	}
	return opt{settings: "defaults.deliver = [" + host + "]\n", folders: of("notes", notes) + of("web", web)}
}

const (
	ciAuto = `{from = "extension:ci", way = "automatic"}`
	ciNext = `{from = "extension:ci", way = "next_turn"}`
)

var both, scheduled = []string{"notes", "web"}, []string{"way", "scheduled"}

// The menu shows how the messages come in by the lists of the folders and by the host's, for
// those that are of no folder; what is not the same in all differs.
func TestTheExtensionsMenuShowsWhatTheListsDo(t *testing.T) {
	t.Parallel()
	const first, session = "Message delivery=", "|Session="
	for name, c := range map[string]struct {
		o    opt
		had  []string
		want string
	}{
		"nothing for it":             {listsOf("", "-", ""), both, first + "Manual"},
		"none chosen":                {listsOf(ciAuto, ciAuto, "-"), nil, first + "Manual"},
		"the host's list for all":    {listsOf(ciAuto, "-", "-"), both, first + "Automatic" + session + "The one it is for"},
		"the same in each":           {listsOf(ciNext, ciNext, ciNext), both, first + "Next turn" + session + "The one it is for"},
		"another way in one":         {listsOf(ciAuto, ciAuto, ciNext), both, first + "differs by folder" + session + "The one it is for"},
		"a folder's list alone":      {listsOf("", ciAuto, "-"), []string{"notes"}, first + "differs by folder" + session + "The one it is for"},
		"a folder it does not go to": {listsOf(ciAuto, ciAuto, ciNext), []string{"notes"}, first + "Automatic" + session + "The one it is for"},
		"by an item for everybody":   {listsOf(`{way = "ask_first"}`, "-", "-"), both, first + "Ask first" + session + "The one it is for"},
		"replies are not looked at":  {listsOf(`{kind = "reply", way = "automatic"}`, "-", "-"), both, first + "Manual"},
		"a session of one folder": {listsOf(`{from = "extension:ci", way = "automatic", session = "notes/1"}`, `{from = "extension:ci", way = "automatic", session = "notes/1"}`, ciAuto), both,
			first + "Automatic" + session + "notes/1  First"},
		"two sessions": {listsOf(`{from = "extension:ci", way = "automatic", session = "notes/1"}`, `{from = "extension:ci", way = "automatic", session = "notes/2"}`, ciAuto), both,
			first + "Automatic" + session + "differs by folder"},
		"the same time, written otherwise": {listsOf(`{from = "extension:ci", way = "scheduled", timing = {every = "60m"}}`, `{from = "extension:ci", way = "scheduled", timing = {every = "1h"}}`, ""), []string{"notes"},
			first + "Scheduled|Delivery timing=Every hour" + session + "The one it is for"},
		"two times": {listsOf(`{from = "extension:ci", way = "scheduled", timing = {at = "09:00"}}`, `{from = "extension:ci", way = "scheduled", timing = {every = "1h"}}`, ""), []string{"notes"},
			first + "Scheduled|Delivery timing=differs by folder" + session + "The one it is for"},
		"a timing that is not offered": {listsOf(`{from = "extension:ci", way = "scheduled", timing = {at = "09:00", days = ["mon"]}}`, "-", ""), []string{"notes"},
			first + "Scheduled|Delivery timing=Every Monday at 09:00" + session + "The one it is for"},
	} {
		w := newWorld(t, c.o)
		w.open("a", "notes", "1")
		w.open("b", "notes", "2")
		w.sessions[0].Title = "First"
		d := w.deliveryOf(inbox.DeliveryArgs{Folders: c.had, Had: append([]string{}, c.had...)})
		if got := rowsOf(d); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
		if len(d.Edits) != 0 || len(d.Shown.Picked) != 0 {
			t.Errorf("%s: a row left alone writes %s", name, listsNow(d))
		}
	}
}

// At an add the menu begins with what the lists of the ticked folders do, and follows each
// tick; what was picked stays picked. Nothing is written by what is only shown.
func TestTheMenuOfAnAddBeginsWithWhatTheTickedFoldersDo(t *testing.T) {
	t.Parallel()
	const first, session = "Message delivery=", "|Session=The one it is for"
	const auto, next = `{way = "automatic"}`, `{way = "next_turn"}`
	for name, c := range map[string]struct {
		o       opt
		folders []string
		want    string
	}{
		"nothing set":                      {listsOf("", "-", "-"), both, first + "Manual"},
		"none ticked":                      {listsOf(auto, auto, auto), nil, first + "Manual"},
		"everything automatic in it":       {listsOf("", auto, ""), []string{"notes"}, first + "Automatic" + session},
		"another sender's item alone":      {listsOf("", `{from = "web", way = "automatic"}, {from = "extension:other", way = "automatic"}`, ""), []string{"notes"}, first + "Manual"},
		"two that differ":                  {listsOf("", auto, next), both, first + "differs by folder" + session},
		"one that follows the host's":      {listsOf(next, "-", ""), []string{"notes"}, first + "Next turn" + session},
		"the host's beside one of its own": {listsOf(next, auto, ""), []string{"notes"}, first + "Automatic" + session},
		"an item of the user's for it":     {listsOf("", ciNext+", "+auto, ""), []string{"notes"}, first + "Next turn" + session},
	} {
		w := newWorld(t, c.o)
		d := w.deliveryOf(inbox.DeliveryArgs{Folders: c.folders, Had: []string{}})
		if got := rowsOf(d); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
		if saved := w.deliveryOf(inbox.DeliveryArgs{Folders: c.folders, Had: []string{}, Shown: &d.Shown}); len(saved.Edits) != 0 || len(d.Edits) != 0 {
			t.Errorf("%s: left alone it writes %s", name, listsNow(saved))
		}
	}

	// Where a permission mode stops such a turn it says so, with each folder's own way.
	o := listsOf("", auto, `{way = "ask_first"}`)
	o.modes = map[string]string{"notes": "default", "web": "dontAsk"}
	if got := strings.Join(newWorld(t, o).deliveryOf(inbox.DeliveryArgs{Folders: both, Had: []string{}}).Says, " "); got != "Messages from extension:ci start a turn in the session each is for as soon as they arrive. Claude tells you about them and does not act on them. "+
		"Each turn uses usage and reads the whole context of its session. The session each is for asks you before messages from extension:ci come in. The sessions of notes start in the mode default, where a turn of its own stops at the first permission question. "+
		"The sessions of web start in the mode dontAsk, which denies the question: there the messages come in when you next speak." {
		t.Errorf("the modes: %q", got)
	}

	w := newWorld(t, listsOf("", auto, next))
	d := w.deliveryOf(inbox.DeliveryArgs{Had: []string{}})
	tick := func(want string, folders ...string) {
		t.Helper()
		d = w.deliveryOf(inbox.DeliveryArgs{Folders: folders, Had: []string{}, Shown: &d.Shown})
		if got := rowsOf(d); got != want {
			t.Errorf("%v: %s, want %s", folders, got, want)
		}
	}
	tick(first+"Automatic"+session, "notes")
	tick(first+"differs by folder"+session, "notes", "web")
	tick(first+"Next turn"+session, "web")
	tick(first + "Manual")
	tick(first+"Automatic"+session, "notes")
	d = w.deliveryOf(inbox.DeliveryArgs{Folders: []string{"notes"}, Had: []string{}, Shown: &d.Shown, Do: &decl.ListDo{What: decl.ListSet, Field: "way", Values: []string{"ask_first"}}})
	tick(first+"Ask first"+session, "notes", "web")
	if got := listsNow(d); got != "defaults: [{ from = 'ci', way = 'ask_first' }]\nnotes: [{ from = 'ci', way = 'ask_first' }, { way = 'automatic' }]\nweb: [{ from = 'ci', way = 'ask_first' }, { way = 'next_turn' }]" {
		t.Errorf("picked before the second was ticked:\n%s", got)
	}
}

// What was picked fits what is ticked by then: a session of a folder that is ticked no more is
// not picked any longer, and scheduled has a timing whatever the lists say.
func TestWhatIsPickedAtAnAddFollowsTheTicks(t *testing.T) {
	t.Parallel()
	w := newWorld(t, listsOf("", `{way = "automatic"}`, `{way = "automatic", session = "web/1"}`))
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	add := func(d inbox.DeliveryReply, do *decl.ListDo, folders ...string) inbox.DeliveryReply {
		return w.deliveryOf(inbox.DeliveryArgs{Folders: folders, Had: []string{}, Shown: &d.Shown, Do: do})
	}
	d := add(w.deliveryOf(inbox.DeliveryArgs{Folders: both, Had: []string{}}), &decl.ListDo{What: decl.ListSet, Field: "session", Values: []string{"notes/1"}}, both...)
	if d = add(add(d, nil, "web"), nil, both...); len(d.Edits)+len(d.Shown.Picked) != 0 {
		t.Errorf("the session of a folder unticked and ticked again: %+v, %s", d.Shown, listsNow(d))
	}
	at := func(times string) string { return `{way = "scheduled", timing = ` + times + `}` }
	w = newWorld(t, listsOf("", at(`{at = "09:00"}`), at(`{every = "1h"}`)))
	d = add(w.deliveryOf(inbox.DeliveryArgs{Folders: both, Had: []string{}}), &decl.ListDo{What: decl.ListSet, Field: "way", Values: scheduled[1:]}, both...)
	if got := rowsOf(add(d, nil)); got != "Message delivery=Scheduled|Delivery timing=Every 30 minutes|Session=The one it is for" {
		t.Errorf("scheduled without a folder: %s", got)
	}

	// The list of a folder that names a session says that session's notes, beside those of others.
	o := listsOf("", `{way = "automatic", session = "notes/1"}`, `{way = "ask_first"}`)
	o.modes = map[string]string{"web": "dontAsk"}
	w = newWorld(t, o)
	w.open("a", "notes", "1")
	says := strings.Join(w.deliveryOf(inbox.DeliveryArgs{Folders: both, Had: []string{}}).Says, " ")
	for _, want := range []string{"start a turn in notes/1 as soon as they arrive.", "Each turn uses usage and reads the whole context of notes/1", "The sessions of web start in the mode dontAsk"} {
		if !strings.Contains(says, want) {
			t.Errorf("no %q in %q", want, says)
		}
	}
}

// What is picked goes into the lists of the folders and the host's, and nothing else of them
// changes; a folder newly chosen gets what is shown.
func TestWhatIsPickedInTheExtensionsMenuIsWrittenIntoTheLists(t *testing.T) {
	t.Parallel()
	const every = "timing = { every = '30m' }, way = 'scheduled' }"
	for name, c := range map[string]struct {
		o            opt
		folders, had []string
		picks        [][]string
		want         string
	}{
		"at an add, left at manual":                         {listsOf("", "-", ""), both, nil, nil, ""},
		"at an add, where an item for everybody takes them": {listsOf(`{way = "next_turn"}`, "-", ""), []string{"notes"}, nil, nil, ""},
		"at an add, manual where an item for everybody takes them": {listsOf(`{way = "next_turn"}`, "-", ""), []string{"notes"}, nil, [][]string{{"way", "manual"}},
			"defaults: [{ from = 'ci', way = 'manual' }, { way = 'next_turn' }]"},
		"at an add, one row picked and the way left": {listsOf("", `{way = "automatic"}`, `{way = "next_turn"}`), both, nil, [][]string{{"session", "notes/1"}},
			"notes: [{ from = 'ci', session = 'notes/1', way = 'automatic' }, { way = 'automatic' }]"},
		"at an add, an item of the user's for it is left":           {listsOf("", ciNext, `{way = "automatic"}`), both, nil, nil, ""},
		"a folder newly chosen where the ways differ keeps its own": {listsOf(ciAuto, ciNext, `{way = "ask_first"}`), both, []string{"notes"}, nil, ""},
		"at an add, automatic": {listsOf("", "-", ciNext), both, nil, [][]string{{"way", "automatic"}},
			"defaults: [{ from = 'ci', way = 'automatic' }]\nweb: [{ from = 'ci', way = 'automatic' }]"},
		"a session, for its own folder and the host": {listsOf("", "", ""), both, nil, [][]string{{"way", "automatic"}, {"session", "notes/1"}},
			"defaults: [{ from = 'ci', session = 'notes/1', way = 'automatic' }]\nnotes: [{ from = 'ci', session = 'notes/1', way = 'automatic' }]\nweb: [{ from = 'ci', way = 'automatic' }]"},
		"the session alone": {listsOf(ciAuto, ciNext, ""), both, both, [][]string{{"session", "notes/1"}},
			"defaults: [{ from = 'ci', session = 'notes/1', way = 'automatic' }]\nnotes: [{ from = 'ci', session = 'notes/1', way = 'next_turn' }]"},
		"no session any more": {listsOf(ciAuto, `{from = "extension:ci", way = "automatic", session = "notes/1", content = "one_line"}`, ""), []string{"notes"}, []string{"notes"}, [][]string{{"session", "notes/2"}, {"session", "any"}},
			"notes: [{ content = 'one_line', from = 'ci', way = 'automatic' }]"},
		"the way alone, the sessions stay": {listsOf(`{from = "extension:ci", way = "automatic", session = "web/1"}`, `{from = "extension:ci", way = "next_turn", session = "notes/1"}`, "-"), []string{"notes"}, []string{"notes"}, [][]string{scheduled},
			"defaults: [{ from = 'ci', session = 'web/1', " + every + "]\nnotes: [{ from = 'ci', session = 'notes/1', " + every + "]"},
		"the timing alone": {listsOf(`{from = "extension:ci", way = "scheduled", timing = {at = "09:00"}}`, ciNext, `{from = "extension:ci", way = "scheduled", timing = {every = "1h"}, session = "web/1"}`), both, both, [][]string{{"timing", "at", "18:00"}},
			"defaults: [{ from = 'ci', timing = { at = '18:00' }, way = 'scheduled' }]\nweb: [{ from = 'ci', session = 'web/1', timing = { at = '18:00' }, way = 'scheduled' }]"},
		"manual takes the item out":                                   {listsOf("", `{way = "next_turn", from = "web"}, `+ciAuto, ciAuto), both, both, [][]string{{"way", "manual"}}, "notes: [{ from = 'web', way = 'next_turn' }]\nweb: []"},
		"one that others stand in":                                    {listsOf("", `{from = ["extension:ci", "web"], way = "next_turn", content = "one_line"}`, "-"), []string{"notes"}, []string{"notes"}, [][]string{scheduled}, "defaults: [{ from = 'ci', " + every + "]\nnotes: [{ content = 'one_line', from = 'ci', " + every + ", { content = 'one_line', from = ['web'], way = 'next_turn' }]"},
		"an item for replies keeps going to whom they are for":        {listsOf("", `{from = "extension:ci", kind = "reply", way = "next_turn"}`, ""), []string{"notes"}, []string{"notes"}, [][]string{{"way", "automatic"}, {"session", "notes/1"}}, "defaults: [{ from = 'ci', session = 'notes/1', way = 'automatic' }]\nnotes: [{ from = 'ci', kind = 'reply', way = 'automatic' }, { from = 'ci', session = 'notes/1', way = 'automatic' }]"},
		"items with a label too":                                      {listsOf("", `{from = "extension:ci", label = "urgent", way = "automatic", session = "notes/1"}, {from = "extension:ci", way = "next_turn", session = "notes/1"}`, ""), []string{"notes"}, []string{"notes"}, [][]string{scheduled}, "defaults: [{ from = 'ci', session = 'notes/1', " + every + "]\nnotes: [{ from = 'ci', label = 'urgent', session = 'notes/1', " + every + ", { from = 'ci', session = 'notes/1', " + every + "]"},
		"not taken from the session that an item for everybody names": {listsOf("", `{way = "next_turn", session = "notes/1"}`, ""), []string{"notes"}, []string{"notes"}, [][]string{scheduled}, "defaults: [{ from = 'ci', session = 'notes/1', " + every + "]\nnotes: [{ from = 'ci', session = 'notes/1', " + every + ", { session = 'notes/1', way = 'next_turn' }]"},
		"a session of one folder, where the other follows the host's list": {listsOf(ciAuto, "-", "-"), both, both, [][]string{{"session", "notes/1"}},
			"defaults: [{ from = 'ci', session = 'notes/1', way = 'automatic' }]\nweb: [{ from = 'ci', way = 'automatic' }]"},
		"two items that become the same": {listsOf("", `{from = "extension:ci", way = "automatic", session = "notes/1"}, {from = "extension:ci", way = "automatic", session = "notes/2"}`, ""), []string{"notes"}, []string{"notes"}, [][]string{{"session", "notes/2"}},
			"notes: [{ from = 'ci', session = 'notes/2', way = 'automatic' }]"},
		"no second item that is the same": {listsOf("", `{kind = "message", way = "manual"}, {from = "extension:ci", way = "manual"}`, ""), []string{"notes"}, []string{"notes"}, [][]string{{"way", "ask_first"}},
			"defaults: [{ from = 'ci', way = 'ask_first' }]\nnotes: [{ from = 'ci', way = 'ask_first' }, { kind = 'message', way = 'manual' }]"},
		"a manual item of its own": {listsOf(`{from = "extension:ci", way = "automatic", session = "notes/1"}`, `{from = "extension:ci", way = "manual"}`, ""), []string{"notes"}, []string{"notes"}, [][]string{{"way", "next_turn"}},
			"defaults: [{ from = 'ci', session = 'notes/1', way = 'next_turn' }]\nnotes: [{ from = 'ci', session = 'notes/1', way = 'next_turn' }]"},
		"a folder newly chosen gets what is shown": {listsOf(ciAuto, ciAuto, ""), both, []string{"notes"}, nil, "web: [{ from = 'ci', way = 'automatic' }]"},
		"but keeps an item of its own":             {listsOf(ciAuto, ciAuto, ciNext), both, []string{"notes"}, nil, ""},
		"and is left where it differs":             {listsOf("", ciAuto, ""), both, []string{"notes"}, nil, ""},
		"one no longer chosen":                     {listsOf(ciAuto, ciAuto, ciAuto), []string{"notes"}, both, nil, "web: []"},
		"one that it neither had nor gets":         {listsOf("", ciAuto, ciAuto), []string{"notes"}, []string{"notes"}, [][]string{{"way", "next_turn"}}, "defaults: [{ from = 'ci', way = 'next_turn' }]\nnotes: [{ from = 'ci', way = 'next_turn' }]"},
		"nowhere any more":                         {listsOf(ciAuto+`, {way = "next_turn"}`, "-", ciAuto), nil, both, nil, "defaults: [{ way = 'next_turn' }]\nweb: []"},
	} {
		w := newWorld(t, c.o)
		w.open("a", "notes", "1")
		w.open("b", "notes", "2")
		w.open("s", "web", "1")
		d := w.picks(c.folders, append([]string{}, c.had...), c.picks...)
		if got := listsNow(d); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, c.want)
		}
	}
}

// A session that the host's list names is shown, also of a folder that the extension does not
// send to any more, so that it can be taken out.
func TestASessionOfAFolderThatIsNotChosenIsShown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, listsOf(`{from = "extension:ci", way = "automatic", session = "web/1"}`, ciAuto, ""))
	w.open("s", "web", "1")
	if got := rowsOf(w.picks([]string{"notes"}, []string{"notes"})); got != "Message delivery=Automatic|Session=web/1" {
		t.Error(got)
	}
	if got := listsNow(w.picks([]string{"notes"}, []string{"notes"}, []string{"session", "any"})); got != "defaults: [{ from = 'ci', way = 'automatic' }]" {
		t.Error(got)
	}
}

// A folder that followed the host's list is told of, once it gets one of its own.
func TestAFolderThatGetsAListOfItsOwnByThePickIsNamed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, listsOf(ciAuto, "-", "-"))
	w.open("a", "notes", "1")
	if d := w.picks(both, both, []string{"way", "next_turn"}); len(d.Own) != 0 || len(d.Edits) != 1 {
		t.Errorf("the host's item does the same in both: %v, %s", d.Own, listsNow(d))
	}
	if d := w.picks(both, both, []string{"session", "notes/1"}); strings.Join(d.Own, ",") != "web" || len(d.Edits) != 2 {
		t.Errorf("%v, %s", d.Own, listsNow(d))
	}
}

func TestAPickThatDoesNotFitIsRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t, listsOf("", "", ""))
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	shown := inbox.DeliveryShown{DeliveryWay: inbox.DeliveryWay{Way: "automatic"}}
	for pick, want := range map[string]string{"session other web/1": "Ci may not send messages to web.", "session other notes/9": "There is no session notes/9; it is one of notes/1, notes/new.",
		"timing at noon": `"noon" is no time of day; write it as HH:MM, such as "09:00".`, "label x": `The menu has no row "label".`} {
		f := strings.Fields(pick)
		d := w.deliveryOf(inbox.DeliveryArgs{Folders: []string{"notes"}, Had: []string{"notes"}, Shown: &shown, Do: &decl.ListDo{What: decl.ListSet, Field: f[0], Values: f[1:]}})
		if d.Refused != want || d.Shown.Way != "automatic" || len(d.Shown.Picked) != 0 {
			t.Errorf("%s: %q, %+v", pick, d.Refused, d.Shown)
		}
	}
	for _, bad := range []inbox.DeliveryWay{{Way: "start"}, {Way: "next_turn", Timing: map[string]any{"every": "30m"}}, {Way: "scheduled"}} {
		if w.h.Call(coretest.Terminal(), false, inbox.OpDelivery, inbox.DeliveryArgs{Extension: "ci", Shown: &inbox.DeliveryShown{DeliveryWay: bad}}).OK {
			t.Errorf("%+v was taken", bad)
		}
	}
}
