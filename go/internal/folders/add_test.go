package folders_test

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/folders"
)

func TestAddingAFolderNeedsOneConfirmationAndDoesNothingBefore(t *testing.T) {
	w := newWorld(t)
	web := w.dir("web")
	p, r := w.propose(folders.OpAdd, folders.AddArgs{Path: web})
	if !r.OK || !p.NeedsConfirm || !p.Ask {
		t.Fatalf("proposal %+v", r)
	}
	if w.foldersToml() != "" || w.readGlobal() != "" {
		t.Fatal("something was written before the confirmation")
	}
	if _, ok := w.keeperSpec("web"); ok {
		t.Fatal("the keeper was told of the folder before the confirmation")
	}
	for _, want := range []string{"Target: folder web", "add " + web, "Trusts " + web + " and everything under it"} {
		if !strings.Contains(p.Description, want) {
			t.Errorf("the confirmation lacks %q:\n%s", want, p.Description)
		}
	}
	w.confirm(p)
	if !strings.Contains(w.foldersToml(), `short = "web"`) || !strings.Contains(w.foldersToml(), `path = "`+web+`"`) {
		t.Fatalf("folders.toml: %q", w.foldersToml())
	}
	if !trustedIn(w.readGlobal(), web) {
		t.Fatalf("the trust was not written: %s", w.readGlobal())
	}
	spec, ok := w.keeperSpec("web")
	if !ok || spec.Cwd != web {
		t.Fatalf("keeper spec %+v", spec)
	}
	if got := w.state(p.ID); got != "applied" {
		t.Fatalf("the change is %s", got)
	}
	if w.stateOf("web") != "online" || w.contributed("web", "adding") != nil {
		t.Fatalf("state %s, adding %v", w.stateOf("web"), w.contributed("web", "adding"))
	}
}

func TestTheEntryAddsAFolderWithItsChangeToolsAndTheDescription(t *testing.T) {
	w := newWorld(t)
	web := w.dir("web")
	content := jsonOf(t, folders.AddContent{Path: web})
	r := w.h.Tool("entry", "c1", coredecl.ToolPropose, change.ProposeArgs{Kind: folders.KindAdd, Content: content})
	var p change.Proposed
	w.h.Decode(r, &p)
	if !p.NeedsConfirm || p.Ask {
		t.Fatalf("proposal %+v", p)
	}
	if got := w.h.Tool("web", "c2", coredecl.ToolPropose, change.ProposeArgs{Kind: folders.KindAdd, Content: content}); got.OK {
		t.Fatal("a folder's session proposed an add")
	}
	r = w.h.Tool("entry", "c1", coredecl.ToolConfirm, change.ConfirmArgs{ID: p.ID, Description: p.Description})
	if !r.OK {
		t.Fatalf("confirm: %+v", r.Error)
	}
	if w.state(p.ID) != "applied" {
		t.Fatalf("state %s", w.state(p.ID))
	}
	if _, ok := w.keeperSpec("web"); !ok {
		t.Fatal("no spec for the new folder")
	}
}

func TestAnInterruptedAddWaitsHeldAndCompletesWhenAskedAgainOrAfterARestart(t *testing.T) {
	w := newWorld(t)
	web := w.dir("web")
	p, _ := w.propose(folders.OpAdd, folders.AddArgs{Path: web})
	w.writeGlobal("not json") // the trust cannot be written
	w.confirm(p)
	if w.state(p.ID) != "applying" || !strings.Contains(w.foldersToml(), `short = "web"`) {
		t.Fatalf("state %s, list %s", w.state(p.ID), w.foldersToml())
	}
	// The service does not start before the folder's trust is in place.
	if w.running("web") {
		t.Fatal("the service runs before the folder's trust was written")
	}
	if _, _, holds := w.h.Keeper.State(); len(holds) != 1 || holds[0].Reason != "adding" {
		t.Fatalf("holds %v", holds)
	}
	if w.contributed("web", "adding") == nil {
		t.Fatal("status does not show the add")
	}
	// Asked again, it resumes at the step not done, with no new confirmation
	// and no step repeated.
	w.writeGlobal(`{"numStartups": 3}`)
	again, r := w.propose(folders.OpAdd, folders.AddArgs{Path: web})
	if !r.OK || again.NeedsConfirm {
		t.Fatalf("asking again: %+v %+v", r, again)
	}
	w.h.Advance(2 * time.Minute)
	if w.state(p.ID) != "applied" || w.state(again.ID) != "applied" {
		t.Fatalf("states %s, %s", w.state(p.ID), w.state(again.ID))
	}
	if n := strings.Count(w.foldersToml(), "\n[[folder]]\n"); n != 1 {
		t.Fatalf("%d entries in the list:\n%s", n, w.foldersToml())
	}
	if !strings.Contains(w.readGlobal(), `"numStartups": 3`) || !trustedIn(w.readGlobal(), web) {
		t.Fatalf("global file: %s", w.readGlobal())
	}
	if w.stateOf("web") != "online" || w.contributed("web", "adding") != nil {
		t.Fatalf("state %s, adding %v", w.stateOf("web"), w.contributed("web", "adding"))
	}
	// A warden restarted in the middle of an add finishes it as well.
	api := w.dir("api")
	q, _ := w.propose(folders.OpAdd, folders.AddArgs{Path: api})
	w.writeGlobal("not json")
	w.confirm(q)
	w.writeGlobal("{}")
	w.h.Restart()
	if w.state(q.ID) != "applied" || !trustedIn(w.readGlobal(), api) || !w.running("api") {
		t.Fatalf("after the restart: %s, running %v", w.state(q.ID), w.running("api"))
	}
	if n := strings.Count(w.foldersToml(), "\n[[folder]]\n"); n != 2 {
		t.Fatalf("%d entries", n)
	}
}

var _ = coretest.Start
