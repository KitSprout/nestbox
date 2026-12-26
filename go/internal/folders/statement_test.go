package folders_test

import (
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
	p, r := w.propose(folders.OpAdd, folders.AddArgs{Path: web})
	if !r.OK {
		t.Fatal(r.Error)
	}
	want := "Add " + web + " as web and start its service.\nThis trusts the folder and everything under it, except git repositories nested in it. " +
		"Sessions there can read, edit and run files; its hooks, MCP servers, permission rules and helper commands apply without asking."
	if p.Statement != want {
		t.Errorf("add:\n%s\nwant\n%s", p.Statement, want)
	}
	w.confirm(p)
	if got := w.outcome(p.ID); got.State != "applied" || got.Outcome != "web is online in the Claude app: Code, Devices, this computer, web." {
		t.Errorf("add outcome %+v", got)
	}

	// The app shows a folder by its own name, not by the one chosen here.
	p, _ = w.propose(folders.OpAdd, folders.AddArgs{Path: w.dir("site"), Short: "shop"})
	w.confirm(p)
	if got := w.outcome(p.ID).Outcome; got != "shop is online in the Claude app: Code, Devices, this computer, site." {
		t.Errorf("add outcome under another name %q", got)
	}

	p, _ = w.propose(folders.OpDisable, folders.DisableArgs{Short: "web", Now: true})
	if p.Statement != "Disable web now, even in the middle of a turn?" {
		t.Errorf("disable: %q", p.Statement)
	}
	w.confirm(p)
	if got := w.outcome(p.ID).Outcome; got != "web is disabled." && got != "web is disabled; its service is stopping." {
		t.Errorf("disable outcome %q", got)
	}

	p, _ = w.propose(folders.OpEnable, folders.ShortArgs{Short: "web"})
	if p.Statement != "Enable web and start its service now?" {
		t.Errorf("enable: %q", p.Statement)
	}
	w.confirm(p)
	if got := w.outcome(p.ID).Outcome; got != "web is online." &&
		got != "web is enabled, but its service is not online yet; run 'nestbox status' to check." {
		t.Errorf("enable outcome %q", got)
	}

	at := w.h.Clock.Now().Add(72 * time.Hour).Format("2006-01-02 15:04")
	p, _ = w.propose(folders.OpExpire, folders.ExpireArgs{Short: "web", At: "72h", Action: "disable"})
	if p.Statement != "Disable web when idle at "+at+"?" {
		t.Errorf("expire: %q", p.Statement)
	}
	w.confirm(p)
	if got := w.outcome(p.ID).Outcome; got != "web will be disabled at "+at+"." {
		t.Errorf("expire outcome %q", got)
	}
	p, _ = w.propose(folders.OpExpire, folders.ExpireArgs{Short: "web", Cancel: true})
	if p.Statement != "Cancel the expiry of web (disable at "+at+")?" {
		t.Errorf("expire cancel: %q", p.Statement)
	}
	w.confirm(p)
	if got := w.outcome(p.ID).Outcome; got != "web has no expiry." {
		t.Errorf("expire cancel outcome %q", got)
	}

	p, _ = w.propose(folders.OpRemove, folders.ShortArgs{Short: "web"})
	if p.Statement != "Remove web from the list when it is idle. Nothing on disk is deleted; its trust is taken back." {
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
	w.do(folders.OpDisable, folders.DisableArgs{Short: "web", Now: true})
	w.noOnline = true
	p, _ := w.propose(folders.OpEnable, folders.ShortArgs{Short: "web"})
	w.confirm(p)
	if got := w.outcome(p.ID); got.State != "applying" || got.Outcome != "web is enabled, but its service is not online yet; run 'nestbox status' to check." {
		t.Fatalf("the enable ended before the service came online, or says nothing while it waits: %+v", got)
	}
	w.advance(3 * time.Minute)
	if got := w.outcome(p.ID); got.State != "applied" || got.Outcome != "web is enabled, but its service is not online yet; run 'nestbox status' to check." {
		t.Errorf("after the wait: %+v", got)
	}

	w.do(folders.OpDisable, folders.DisableArgs{Short: "web", Now: true})
	w.noOnline = false
	p, _ = w.propose(folders.OpEnable, folders.ShortArgs{Short: "web"})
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
	p, _ := w.propose(folders.OpAdd, folders.AddArgs{Path: w.dir("journal")})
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
	p, _ := w.propose(folders.OpRemove, folders.ShortArgs{Short: "journal"})
	w.confirm(p)
	if got := w.outcome(p.ID); got.State != "applying" || got.Outcome != "journal will be removed when it is idle." {
		t.Errorf("%+v", got)
	}
	w.setBusy("journal", false)
	if got := w.outcome(p.ID); got.State != "applied" || got.Outcome != "journal is removed." {
		t.Errorf("once idle: %+v", got)
	}
}
