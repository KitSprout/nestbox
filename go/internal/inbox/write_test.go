package inbox_test

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/inbox"
)

func TestAMessageShowsItsSourceTargetNumberAndTimeAndSurvivesARestart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("c1", "notes", "1")
	id := w.mustSend("c1", "web", "please check the build")
	row := w.read(id)
	if !strings.HasPrefix(row.ID, "msg-") || row.Source.Type != "session" || row.Source.Address != "box/notes/1" ||
		row.Target.Type != "folder" || row.Target.Address != "box/web" || row.CreatedAt.IsZero() || row.State != "unread" {
		t.Fatalf("the message: %+v", row)
	}
	// Claimed before the restart, it stays claimed after it.
	w.open("c2", "web", "1")
	if _, e := w.tool("web", "c2", inbox.OpClaim, inbox.IDArgs{ID: id}); e != nil {
		t.Fatal(e)
	}
	w.h.Restart()
	got := w.read(id)
	if got.State != "in_progress" || got.ClaimedBy != "c2" || got.Body != "please check the build" {
		t.Fatalf("after the restart: %+v", got)
	}
}

func TestTheSameMessageNumberFromTheSameSourceIsHeldOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("c1", "notes", "1")
	same := func(d *inbox.Draft) { d.SourceMsgID = "n-7" }
	a := w.mustSend("c1", "web", "one", same)
	r, err := w.send("c1", "web", "one again", same)
	if err != nil || r.ID != a || !r.Duplicate {
		t.Fatalf("the second: %+v %v", r, err)
	}
	if l := w.list(inbox.ListArgs{}); len(ids(l)) != 1 {
		t.Fatalf("held: %v", ids(l))
	}
	if len(w.rejected()) != 0 {
		t.Fatal("a duplicate was recorded as refused")
	}
}

func TestAnUnknownTargetIsRefusedRecordedWithoutContentAndHandedToTheKeeper(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.open("c1", "notes", "1")
	_, err := w.send("c1", "box/nowhere", "secret text")
	rf, ok := err.(*inbox.Refusal)
	if !ok || rf.Reason != inbox.ReasonTargetUnknown || rf.Kept.ID != "blk-1" {
		t.Fatalf("refusal: %#v", err)
	}
	ev := w.rejected()
	if len(ev) != 1 {
		t.Fatalf("events: %+v", ev)
	}
	f := ev[0].Fields
	if f["reason"] != "target_unknown" || f["sender"] != "box/notes/1" || f["target"] != "box/nowhere" ||
		f["content_id"] != "blk-1" || f["size"] != "11" || f["time"] == "" {
		t.Fatalf("fields: %v", f)
	}
	if strings.Contains(ev[0].What+ev[0].ToDo+asJSON(f), "secret") {
		t.Fatal("the event carries the content")
	}
	if len(w.kept) != 1 || string(w.kept[0].Content) != "secret text" || w.kept[0].Reason != "target_unknown" {
		t.Fatalf("kept: %+v", w.kept)
	}
}

func TestWithNoKeeperTheRefusalSaysTheContentWasNotRecorded(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("c1", "notes", "1")
	if _, err := w.send("c1", "ghost", "x"); err == nil {
		t.Fatal("sent to nothing")
	}
	if f := w.rejected()[0].Fields; f["not_recorded"] != "no_keeper" || f["content_id"] != "" {
		t.Fatalf("fields: %v", f)
	}
}

func TestOverTheRateCapTheExcessIsRefusedAndRecorded(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[messaging]\nrate_per_minute = 2\n"})
	w.open("c1", "notes", "1")
	w.mustSend("c1", "web", "1")
	w.mustSend("c1", "web", "2")
	_, err := w.send("c1", "web", "3")
	if rf, ok := err.(*inbox.Refusal); !ok || rf.Reason != inbox.ReasonRate {
		t.Fatalf("third: %v", err)
	}
	if ev := w.rejected(); len(ev) != 1 || ev[0].Fields["reason"] != "rate" {
		t.Fatalf("events: %+v", ev)
	}
	w.h.Advance(time.Minute)
	w.mustSend("c1", "web", "4")
}

func TestAMessageOverTheSizeCapIsRefusedAndTheAnswerSaysToSendAPath(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[messaging]\nmax_body_kb = 1\n"})
	w.open("c1", "notes", "1")
	_, err := w.send("c1", "web", strings.Repeat("a", 2000))
	rf, ok := err.(*inbox.Refusal)
	if !ok || rf.Reason != inbox.ReasonSize || !strings.Contains(rf.Message, "path") {
		t.Fatalf("refusal: %v", err)
	}
	if w.rejected()[0].Fields["size"] != "2000" {
		t.Fatal("the size is not recorded")
	}
}

func TestAFolderRestrictedToItselfReachesOnlyItsFolderTheEntryAndItsPairsAndRepliesPass(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\n[folder.messaging]\nscope = \"folder\"\n" +
		"scope_pairs = [{ to = \"docs\" }]\n[[folder]]\nshort = \"web\"\npath = \"/w\"\n[[folder]]\nshort = \"docs\"\npath = \"/d\"\n"})
	w.open("c1", "notes", "1")
	w.open("c2", "web", "1")
	_, err := w.send("c1", "web", "out of scope")
	if rf, ok := err.(*inbox.Refusal); !ok || rf.Reason != inbox.ReasonScope {
		t.Fatalf("refusal: %v", err)
	}
	if f := w.rejected()[0].Fields; f["reason"] != "scope" {
		t.Fatalf("fields %v", f)
	}
	w.mustSend("c1", "notes", "own folder")
	w.mustSend("c1", "entry", "the entry")
	w.mustSend("c1", "docs", "a pair")
	// The folder's own session may still be answered from web, and its
	// reply back passes its scope.
	orig := w.mustSend("c2", "box/notes/1", "question")
	if _, err := w.m.WriteReply(inbox.Draft{Source: w.source("c1"), To: "box/web/1", Body: "answer", ReplyTo: orig}); err != nil {
		t.Fatalf("the reply: %v", err)
	}
}

func TestAMessageForAnotherHostIsKeptAndAnsweredNotSupported(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("c1", "notes", "1")
	r, err := w.send("c1", "otherbox/web", "hello")
	if err != nil || !r.NotSupported {
		t.Fatalf("answer: %+v %v", r, err)
	}
	if row := w.read(r.ID); row.Target.Address != "otherbox/web" {
		t.Fatalf("kept: %+v", row)
	}
}

func TestAnEarlierHostNameAddressesThisHost(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("c1", "notes", "1")
	w.open("c2", "web", "4")
	r, err := w.send("c1", "oldbox/web/4", "hi")
	if err != nil || r.NotSupported || w.read(r.ID).Target.Address != "box/web/4" {
		t.Fatalf("answer: %+v %v", r, err)
	}
}

func TestOnlyASessionOrNestboxWritesToTheInbox(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	_, err := w.m.Write(inbox.Draft{Source: inbox.Source{Type: "program"}, To: "web", Body: "x"})
	if rf, ok := err.(*inbox.Refusal); !ok || rf.Reason != inbox.ReasonSource {
		t.Fatalf("refusal: %v", err)
	}
}

func TestAFullInboxClearsEndedMessagesFirstThenRefusesSessionsButNotRepliesOrNestbox(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[inbox]\ncapacity = 2\n"})
	w.open("c1", "notes", "1")
	a := w.mustSend("c1", "web", "a")
	b := w.mustSend("c1", "web", "b")
	if r := w.h.Call(coretestTerminal(), false, inbox.OpMark, inbox.MarkArgs{ID: a, State: "done"}); !r.OK {
		t.Fatal(r.Error)
	}
	c := w.mustSend("c1", "web", "c") // a, done, is cleared to make room
	if l := w.list(inbox.ListArgs{All: true}); len(ids(l)) != 2 {
		t.Fatalf("held: %v", ids(l))
	}
	_, err := w.send("c1", "web", "d")
	if rf, ok := err.(*inbox.Refusal); !ok || rf.Reason != inbox.ReasonCapacity {
		t.Fatalf("refusal: %v", err)
	}
	if ev := w.h.EventsOf("inbox_full"); len(ev) != 1 || ev[0].State != "open" {
		t.Fatalf("inbox_full: %+v", ev)
	}
	if _, err := w.m.WriteReply(inbox.Draft{Source: w.source("c1"), To: "web", Body: "reply", ReplyTo: b}); err != nil {
		t.Fatalf("a reply refused: %v", err)
	}
	if _, err := w.send("nestbox", "", "a run result"); err != nil {
		t.Fatalf("nestbox refused: %v", err)
	}
	for _, id := range []string{b, c} {
		if w.state(id) != "unread" {
			t.Fatalf("%s was not kept", id)
		}
	}
	// Handled messages no longer count against the capacity: the event closes
	// with no sweep.
	for _, id := range ids(w.list(inbox.ListArgs{})) {
		if strings.HasPrefix(id, "msg-") {
			w.h.Call(coretestTerminal(), false, inbox.OpMark, inbox.MarkArgs{ID: id, State: "done"})
		}
	}
	w.h.Settle()
	if ev := w.h.EventsOf("inbox_full"); ev[0].State == "open" {
		t.Fatal("inbox_full did not close")
	}
}

func TestInboxFullStaysClosedWhileEndedMessagesFillTheCountAndAnotherWriteIsAccepted(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "[inbox]\ncapacity = 2\n"})
	w.open("c1", "notes", "1")
	a := w.mustSend("c1", "web", "a")
	b := w.mustSend("c1", "web", "b")
	if _, err := w.send("c1", "web", "refused"); err == nil {
		t.Fatal("not refused")
	}
	w.h.Call(coretestTerminal(), false, inbox.OpMark, inbox.MarkArgs{ID: a, State: "done"})
	w.h.Call(coretestTerminal(), false, inbox.OpMark, inbox.MarkArgs{ID: b, State: "skipped"})
	w.h.Settle()
	w.mustSend("c1", "web", "accepted after clearing")
	w.h.Settle()
	if ev := w.h.EventsOf("inbox_full"); len(ev) != 1 || ev[0].State == "open" {
		t.Fatalf("inbox_full: %+v", ev)
	}
}

// The source types kept for messages from outside this host are refused as
// reserved, not as an unknown writer.
func TestTheReservedSourceTypesAreRefusedAsReserved(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	for _, typ := range []string{"external", "remote"} {
		_, err := w.m.Write(inbox.Draft{Source: inbox.Source{Type: typ, ID: "x"}, To: "web", Body: "x"})
		rf, ok := err.(*inbox.Refusal)
		if !ok || rf.Reason != inbox.ReasonSource || !strings.Contains(rf.Message, "reserved") {
			t.Errorf("%s: %v", typ, err)
		}
	}
}
