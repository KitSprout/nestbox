package inbox_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/inbox"
)

func TestOneSessionClaimsAndAClaimerArchivedUnfinishedReturnsTheMessageToUnread(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("b", "notes", "2")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "job")
	text, e := w.tool("notes", "a", inbox.OpClaim, inbox.IDArgs{ID: id})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, text, "job")
	if _, e := w.tool("notes", "b", inbox.OpClaim, inbox.IDArgs{ID: id}); e == nil || !strings.Contains(e.Message, "claimed by box/notes/1") {
		t.Fatalf("a second claimer: %v", e)
	}
	w.h.Advance(25 * time.Hour)
	if w.host("long_claimed_messages") != 1 {
		t.Fatalf("long claimed: %v", w.host("long_claimed_messages"))
	}
	w.end("a")
	row := w.read(id)
	if row.State != "unread" || row.ClaimedBy != "" {
		t.Fatalf("after the claimer ended: %+v", row)
	}
	if w.host("long_claimed_messages") != 0 {
		t.Fatal("still counted")
	}
}

func TestAClaimerThatEndedWhileTheWardenWasDownReturnsItsClaimAtTheStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "job")
	w.tool("notes", "a", inbox.OpClaim, inbox.IDArgs{ID: id})
	w.sessions[0].Active = false
	w.h.Restart()
	if w.state(id) != "unread" {
		t.Fatal("the claim was kept")
	}
}

func TestAMessagePastItsValidityExpiresAndIsNotDelivered(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: subscribeMessages})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "soon stale", func(d *inbox.Draft) { d.ExpiresAt = w.h.Clock.Now().Add(time.Hour) })
	w.h.Advance(time.Hour)
	if w.state(id) != "expired" {
		t.Fatalf("state %s", w.state(id))
	}
	if w.turn("notes", "a") != "" {
		t.Fatal("an expired message was delivered")
	}
}

func TestAMessageUnreadPastTheWarnTimeIsCountedByTargetWithoutSenderOrContentAndLeavesWhenHandled(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "private words")
	w.h.Advance(23 * time.Hour)
	if n := w.host("unread_messages").(map[string]any)["count"]; n != 0 {
		t.Fatalf("counted early: %v", n)
	}
	w.h.Advance(2 * time.Hour)
	u := w.host("unread_messages").(map[string]any)
	if u["count"] != 1 || asJSON(u["per_target"]) != `{"box/notes":1}` {
		t.Fatalf("unread: %v", u)
	}
	if s := asJSON(u); strings.Contains(s, "private") || strings.Contains(s, "web") {
		t.Fatalf("the count shows more than the target: %s", s)
	}
	if w.state(id) != "unread" || len(w.h.EventsOf("inbox_full")) != 0 {
		t.Fatal("the message changed or an event opened")
	}
	w.h.Call(coretest.Terminal(), false, inbox.OpMark, inbox.MarkArgs{ID: id, State: "skipped"})
	if w.host("unread_messages").(map[string]any)["count"] != 0 {
		t.Fatal("a skipped message is still counted")
	}
}

func TestTheSweepDeletesEndedMessagesPastTheRetentionAndKeepsUnhandledOnesOfAnyAge(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("s", "web", "1")
	old := w.mustSend("s", "notes", "old")
	done := w.mustSend("s", "notes", "done")
	w.h.Call(coretest.Terminal(), false, inbox.OpMark, inbox.MarkArgs{ID: done, State: "done"})
	w.c.Notify(core.NotifySweep, sweepAt(w, 719*time.Hour))
	w.h.Settle()
	if got := ids(w.list(inbox.ListArgs{All: true})); len(got) != 2 {
		t.Fatalf("swept early: %v", got)
	}
	w.c.Notify(core.NotifySweep, sweepAt(w, 721*time.Hour))
	w.h.Settle()
	if got := ids(w.list(inbox.ListArgs{All: true})); len(got) != 1 || got[0] != old {
		t.Fatalf("after the sweep: %v", got)
	}
}

func TestAnUntargetedMessageFollowsTheFirstMatchingRuleThenTheDefaultHandlerThenTheEntry(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{rules: "[default_handler]\nuntargeted = \"web\"\n[[dispatch]]\nfrom = \"notes\"\nlabel = \"docs\"\nto = \"notes\"\n"})
	w.open("n", "notes", "1")
	w.open("s", "web", "1")
	byRule := w.mustSend("n", "", "a", func(d *inbox.Draft) { d.Labels = []string{"docs"} })
	byDefault := w.mustSend("n", "", "b")
	if to := w.read(byRule).To; to != "notes (untargeted)" {
		t.Fatalf("by rule: %s", to)
	}
	if r := w.read(byDefault); r.To != "web (untargeted)" || r.Target.Type != "none" {
		t.Fatalf("by default: %+v", r)
	}
	w.settings(w.h.Layout.RulesSettings, "")
	if to := w.read(w.mustSend("n", "", "c")).To; to != "entry (untargeted)" {
		t.Fatalf("with no handler: %s", to)
	}
}

func TestARemovedFolderMarksItsMessagesSkipsItsRulesAndOpensRulesDisabled(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{rules: "[default_handler]\nuntargeted = \"web\"\n"})
	w.open("s", "notes", "1")
	id := w.mustSend("s", "web", "for web")
	lines := w.c.Impact("web", core.ImpactRemove)
	if len(lines) != 2 || !strings.Contains(lines[0], "1 unhandled inbox message for it stays in") || !strings.Contains(lines[1], "default handler") {
		t.Fatalf("impact: %q", lines)
	}
	if d := w.c.Impact("web", core.ImpactDisable); len(d) != 1 || !strings.Contains(d[0], "message for it waits in") {
		t.Fatalf("disable impact: %q", d)
	}
	w.settings(w.h.Layout.FolderSettings, "[[folder]]\nshort = \"notes\"\npath = \"/n\"\n")
	w.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "web", Path: "/w"})
	w.h.Settle()
	if r := w.read(id); !r.TargetRemoved || r.State != "unread" {
		t.Fatalf("the message: %+v", r)
	}
	if ev := w.h.EventsOf("rules_disabled"); len(ev) != 1 || ev[0].State != "open" {
		t.Fatalf("rules_disabled: %+v", ev)
	}
	// Its default handler is skipped: an untargeted message falls to the entry.
	if to := w.read(w.mustSend("s", "", "x")).To; to != "entry (untargeted)" {
		t.Fatalf("to %s", to)
	}
}

func TestAHandOverIsRecordedRestartsTheUnreadTimeAndPassesTheScope(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: "[[folder]]\nshort = \"notes\"\npath = \"/n\"\n[folder.messaging]\nscope = \"folder\"\n" +
		"[[folder]]\nshort = \"web\"\npath = \"/w\"\n"})
	w.open("e", "entry", "1")
	w.open("n", "notes", "1")
	id := w.mustSend("e", "", "untargeted")
	w.h.Advance(25 * time.Hour)
	text, e := w.tool("entry", "e", inbox.OpReassign, inbox.ReassignArgs{ID: id, To: "notes"})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, text, "delivery: waits")
	r := w.read(id)
	if r.To != "box/notes" || r.State != "unread" || !strings.Contains(asJSON(r.Steps), "reassigned") {
		t.Fatalf("after the hand-over: %+v", r)
	}
	if w.host("unread_messages").(map[string]any)["count"] != 0 {
		t.Fatal("the hand-over did not restart the unread time")
	}
	if _, e := w.tool("notes", "n", inbox.OpReassign, inbox.ReassignArgs{ID: id, To: "web"}); e == nil || e.Code != "message_scope" {
		t.Fatalf("out of scope: %+v", e)
	}
}

func TestAnExpiredMessageCannotBeHandedOver(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "soon stale", func(d *inbox.Draft) { d.ExpiresAt = w.h.Clock.Now().Add(time.Hour) })
	w.h.Advance(time.Hour)
	_, e := w.tool("notes", "a", inbox.OpReassign, inbox.ReassignArgs{ID: id, To: "web"})
	if e == nil || !strings.Contains(e.Message, "expired") {
		t.Fatalf("hand-over of an expired message: %+v", e)
	}
	if w.state(id) != "expired" {
		t.Fatalf("state %s", w.state(id))
	}
}

func TestADeletionWaitsForConfirmation(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "x")
	r := w.h.Call(coretest.Terminal(), true, inbox.KindDelete, inbox.IDArgs{ID: id})
	var p change.Proposed
	w.h.Decode(r, &p)
	if !p.NeedsConfirm || p.What != "delete "+id ||
		!strings.HasPrefix(p.Statement, "Delete "+id+" (unread, ") || !strings.HasSuffix(p.Statement, `: "x") now?`) || strings.Count(p.Statement, "\n") != 0 {
		t.Fatalf("proposal: %+v", p)
	}
	// A session that asks is told which message it is, and nothing of its content.
	var asked change.Proposed
	w.h.Decode(w.h.Tool("entry", "e", coredecl.ToolPropose, change.ProposeArgs{Kind: inbox.KindDelete, Content: json.RawMessage(`{"id":"` + id + `"}`)}), &asked)
	if first, _, _ := strings.Cut(asked.Statement, "\n"); !regexp.MustCompile(`^Delete ` + id + ` \(unread, \S+ to \S+\) now\.$`).MatchString(first) {
		t.Errorf("a session is asked %q", asked.Statement)
	}
	w.h.Decode(w.h.Call(coretest.Terminal(), true, inbox.KindDelete, inbox.IDArgs{ID: id}), &p)
	if w.state(id) != "unread" {
		t.Fatal("deleted before confirmation")
	}
	if ok := w.h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID}); !ok.OK {
		t.Fatal(ok.Error)
	}
	w.h.Settle()
	if r := w.h.Call(coretest.Terminal(), false, inbox.OpRead, inbox.IDArgs{ID: id}); r.OK {
		t.Fatal("not deleted")
	}
	var st change.StateReply
	w.h.Decode(w.h.Call(coretest.Terminal(), false, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
	if strings.Contains(st.Statement, `"x"`) || !strings.HasPrefix(st.Statement, "Delete "+id+" (") {
		t.Errorf("the record keeps the words of what is gone: %q", st.Statement)
	}
	if st.Outcome != id+" is deleted." {
		t.Errorf("the result line: %q", st.Outcome)
	}
}

func TestOpenActionEventsAreListedWithTheHostAsTarget(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.c.Emit(codeAction, events.Occurrence{What: "Disk is low."})
	w.h.Settle()
	l := w.list(inbox.ListArgs{})
	found := false
	for _, r := range l.Messages {
		if r.Kind == "event" && strings.Contains(r.Body, "Disk is low.") && r.Target.Type == "host" && r.To == "box" {
			found = true
		}
	}
	if !found {
		t.Fatalf("list: %s", asJSON(l))
	}
}

func TestTheTimeFiltersOfTheInboxHoldForEventsToo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.c.Emit(codeAction, events.Occurrence{What: "Disk is low."})
	w.h.Settle()
	w.h.Clock.Advance(2 * time.Hour)
	for _, a := range []inbox.ListArgs{{Until: "3h"}, {Since: "30m"}} {
		for _, r := range w.list(a).Messages {
			if r.Kind == "event" {
				t.Errorf("%+v lists an event that began two hours ago, outside it: %s", a, asJSON(r))
			}
		}
	}
	found := false
	for _, r := range w.list(inbox.ListArgs{Since: "3h"}).Messages {
		found = found || r.Kind == "event"
	}
	if !found {
		t.Error("an event inside the time range is not listed")
	}
}

func TestATerminalReadChangesNothingASessionsReadMarksItRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "x")
	if w.read(id).State != "unread" {
		t.Fatal("a terminal read changed the state")
	}
	w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: id})
	if r := w.read(id); r.State != "read" || r.ReadBy[0] != "a" {
		t.Fatalf("%+v", r)
	}
}

func TestASessionOutsideTheTargetThatReadsAMessageLeavesItUnreadForTheReceiver(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	w.open("r", "web", "2")
	id := w.mustSend("s", "web", "for web")
	w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: id})
	row := w.read(id)
	if row.State != "unread" || len(row.ReadBy) != 1 || row.ReadBy[0] != "a" {
		t.Fatalf("after an outsider's read: %+v", row)
	}
	w.tool("web", "r", inbox.OpRead, inbox.IDArgs{ID: id})
	row = w.read(id)
	if row.State != "read" || len(row.ReadBy) != 2 || row.ReadBy[1] != "r" {
		t.Fatalf("after the receiver's read: %+v", row)
	}
	// A read by the receiver of a message that was already read by another is still recorded.
	w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: id})
	if row = w.read(id); len(row.ReadBy) != 2 || row.State != "read" {
		t.Fatalf("a second outside read: %+v", row)
	}
}

func TestASessionListsItsFolderByDefaultAndOthersOnRequestAsText(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	forNotes := w.mustSend("s", "notes", "for notes")
	forWeb := w.mustSend("a", "web", "for web")
	text, e := w.tool("notes", "a", inbox.ToolList, inbox.ListArgs{})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, text, forNotes)
	lacks(t, text, forWeb)
	text, _ = w.tool("notes", "a", inbox.ToolList, inbox.ListArgs{Folder: "web"})
	contains(t, text, forWeb)
	text, _ = w.tool("notes", "a", inbox.ToolList, inbox.ListArgs{Folder: "*"})
	contains(t, text, forWeb)
	contains(t, text, forNotes)
}

func TestTheListWithAllIsCutAndTheFiltersSelect(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("s", "web", "1")
	for i := 0; i < 3; i++ {
		w.mustSend("s", "notes", "x")
	}
	w.h.Advance(2 * time.Hour)
	late := w.mustSend("s", "notes", "late")
	if got := ids(w.list(inbox.ListArgs{Since: "1h"})); len(got) != 1 || got[0] != late {
		t.Fatalf("since: %v", got)
	}
	if got := ids(w.list(inbox.ListArgs{State: "read"})); len(got) != 0 {
		t.Fatalf("state: %v", got)
	}
	limit := 2
	text, _ := w.tool("notes", "a", inbox.ToolList, inbox.ListArgs{All: true, Limit: &limit, Folder: "*"})
	contains(t, text, "more (limit takes up to 500)")
	for _, bad := range []int{0, -1} {
		if _, e := w.tool("notes", "a", inbox.ToolList, inbox.ListArgs{All: true, Limit: &bad}); e == nil {
			t.Fatalf("a tool's limit of %d was accepted", bad)
		}
	}
	zero := 0
	if r := w.h.Call(coretest.Terminal(), false, inbox.OpList, inbox.ListArgs{All: true, Limit: &zero}); !r.OK {
		t.Fatal("the command's limit 0 was refused")
	}
	if r := w.h.Call(coretest.Terminal(), false, inbox.OpList, inbox.ListArgs{State: "bogus"}); r.OK {
		t.Fatal("a bad state was accepted")
	}
}

func TestARuleNamingAFolderThatWasNeverAddedIsSkippedAndOpensRulesDisabled(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{rules: "[default_handler]\nuntargeted = \"ghost\"\n"})
	w.open("s", "notes", "1")
	ev := w.h.EventsOf("rules_disabled")
	if len(ev) != 1 || ev[0].State != "open" || !strings.Contains(ev[0].What, "ghost") {
		t.Fatalf("rules_disabled: %+v", ev)
	}
	if to := w.read(w.mustSend("s", "", "x")).To; to != "entry (untargeted)" {
		t.Fatalf("to %s", to)
	}
	// A dispatch rule written later is checked when the rules change; an
	// unchanged rule is not announced again after it was acknowledged.
	w.settings(w.h.Layout.RulesSettings, "[default_handler]\nuntargeted = \"ghost\"\n[[dispatch]]\nlabel = \"docs\"\nto = \"nowhere\"\n")
	if ev := w.h.EventsOf("rules_disabled"); len(ev) != 2 {
		t.Fatalf("after the change: %+v", ev)
	}
	if err := w.c.Events().Ack(context.Background(), w.h.EventsOf("rules_disabled")[0].ID, "terminal"); err != nil {
		t.Fatal(err)
	}
	w.settings(w.h.Layout.RulesSettings, "[default_handler]\nuntargeted = \"ghost\"\n[[dispatch]]\nlabel = \"docs\"\nto = \"nowhere\"\n")
	for _, e := range w.h.EventsOf("rules_disabled") {
		if e.ID == w.h.EventsOf("rules_disabled")[0].ID && e.State == "open" {
			t.Fatalf("an acknowledged event opened again: %+v", e)
		}
	}
	// Listed folders and the entry raise nothing.
	w.settings(w.h.Layout.RulesSettings, "[default_handler]\nuntargeted = \"web\"\n[[dispatch]]\nlabel = \"docs\"\nto = \"entry\"\n")
	if n := len(w.h.EventsOf("rules_disabled")); n != 2 {
		t.Fatalf("%d events", n)
	}
}

// A rule acknowledged while broken, then whole again, then broken again, is
// announced again; an event not yet acknowledged stays open while the rule is
// whole, since only an acknowledgement closes it.
func TestARuleBrokenAgainAfterItsAcknowledgedEventAndAFixIsAnnouncedAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{rules: "[default_handler]\nuntargeted = \"ghost\"\n"})
	w.open("s", "notes", "1")
	ev := w.h.EventsOf("rules_disabled")
	if len(ev) != 1 {
		t.Fatalf("rules_disabled: %+v", ev)
	}
	if err := w.c.Events().Ack(context.Background(), ev[0].ID, "terminal"); err != nil {
		t.Fatal(err)
	}
	w.settings(w.h.Layout.RulesSettings, "[default_handler]\nuntargeted = \"web\"\n")
	w.settings(w.h.Layout.RulesSettings, "[default_handler]\nuntargeted = \"ghost\"\n")
	open := 0
	for _, e := range w.h.EventsOf("rules_disabled") {
		if e.State == "open" {
			open++
		}
	}
	if open != 1 {
		t.Fatalf("broken again after a fix: %d open, %+v", open, w.h.EventsOf("rules_disabled"))
	}
	// Not acknowledged: fixing the rule leaves it open.
	w.settings(w.h.Layout.RulesSettings, "[default_handler]\nuntargeted = \"web\"\n")
	if evs := w.h.EventsOf("rules_disabled"); evs[len(evs)-1].State != "open" {
		t.Fatalf("closed without an acknowledgement: %+v", evs)
	}
}

// --all lists the ended action events as it lists the ended messages; the
// default list only the open ones.
func TestInboxAllListsAnAcknowledgedEventTooAndTheDefaultListDoesNot(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{rules: "[default_handler]\nuntargeted = \"ghost\"\n"})
	w.open("s", "notes", "1")
	ev := w.h.EventsOf("rules_disabled")
	if len(ev) != 1 {
		t.Fatalf("rules_disabled: %+v", ev)
	}
	if err := w.c.Events().Ack(context.Background(), ev[0].ID, "terminal"); err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprintf("evt-%d", ev[0].ID)
	has := func(l inbox.ListReply) bool {
		for _, r := range l.Messages {
			if r.ID == id {
				return true
			}
		}
		return false
	}
	if has(w.list(inbox.ListArgs{})) {
		t.Error("the default list shows an acknowledged event")
	}
	if !has(w.list(inbox.ListArgs{All: true})) {
		t.Error("--all leaves out an acknowledged event")
	}
}

func TestTheSessionsThatReadOrClaimedAMessageAreNamedByAddressBesideTheirIds(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	id := w.mustSend("s", "notes", "job")
	w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: id})
	w.tool("notes", "a", inbox.OpClaim, inbox.IDArgs{ID: id})
	row := w.read(id)
	if row.ReadBy[0] != "a" || row.ClaimedBy != "a" || row.SessionAddresses["a"] != "box/notes/1" {
		t.Fatalf("%+v", row)
	}
	list := w.list(inbox.ListArgs{})
	if n := len(list.Messages); n == 0 || list.Messages[n-1].SessionAddresses["a"] != "box/notes/1" {
		t.Fatalf("list: %+v", list.Messages)
	}
	text, _ := w.tool("notes", "a", inbox.OpRead, inbox.IDArgs{ID: id})
	contains(t, text, "Claimed by:  box/notes/1")
	text, _ = w.tool("notes", "a", inbox.ToolList, inbox.ListArgs{})
	contains(t, text, "  box/notes/1  job")
}
