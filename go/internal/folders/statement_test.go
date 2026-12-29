package folders_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/folders"
)

// outcome is the applied change's state as the terminal reads it after the
// confirmation.
func (w *world) outcome(id string) change.StateReply {
	var s change.StateReply
	w.h.Decode(w.h.Call(coretest.Terminal(), false, coredecl.OpStatus, change.IDArgs{ID: id}), &s)
	return s
}

// Each folder change states itself to a terminal in one sentence with how
// far an add's trust reaches before the question, and once applied says
// what is true now of the folder.
func TestEachFolderChangeIsStatedShortAndSaysWhatIsTrueOnceApplied(t *testing.T) {
	w := newWorld(t)
	web := w.dir("web")
	p, r := w.propose(folders.KindAdd, folders.AddContent{Path: web})
	if !r.OK {
		t.Fatal(r.Error)
	}
	want := "Add " + web + " as web, start its service and trust everything under it.\n\nTrust: the folder and everything under it, except git repositories nested in it. " +
		"Sessions there can read, edit and run files; its hooks, MCP servers, permission rules and helper commands apply without asking"
	if p.Statement != want {
		t.Errorf("add:\n%s\nwant\n%s", p.Statement, want)
	}
	w.confirm(p)
	if got := w.outcome(p.ID); got.State != "applied" || got.Outcome != "web is online in the Claude app: Code, Devices, this computer, web." {
		t.Errorf("add outcome %+v", got)
	}

	// The app shows a folder by its own name, not by the one chosen here.
	p, _ = w.propose(folders.KindAdd, folders.AddContent{Path: w.dir("site"), Folder: "shop"})
	w.confirm(p)
	if got := w.outcome(p.ID).Outcome; got != "shop is online in the Claude app: Code, Devices, this computer, site." {
		t.Errorf("add outcome under another name %q", got)
	}

	p, _ = w.propose(folders.KindState, folders.StateContent{Folder: "web", State: "disabled", Now: true})
	if p.Statement != "Disable web now, even in the middle of a turn?" {
		t.Errorf("disable: %q", p.Statement)
	}
	w.confirm(p)
	if got := w.outcome(p.ID).Outcome; got != "web is disabled." && got != "web is disabled; its service is stopping." {
		t.Errorf("disable outcome %q", got)
	}

	p, _ = w.propose(folders.KindState, folders.StateContent{Folder: "web", State: "enabled"})
	if p.Statement != "Enable web and start its service now?" {
		t.Errorf("enable: %q", p.Statement)
	}
	w.confirm(p)
	if got := w.outcome(p.ID).Outcome; got != "web is online." &&
		got != "web is enabled, but its service is not online yet; run 'nestbox status' to check." {
		t.Errorf("enable outcome %q", got)
	}

	at := w.h.Clock.Now().Add(72 * time.Hour).Format("2006-01-02 15:04")
	p, _ = w.propose(folders.KindExpiry, folders.ExpireContent{Folder: "web", At: "72h", Action: "disable"})
	if p.Statement != "Disable web when idle at "+at+"?" {
		t.Errorf("expire: %q", p.Statement)
	}
	w.confirm(p)
	if got := w.outcome(p.ID).Outcome; got != "web will be disabled at "+at+"." {
		t.Errorf("expire outcome %q", got)
	}
	p, _ = w.propose(folders.KindExpiry, folders.ExpireContent{Folder: "web", Cancel: true})
	if p.Statement != "Cancel the expiry of web (disable at "+at+")?" {
		t.Errorf("expire cancel: %q", p.Statement)
	}
	w.confirm(p)
	if got := w.outcome(p.ID).Outcome; got != "web has no expiry." {
		t.Errorf("expire cancel outcome %q", got)
	}

	p, _ = w.propose(folders.KindRemove, folders.RemoveContent{Folder: "web"})
	if p.Statement != "Remove web from the list when it is idle; nothing on disk is deleted.\n\nTrust: taken back" {
		t.Errorf("remove:\n%s", p.Statement)
	}
	w.confirm(p)
	w.h.Settle()
	if got := w.outcome(p.ID); got.State == "applied" && got.Outcome != "web is removed." {
		t.Errorf("remove outcome %+v", got)
	}
}

// An enable, like an add, ends once the folder's service is online, or after
// folders.add_wait with the folder enabled and its service not online yet.
func TestAnEnableWaitsForTheServiceToComeOnlineUpToTheAddWait(t *testing.T) {
	w := newWorld(t)
	w.add(w.dir("web"), "web")
	w.do(folders.KindState, folders.StateContent{Folder: "web", State: "disabled", Now: true})
	w.noOnline = true
	p, _ := w.propose(folders.KindState, folders.StateContent{Folder: "web", State: "enabled"})
	w.confirm(p)
	if got := w.outcome(p.ID); got.State != "applying" || got.Outcome != "web is enabled, but its service is not online yet; run 'nestbox status' to check." {
		t.Fatalf("the enable ended before the service came online, or says nothing while it waits: %+v", got)
	}
	w.advance(3 * time.Minute)
	if got := w.outcome(p.ID); got.State != "applied" || got.Outcome != "web is enabled, but its service is not online yet; run 'nestbox status' to check." {
		t.Errorf("after the wait: %+v", got)
	}

	w.do(folders.KindState, folders.StateContent{Folder: "web", State: "disabled", Now: true})
	w.noOnline = false
	p, _ = w.propose(folders.KindState, folders.StateContent{Folder: "web", State: "enabled"})
	w.confirm(p)
	if got := w.outcome(p.ID); got.State != "applied" || got.Outcome != "web is online." {
		t.Errorf("online at once: %+v", got)
	}
}

// An add whose service is not online within folders.add_wait ends saying the
// folder was added and where to look.
func TestAnAddNotOnlineInTimeSaysTheFolderWasAddedAndWhereToLook(t *testing.T) {
	w := newWorld(t)
	w.noOnline = true
	p, _ := w.propose(folders.KindAdd, folders.AddContent{Path: w.dir("journal")})
	w.confirm(p)
	w.advance(3 * time.Minute)
	if got := w.outcome(p.ID); got.State != "applied" || got.Outcome != "journal was added, but its service is not online yet; run 'nestbox status' to check." {
		t.Errorf("%+v", got)
	}
}

// A removal that waits for the folder to be idle says so while it waits.
func TestARemovalThatWaitsForIdleSaysTheFolderWillBeRemoved(t *testing.T) {
	w := newWorld(t)
	w.add(w.dir("journal"), "journal")
	w.setBusy("journal", true)
	p, _ := w.propose(folders.KindRemove, folders.RemoveContent{Folder: "journal"})
	w.confirm(p)
	if got := w.outcome(p.ID); got.State != "applying" || got.Outcome != "journal will be removed when it is idle." {
		t.Errorf("%+v", got)
	}
	w.setBusy("journal", false)
	if got := w.outcome(p.ID); got.State != "applied" || got.Outcome != "journal is removed." {
		t.Errorf("once idle: %+v", got)
	}
}

// A folder whose disabling waits for its turn to end keeps the changes of other
// folders waiting for nothing, though all are in one file; those of the same folder
// come after it.
func TestAChangeThatWaitsForItsFolderHoldsUpOnlyTheOnesOfThatFolder(t *testing.T) {
	w := newWorld(t)
	a, b := w.add(w.dir("a"), ""), w.add(w.dir("b"), "")
	w.setBusy(a, true)
	off := w.do(folders.KindState, folders.StateContent{Folder: a, State: "disabled"})
	same := w.do(folders.KindExpiry, folders.ExpireContent{Folder: a, At: "1h", Action: "remove"})
	other := w.do(folders.KindExpiry, folders.ExpireContent{Folder: b, At: "1h", Action: "remove"})
	added := w.do(folders.KindAdd, folders.AddContent{Path: w.dir("c")})
	if x, y, z, n := w.state(off.ID), w.state(same.ID), w.state(other.ID), w.state(added.ID); x != "applying" || y != "applying" || z != "applied" || n != "applied" {
		t.Fatalf("disabling %s, its expiry %s, another's %s, an add %s", x, y, z, n)
	}
	w.setBusy(a, false)
	if x, y := w.state(off.ID), w.state(same.ID); x != "applied" || y != "applied" {
		t.Errorf("disabling %s, its expiry %s", x, y)
	}
}

func TestANewerChangeOfAFolderReplacesTheOneThatWaitsAndSaysSo(t *testing.T) {
	w := newWorld(t)
	a, b := w.add(w.dir("a"), ""), w.add(w.dir("b"), "")
	other, _ := w.propose(folders.KindRemove, folders.RemoveContent{Folder: b})
	first, _ := w.propose(folders.KindExpiry, folders.ExpireContent{Folder: a, At: "1h", Action: "remove"})
	second, _ := w.propose(folders.KindState, folders.StateContent{Folder: a, State: "disabled"})
	if want := "Disable a (its service stops when it is idle).\n\nReplaces: " + first.ID + ", which also changes folder.expires of a"; second.Statement != want {
		t.Errorf("%q, want %q", second.Statement, want)
	}
	if x, y := w.state(first.ID), w.state(other.ID); x != "superseded" || y != "pending" {
		t.Errorf("%s, %s", x, y)
	}
}

// What does not go together is said in the words of who asked.
func TestAnExpiryWithHalfOfItMissingIsRefused(t *testing.T) {
	w := newWorld(t)
	a := w.add(w.dir("a"), "")
	for _, c := range []struct {
		kind              string
		content           any
		terminal, session string
	}{
		{folders.KindAdd, folders.AddContent{Path: w.dir("b"), Expires: &folders.ExpiryContent{At: "1h"}}, "--expires and --expire-action go together.", "The expiry the action is \"\""},
		{folders.KindExpiry, folders.ExpireContent{Folder: a, At: "1h"}, "Missing <time> <action> or --cancel.", "Give at and action, or cancel."},
		{folders.KindExpiry, folders.ExpireContent{Folder: a}, "Missing <time> <action> or --cancel.", "Give at and action, or cancel."},
		{folders.KindExpiry, folders.ExpireContent{Folder: a, At: "1h", Action: "remove", Cancel: true}, "Missing <time> <action> or --cancel.", "Give at and action, or cancel."},
	} {
		if _, r := w.propose(c.kind, c.content); r.OK || r.Error.Message != c.terminal {
			t.Errorf("%+v at a terminal: %+v", c.content, r.Error)
		}
		if r := w.h.Tool("entry", "c1", coredecl.ToolPropose, change.ProposeArgs{Kind: c.kind, Content: jsonOf(t, c.content)}); r.OK || !strings.Contains(r.Error.Message, c.session) {
			t.Errorf("%+v by a session: %+v", c.content, r.Error)
		}
	}
}

// A refusal to a script names the command that was run, though enable and disable
// make one kind of change.
func TestARefusedChangeIsRecordedWithTheCommandThatAskedForIt(t *testing.T) {
	w := newWorld(t)
	for _, state := range []string{"enabled", "disabled"} {
		w.h.Call(coretest.Terminal(), false, folders.KindState, folders.StateContent{Folder: "a", State: state})
	}
	var said []string
	for _, e := range w.h.EventsOf("change_refused") {
		said = append(said, e.Fields["subject"])
	}
	slices.Sort(said)
	if !slices.Equal(said, []string{"nestbox disable", "nestbox enable"}) {
		t.Errorf("%q", said)
	}
}

// Every change of the list is stored alike, whoever asks for it.
func TestAChangeOfTheListHasOneContentWhoeverAsksForIt(t *testing.T) {
	w := newWorld(t)
	a, b := w.add(w.dir("a"), ""), w.dir("b")
	for _, c := range []struct{ kind, session, command, stored string }{
		{folders.KindAdd, `{"expires":{"action":"remove","at":"2h"},"path":"` + b + `"}`, `{"yes":true,"path":"` + b + `","expires":{"at":"2h","action":"remove"}}`,
			`{"path":"` + b + `","expires":{"at":"2h","action":"remove"}}`},
		{folders.KindState, `{"state":"disabled","now":true,"folder":"` + a + `"}`, `{"now":true,"state":"disabled","folder":"` + a + `"}`, `{"folder":"a","state":"disabled","now":true}`},
		{folders.KindRemove, `{"now":false,"folder":"` + a + `"}`, `{"folder":"` + a + `"}`, `{"folder":"a"}`},
		{folders.KindExpiry, `{"action":"remove","at":"2h","folder":"` + a + `"}`, `{"at":"2h","folder":"` + a + `","action":"remove"}`, `{"folder":"a","at":"2h","action":"remove"}`},
	} {
		if r := w.h.Tool("entry", "c1", coredecl.ToolPropose, change.ProposeArgs{Kind: c.kind, Content: json.RawMessage(c.session)}); !r.OK {
			t.Fatalf("%s: %+v", c.kind, r.Error)
		}
		if p, r := w.propose(c.kind, json.RawMessage(c.command)); !r.OK || p.Yes != (c.kind == folders.KindAdd) {
			t.Fatalf("%s: %+v %+v", c.kind, p, r.Error)
		}
		recs, err := w.c.Changes().Records()
		if err != nil || recs[0].Content != c.stored || recs[1].Content != c.stored || !slices.Equal(recs[0].Targets, recs[1].Targets) {
			t.Errorf("%s: %v\n%s\n%s\nwant\n%s", c.kind, err, recs[0].Content, recs[1].Content, c.stored)
		}
	}
}

// So does an add that waits for its service to come online.
func TestAnAddThatWaitsForItsServiceHoldsUpNoOtherChange(t *testing.T) {
	w := newWorld(t)
	a := w.add(w.dir("a"), "")
	w.noOnline = true
	added := w.do(folders.KindAdd, folders.AddContent{Path: w.dir("b")})
	other := w.do(folders.KindExpiry, folders.ExpireContent{Folder: a, At: "1h", Action: "remove"})
	if x, y := w.state(added.ID), w.state(other.ID); x != "applying" || y != "applied" {
		t.Errorf("the add is %s, the other change %s", x, y)
	}
}
