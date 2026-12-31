package inbox_test

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/coretest/progtest"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/manifest"
)

// takes installs an extension that takes what kinds name, from the sessions
// of from (none: of every folder), and returns its credential.
func (w *world) takes(name string, kinds []string, from ...string) string {
	w.t.Helper()
	lay := w.c.Layout()
	hash, err := coretest.IssueCredential(lay, name)
	if err != nil {
		w.t.Fatal(err)
	}
	s := extform.Sending{Credential: hash, Folders: []string{"notes", "web"}, From: extform.Allowed{All: len(from) == 0, Folders: from}}
	for _, k := range kinds {
		kind, label, _ := strings.Cut(k, ":")
		t := manifest.Take{Kind: kind, Run: []string{"./take.sh"}}
		if label != "" {
			t.Label = []string{label}
		}
		s.Subscribe = append(s.Subscribe, t)
	}
	if err := coretest.SaveExtension(lay, name, extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: "/x/" + name}, Messages: &s}); err != nil {
		w.t.Fatal(err)
	}
	core.Extensions(w.c).Changed(name)
	w.h.Settle()
	return extform.Credential(lay, name)
}

func (w *world) changed(name string) {
	w.t.Helper()
	core.Extensions(w.c).Changed(name)
	w.h.Settle()
}

func (w *world) sendTool(folder, session, to, body string, labels ...string) (string, *api.Error) {
	w.t.Helper()
	text, e := w.tool(folder, session, "inbox_send", messaging.SendArgs{To: to, Text: body, Labels: labels})
	w.h.Settle()
	return text, e
}

func (w *world) next(id string) string {
	for _, r := range w.list(inbox.ListArgs{}).Messages {
		if r.ID == id && r.Next != nil {
			s := r.Next.What
			if r.Next.At != nil {
				s += " " + r.Next.At.Sub(w.h.Clock.Now()).String()
			}
			return s
		}
	}
	return ""
}

func TestASessionsMessageIsHandedToTheExtensionWhereTheUserLetsItsFolderSend(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	w.takes("ci", []string{"message:deploy", "reply"}, "notes")
	text, e := w.sendTool("notes", "a", "extension:ci", "build main", "deploy")
	if e != nil {
		t.Fatal(e)
	}
	contains(t, text, ": it is handed to its extension.")
	id := idOf(t, text)
	if len(w.handed) != 1 || w.state(id) != "read" {
		t.Fatalf("handed %+v, state %s", w.handed, w.state(id))
	}
	got := w.handed[0].Item
	if got.ID != id || got.Kind != "message" || got.From != "box/notes/1" || got.To != "extension:ci" || got.Text != "build main" ||
		got.Labels[0] != "deploy" {
		t.Fatalf("the item: %+v", got)
	}
	// The extension answers it later; the reply is the asking session's.
	back, e := w.apiSend(sent{From: "ci", ReplyTo: id, Text: "built"})
	if e != nil || w.read(back.ID).To != "box/notes/1" {
		t.Fatalf("the answer: %+v %v", back, e)
	}
	// Another folder, another label, and an extension that is not there or takes nothing.
	w.takes("quiet", nil)
	for name, c := range map[string][3]string{
		"another folder":    {"b", "extension:ci", "nestbox extensions set ci"},
		"no such label":     {"a", "extension:ci", "takes only messages labelled deploy"},
		"takes no messages": {"a", "extension:quiet", "takes no messages"},
		"not installed":     {"a", "extension:gone", "No installed extension gone takes messages"},
	} {
		folder := map[string]string{"a": "notes", "b": "web"}[c[0]]
		if _, e := w.sendTool(folder, c[0], c[1], "x"); e == nil || !strings.Contains(e.Message, c[2]) {
			t.Errorf("%s: %v", name, e)
		}
	}
	if len(w.handed) != 1 || w.rejected()[0].Fields["target"] == "box/extension:ci" {
		t.Fatalf("after the refusals: %d handed, %+v", len(w.handed), w.rejected()[0].Fields)
	}
}

func TestAReplyToAnExtensionsMessageIsHandedToItWhateverItsRowSays(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "web", "1")
	w.takes("chat", []string{"reply"}, "notes")
	asked, e := w.apiSend(sent{From: "chat", To: "web", Text: "which branch?", ID: "q-7"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e := w.tool("web", "a", "inbox_reply", messaging.ReplyArgs{ID: asked.ID, Text: "main"}); e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	if len(w.handed) != 1 {
		t.Fatalf("handed: %+v", w.handed)
	}
	if f := w.handed[0].Item; f.Kind != "reply" || f.Text != "main" || f.ReplyTo != asked.ID || f.SourceMsgID != "q-7" || f.From != "box/web/1" {
		t.Fatalf("the reply: %+v", f)
	}
}

func TestAnItemTheOutsideCannotTakeIsTriedAgainAndThoseBehindItWaitInOrder(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"message"})
	w.takes("other", []string{"message"})
	offline := true
	w.ends = func(tk handover.Task) extform.Outcome {
		if offline && tk.Extension == "ci" {
			return extform.Outcome{End: extform.Later, Reason: "offline"}
		}
		return extform.Outcome{End: extform.Done}
	}
	first := w.mustSend("a", "extension:ci", "one")
	second := w.mustSend("a", "extension:ci", "two")
	third := w.mustSend("a", "extension:other", "three")
	if w.next(first) != "retry 1m0s" || w.next(second) != "queued" || w.state(third) != "read" {
		t.Fatalf("next: %q, %q; the other extension's: %s", w.next(first), w.next(second), w.state(third))
	}
	w.h.Advance(time.Minute)
	if w.next(first) != "retry 5m0s" {
		t.Fatalf("after the second try: %q", w.next(first))
	}
	// A restart of the warden keeps how far it is.
	w.h.Restart()
	if n := w.next(first); n != "retry 5m0s" {
		t.Fatalf("after a restart: %q", n)
	}
	// Setting the extension tries at once.
	offline, w.handed = false, nil
	w.changed("ci")
	if len(w.handed) != 2 || w.handed[0].ID != first || w.handed[1].ID != second || w.state(second) != "read" {
		t.Fatalf("after set: %+v", w.handed)
	}
}

func TestAnItemThatFailsTwiceIsFailedCountedAndShownUntilItIsMarked(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"message"})
	broken := true
	w.ends = func(tk handover.Task) extform.Outcome {
		if broken && tk.Item.Text == "one" {
			return extform.Outcome{End: extform.Fault, Reason: "no token"}
		}
		return extform.Outcome{End: extform.Done}
	}
	id := w.mustSend("a", "extension:ci", "one")
	if w.state(id) != "unread" {
		t.Fatalf("after one fault: %s", w.state(id))
	}
	w.h.Advance(time.Minute)
	if w.state(id) != "failed" || w.next(id) != "" {
		t.Fatalf("after two: %s %q", w.state(id), w.next(id))
	}
	failure := func() string { r, _ := coretest.ExtensionRow(w.c.Layout(), "ci"); return r.Failure }
	if !strings.Contains(failure(), "no token") || w.failed() != 1 {
		t.Fatalf("failure %q, status %v", failure(), w.host("inbox"))
	}
	if l := ids(w.list(inbox.ListArgs{})); len(l) != 1 || l[0] != id {
		t.Fatalf("the list: %v", l)
	}
	text, e := w.tool("notes", "a", "inbox_sent_status", messaging.StatusArgs{ID: id})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, text, "failed, the extension could not take it: no token")
	// Marked unread, it is handed over anew.
	broken = false
	if r := w.h.Call(coretest.Terminal(), false, inbox.OpMark, inbox.MarkArgs{ID: id, State: "unread"}); !r.OK {
		t.Fatal(r.Error)
	}
	w.h.Settle()
	if w.state(id) != "read" || failure() != "" {
		t.Fatalf("marked unread: %s, failure %q", w.state(id), failure())
	}
}

func TestAnExtensionIsToldHowItsMessageStands(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: toFirst})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"state"})
	send := func(id, expires string) string {
		r, e := w.apiSend(sent{From: "ci", To: "notes", Text: "build " + id, ID: id, Expires: expires})
		if e != nil {
			t.Fatal(e)
		}
		return r.ID
	}
	expired := send("e", "1h")
	w.h.Advance(time.Hour)
	marked := send("m", "")
	for _, state := range []string{"read", "unread", "read"} {
		if _, e := w.tool("notes", "a", inbox.OpMark, inbox.MarkArgs{ID: marked, State: state}); e != nil {
			t.Fatal(e)
		}
	}
	done := send("d", "")
	w.turn("notes", "a")
	w.ack("notes", "a")
	w.h.Settle()
	answered := send("r", "")
	if _, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: answered, Text: "thanks"}); e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	var got []string
	for _, h := range w.handed {
		got = append(got, h.Item.SourceMsgID+" "+h.Item.State)
		if h.Item.Kind != "state" || h.Item.From != "" || h.Item.Reason != "" || h.Item.ReplyTo == "" {
			t.Errorf("state: %+v", h.Item)
		}
	}
	// Each new state is told, that of the one that was marked unread too.
	if want := "e expired, m read, m unread, m read, d read, r read"; strings.Join(got, ", ") != want {
		t.Fatalf("told: %s, want %s", strings.Join(got, ", "), want)
	}
	if w.handed[0].Item.ReplyTo != expired || w.handed[4].Item.ReplyTo != done {
		t.Fatal("a state does not name its message")
	}
	// It is kept as what became of the message, in the words of now.
	if r := w.read(w.handed[4].ID); r.Kind != "state" || r.Ended == nil || r.Ended.State != "read" {
		t.Errorf("the item as it is kept: %s, %+v", r.Kind, r.Ended)
	}
	// It is no reply to the message.
	if n := len(w.read(done).Replies); n != 0 {
		t.Fatalf("%d replies", n)
	}
}

func TestAnItemExpiresIsNotClaimedAndIsTakenBackWithItsExtension(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"message"})
	w.ends = func(handover.Task) extform.Outcome { return extform.Outcome{Reason: "offline"} }
	id := w.mustSend("a", "extension:ci", "one")
	if _, e := w.tool("notes", "a", inbox.OpClaim, inbox.IDArgs{ID: id}); e == nil || !strings.Contains(e.Message, "no session claims it") {
		t.Fatalf("a claim: %v", e)
	}
	w.h.Clock.Advance(7 * 24 * time.Hour)
	w.h.Settle()
	if s := w.state(id); s != "expired" {
		t.Fatalf("after a week: %s", s)
	}
	id = w.mustSend("a", "extension:ci", "two")
	if err := coretest.RemoveExtension(w.c.Layout(), "ci"); err != nil {
		t.Fatal(err)
	}
	w.changed("ci")
	if s := w.state(id); s != "failed" {
		t.Fatalf("the extension removed: %s", s)
	}
	text, e := w.tool("notes", "a", "inbox_sent_status", messaging.StatusArgs{ID: id})
	if e != nil || !strings.Contains(text, "could not take it: the extension was removed") {
		t.Fatalf("the sender sees %q (%v)", text, e)
	}
}

func TestTheListSaysWhatHappensNextWithAMessage(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: folderOf("notes", `{label = "one", way = "automatic", session = "notes/1"}`, `{label = "manual", way = "manual"}`, nextTurn) +
		folderOf("web", nextTurn)})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	label := func(l string) func(*inbox.Draft) { return func(d *inbox.Draft) { d.Labels = []string{l} } }
	for id, want := range map[string]string{
		w.mustSend("a", "notes", "x"):                    "",
		w.mustSend("a", "notes", "x", label("turn")):     "",
		w.mustSend("b", "notes", "x", label("one")):      extform.NextNow,
		w.mustSend("b", "notes/1", "x", label("manual")): extform.NextManual,
		w.mustSend("a", "web/1", "x"):                    extform.NextTurn,
	} {
		if got := w.next(id); got != want {
			t.Errorf("next %q, want %q", got, want)
		}
	}
	// Nothing comes into a session that ended.
	w.end("b")
	r, err := w.send("a", "box/web/1", "x")
	if err != nil || r.Delivery != inbox.DeliveryWaits || r.Next != nil {
		t.Fatalf("to an ended session: %+v %v", r, err)
	}
}

func (w *world) mark(id, state string) {
	w.t.Helper()
	if r := w.h.Call(coretest.Terminal(), false, inbox.OpMark, inbox.MarkArgs{ID: id, State: state}); !r.OK {
		w.t.Fatal(r.Error)
	}
	w.h.Settle()
}

func TestAFailedItemMarkedUnreadLateHasAnotherWeek(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"message"})
	end := extform.Outcome{End: extform.Fault, Reason: "no token"}
	w.ends = func(handover.Task) extform.Outcome { return end }
	id := w.mustSend("a", "extension:ci", "one")
	w.h.Advance(time.Minute)
	w.h.Clock.Advance(8 * 24 * time.Hour)
	w.h.Settle()
	end = extform.Outcome{Reason: "offline"}
	w.mark(id, "unread")
	w.mustSend("a", "extension:ci", "two")
	if s := w.state(id); s != "unread" || w.next(id) != "retry 1m0s" {
		t.Fatalf("eight days later: %s %q", s, w.next(id))
	}
	w.h.Clock.Advance(7 * 24 * time.Hour)
	w.h.Settle()
	if s := w.state(id); s != "expired" {
		t.Fatalf("another week later: %s", s)
	}
}

func TestThoseBehindAnItemThatIsGoneAreNextAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"message"})
	w.ends = func(tk handover.Task) extform.Outcome {
		if strings.HasPrefix(tk.Item.Text, "stuck") {
			return extform.Outcome{Reason: "offline"}
		}
		return extform.Outcome{End: extform.Done}
	}
	for name, gone := range map[string]func(id string){
		"expired": func(string) { w.h.Advance(30 * time.Second) },
		"handed over": func(id string) {
			if _, err := w.m.Reassign(id, "web", inbox.Source{}, true); err != nil {
				t.Fatal(err)
			}
			w.h.Settle()
		},
		"marked": func(id string) { w.mark(id, "read") },
	} {
		first := w.mustSend("a", "extension:ci", "stuck "+name, func(d *inbox.Draft) { d.ExpiresAt = w.h.Clock.Now().Add(30 * time.Second) })
		behind := w.mustSend("a", "extension:ci", "next")
		if s := w.state(behind); s != "unread" {
			t.Fatalf("%s: overtook: %s", name, s)
		}
		gone(first)
		if s := w.state(behind); s != "read" {
			t.Errorf("%s: the one behind is %s", name, s)
		}
	}
}

func TestAnItemHandedOverToAFolderWhileItsProgramRunsStaysTheFolders(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"message"})
	for _, end := range []extform.End{extform.Done, extform.Refused} {
		w.ends = func(tk handover.Task) extform.Outcome {
			if _, err := w.m.Reassign(tk.ID, "web", inbox.Source{}, true); err != nil {
				t.Fatal(err)
			}
			return extform.Outcome{End: end}
		}
		id := w.mustSend("a", "extension:ci", "one")
		if r := w.read(id); r.State != "unclaimed" || r.To != "box/web" {
			t.Errorf("end %v: %s for %s", end, r.State, r.To)
		}
	}
}

func TestAnItemPastItsValidityIsNotHandedOverAfterASleep(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"message"})
	w.ends = func(handover.Task) extform.Outcome { return extform.Outcome{Reason: "offline"} }
	id := w.mustSend("a", "extension:ci", "one", func(d *inbox.Draft) { d.ExpiresAt = w.h.Clock.Now().Add(5 * time.Minute) })
	w.handed = nil
	w.h.Clock.Advance(8 * time.Hour)
	w.h.Settle()
	if len(w.handed) != 0 || w.state(id) != "expired" {
		t.Fatalf("after eight hours: %d handed, %s", len(w.handed), w.state(id))
	}
}

func TestAnExtensionIsNotToldOfAMessageThatEndedBeforeItAsked(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", nil)
	r, e := w.apiSend(sent{From: "ci", To: "notes", Text: "x"})
	if e != nil {
		t.Fatal(e)
	}
	w.mark(r.ID, "read")
	w.takes("ci", []string{"state"})
	w.read(r.ID)
	if _, e := w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: r.ID}); e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	if len(w.handed) != 0 {
		t.Fatalf("told: %+v", w.handed)
	}
}

func TestTheProblemOfAnExtensionGoesWithItsLastFailedItemAndAnUnreadableRecordTakesNothingBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"message"})
	w.ends = func(handover.Task) extform.Outcome {
		return extform.Outcome{End: extform.Fault, Reason: "no token"}
	}
	failed := func() bool { return len(core.Extensions(w.c).Failing()) > 0 }
	id := w.mustSend("a", "extension:ci", "one")
	w.h.Advance(time.Minute)
	if !failed() {
		t.Fatal("no problem noted")
	}
	w.c.Notify(core.NotifySweep, sweepAt(w, 31*24*time.Hour))
	w.h.Settle()
	if failed() || len(ids(w.list(inbox.ListArgs{All: true}))) != 0 {
		t.Fatalf("after the sweep: problem %v, %s", failed(), id)
	}
	w.ends = func(handover.Task) extform.Outcome { return extform.Outcome{Reason: "offline"} }
	id = w.mustSend("a", "extension:ci", "two")
	if err := coretest.ChangeExtension(w.c.Layout(), "ci", func(r *extform.Row) { r.Unread = "its record cannot be read" }); err != nil {
		t.Fatal(err)
	}
	w.changed("ci")
	if s := w.state(id); s != "unread" {
		t.Fatalf("with an unreadable record: %s", s)
	}
}

// The week is the program's; a folder's message has no end of its own.
func TestAMessageHandedOverFromAnExtensionToAFolderNoLongerEndsWithTheExtensionsWeek(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: toFirst})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	w.takes("ci", []string{"message"})
	w.ends = func(handover.Task) extform.Outcome {
		return extform.Outcome{End: extform.Fault, Reason: "no token"}
	}
	id := w.mustSend("a", "extension:ci", "one")
	own := w.mustSend("a", "extension:ci", "two", func(d *inbox.Draft) { d.ExpiresAt = w.h.Clock.Now().Add(9 * time.Hour) })
	w.h.Advance(8 * time.Hour)
	for _, i := range []string{id, own} {
		if _, e := w.tool("notes", "a", inbox.OpReassign, inbox.ReassignArgs{ID: i, To: "web"}); e != nil {
			t.Fatal(e)
		}
	}
	w.h.Clock.Advance(8 * 24 * time.Hour)
	w.h.Settle()
	if s := w.state(own); s != "expired" {
		t.Errorf("the end its sender gave it: %s", s)
	}
	contains(t, w.prompt("web", "b", "hello"), "| one")
}

func TestAnExtensionThatTakesNoMessagesAnyMoreHasNoProblemWithThem(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"message"})
	w.ends = func(handover.Task) extform.Outcome {
		return extform.Outcome{End: extform.Fault, Reason: "no token"}
	}
	w.mustSend("a", "extension:ci", "one")
	w.h.Advance(time.Minute)
	if r, _ := coretest.ExtensionRow(w.c.Layout(), "ci"); r.Failure == "" {
		t.Fatal("no failure to take back")
	}
	if err := coretest.SaveExtension(w.c.Layout(), "ci", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: "/x/ci"}}); err != nil {
		t.Fatal(err)
	}
	w.changed("ci")
	if r, _ := coretest.ExtensionRow(w.c.Layout(), "ci"); r.Failure != "" {
		t.Fatalf("the failure stays: %s", r.Failure)
	}
}

// Nobody told of the removal: a session's message to the extension has its row
// read first, so that nothing is written for one that is gone.
func TestAMessageToAnExtensionRemovedByHandIsRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"message"})
	send := func() *api.Error {
		_, e := w.tool("notes", "a", "inbox_send", map[string]any{"to": "extension:ci", "text": "one"})
		return e
	}
	if e := send(); e != nil {
		t.Fatalf("while it is there: %v", e)
	}
	if err := coretest.RemoveExtension(w.c.Layout(), "ci"); err != nil {
		t.Fatal(err)
	}
	if e := send(); e == nil || !strings.Contains(e.Message, "No installed extension ci takes messages") {
		t.Fatalf("after its folder was deleted: %v", e)
	}
}

func TestTheOneBehindAnItemThatFailedIsHandedOver(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"message"})
	w.ends = func(tk handover.Task) extform.Outcome {
		if tk.Item.Text == "one" {
			return extform.Outcome{End: extform.Fault, Reason: "no token"}
		}
		return extform.Outcome{End: extform.Done}
	}
	first, second := w.mustSend("a", "extension:ci", "one"), w.mustSend("a", "extension:ci", "two")
	if s := w.state(second); s != "unread" || w.next(second) != "queued" {
		t.Fatalf("after one fault: %s %q", s, w.next(second))
	}
	w.h.Advance(time.Minute)
	if w.state(first) != "failed" || w.state(second) != "read" {
		t.Errorf("after two: %s, the one behind it %s", w.state(first), w.state(second))
	}
}

// The warden ends while the program has an item: whether it took it is not known, so it is
// handed over again, and its id tells the repetition.
func TestAnItemThatWasWithItsProgramWhenTheWardenEndedIsHandedOverAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.takes("ci", []string{"message"})
	w.ends = func(handover.Task) extform.Outcome {
		if len(w.handed) == 1 {
			w.h.W.Close()
		}
		return extform.Outcome{End: extform.Done}
	}
	id := w.mustSend("a", "extension:ci", "one")
	w.h.Restart()
	if len(w.handed) != 2 || w.handed[0].ID != id || w.handed[1].ID != id || w.handed[1].Item.ID != id || w.state(id) != "read" {
		t.Fatalf("handed over: %+v, the message is %s", w.handed, w.state(id))
	}
}

// program installs the extension ci in a folder of its own, whose manifest has more beside
// what it takes, and has its items handed to its program run by the warden's own way.
func (w *world) program(run, more string) (rec extform.Record) {
	w.t.Helper()
	w.takes("ci", []string{"message"})
	dir, lay := w.t.TempDir(), w.c.Layout()
	write(w.t, filepath.Join(dir, manifest.File), extdir.Head("ci", "1.0.0", "b")+`, `+more+`"messages": {"subscribe": [{"kind": "message", "run": ["`+run+`"]}]}}`)
	row, _ := coretest.ExtensionRow(lay, "ci")
	rec = row.Record
	rec.Source.Address = dir
	if err := coretest.SaveExtension(lay, "ci", rec); err != nil {
		w.t.Fatal(err)
	}
	w.changed("ci")
	w.run = handover.Programs(func(ctx context.Context, h extform.Handing, environ []string) extform.Outcome {
		return core.Extensions(w.c).Hand(ctx, h, environ)
	}, nil)
	return rec
}

func TestWhatWaitsForASettingOfItsExtensionGoesOnceItHasAValue(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	rec := w.program("true", `"settings": [{"key": "server", "ask": "Which server?"}], `)
	first, second := w.mustSend("a", "extension:ci", "one"), w.mustSend("a", "extension:ci", "two")
	if w.next(first) != "retry 1m0s" || w.next(second) != "queued" {
		t.Fatalf("without a value: %q, %q", w.next(first), w.next(second))
	}
	rec.Settings = map[string]string{"server": "https://example.com"}
	if err := coretest.SaveExtension(w.c.Layout(), "ci", rec); err != nil {
		t.Fatal(err)
	}
	w.changed("ci")
	if w.state(first) != "read" || w.state(second) != "read" {
		t.Errorf("with one: %s, %s", w.state(first), w.state(second))
	}
}

// Nobody touches the extension or its message: they wait under a version that cannot run it,
// and go on at the start of one that can, however long the next try was off.
func TestWhatWaitsForAnExtensionIsHandedOverOnceTheVersionInUseCanRunIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.h.RestartAs("0.5.0")
	w.open("a", "notes", "1")
	w.program("true", `"needs": {"nestbox": "0.6.0"}, `)
	first, second := w.mustSend("a", "extension:ci", "one"), w.mustSend("a", "extension:ci", "two")
	w.h.Advance(time.Hour)
	waits := func(when string) {
		t.Helper()
		if s, next := w.state(first), w.next(first); s != "unread" || !strings.HasPrefix(next, "retry ") {
			t.Fatalf("%s: %s %q", when, s, next)
		}
	}
	waits("under 0.5.0")
	w.h.Restart()
	waits("at another start of it")
	const why = "ci cannot be used now: needs nestbox 0.6.0 or newer; this is 0.5.0."
	if rows, below := w.listed(inbox.ListArgs{}); !slices.Equal(below, []string{why}) {
		t.Errorf("below the list, which has %d: %q", len(rows), below)
	}
	var read inbox.Row
	w.h.Decode(w.h.Call(coretest.Terminal(), false, inbox.OpRead, inbox.IDArgs{ID: first}), &read)
	if read.Why != why {
		t.Errorf("the message read alone says %q", read.Why)
	}
	w.h.RestartAs("0.6.0")
	if rows, below := w.listed(inbox.ListArgs{All: true}); len(below) != 0 {
		t.Errorf("below the list of %d that were handed over: %q", len(rows), below)
	}
	if a, b := w.state(first), w.state(second); a != "read" || b != "read" {
		t.Errorf("under 0.6.0: %s, %s, next %q", a, b, w.next(first))
	}
}

// What its program put off is tried once at a start, and then waits its time as before.
func TestAStartTriesOnceWhatWaitsForAnExtension(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.program("true", "")
	w.run = nil
	w.ends = func(handover.Task) extform.Outcome { return extform.Outcome{End: extform.Later, Reason: "offline"} }
	first := w.mustSend("a", "extension:ci", "one")
	w.mustSend("a", "extension:ci", "two")
	w.h.Advance(6 * time.Minute)
	if len(w.handed) != 3 || w.next(first) != "retry 15m0s" {
		t.Fatalf("before: %d tries, %q", len(w.handed), w.next(first))
	}
	w.h.Restart()
	if len(w.handed) != 4 || w.handed[3].ID != first || w.next(first) != "retry 1h0m0s" {
		t.Fatalf("at the start: %d tries, %q", len(w.handed), w.next(first))
	}
	w.h.Advance(59 * time.Minute)
	if len(w.handed) != 4 {
		t.Errorf("after it: %d tries", len(w.handed))
	}
}

// A program that is missing is looked for while something waits for it: once it is there, or
// the environment has the folder it is in, the oldest item goes at once.
func TestWhatWaitsForAMissingProgramGoesOnceItIsThere(t *testing.T) {
	t.Parallel()
	for name, back := range map[string]func(w *world, bin string){
		"it is in PATH again": func(w *world, bin string) {
			progtest.Script(w.t, filepath.Join(bin, "ci-take"), "exit 0")
			w.h.Advance(30 * time.Second)
		},
		"PATH has its folder": func(w *world, _ string) {
			other := w.t.TempDir()
			progtest.Script(w.t, filepath.Join(other, "ci-take"), "exit 0")
			w.c.Publish(facts.SetEnviron([]string{"PATH=" + other + ":/usr/bin:/bin"}))
			w.h.Settle()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, bin := newWorld(t, opt{}), t.TempDir()
			w.open("a", "notes", "1")
			w.c.Publish(facts.SetEnviron([]string{"PATH=" + bin + ":/usr/bin:/bin"}))
			w.program("ci-take", "")
			first, second := w.mustSend("a", "extension:ci", "one"), w.mustSend("a", "extension:ci", "two")
			w.h.Advance(25 * time.Minute)
			if s, tries := w.state(first), len(w.handed); s != "unread" || tries != 4 || w.next(first) != "retry 56m0s" {
				t.Fatalf("without it: %s after %d tries, %q", s, tries, w.next(first))
			}
			back(w, bin)
			if a, b := w.state(first), w.state(second); a != "read" || b != "read" {
				t.Errorf("%s, %s, next %q", a, b, w.next(first))
			}
		})
	}
}
