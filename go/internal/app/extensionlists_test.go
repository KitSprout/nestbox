package app

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/manifest"
)

// How the lists of what comes into the sessions go with an extension: taken out with it, and
// written by its menu.

// An extension that is gone, whoever took it away, takes the items that name it out of the
// lists with it, in one change, and no other: not one for an extension that was never there,
// nor one of another extension in the same list.
func TestAnExtensionThatIsGoneTakesItsItemsOutOfTheLists(t *testing.T) {
	const later, other = `{ from = "extension:later", way = "next_turn" }`, `{ from = "extension:beta", session = "git/3", way = "automatic" }`
	p := place(t, `{ from = "extension:alpha", way = "automatic", session = "git/3" }, `+later, `{ from = ["extension:alpha", "docs"], way = "next_turn" }, `+other+`, `+lateItem, "-")
	p.carries(t, "alpha")
	p.carries(t, "beta")
	before := p.lists(t)
	core.Extensions(p.c).Changed("later")
	core.Extensions(p.c).Changed("alpha") // set, say
	p.Settle()
	if p.lists(t) != before {
		t.Fatalf("while it is there:\n%s", p.lists(t))
	}
	// A session of the entry asks for it, and the user confirms.
	r := p.Tool(core.EntryFolder, "cse_e1", coredecl.ToolPropose, change.ProposeArgs{Kind: extform.KindRemove, Content: json.RawMessage(`{"extension":"alpha"}`)})
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	p.Settle()
	if p.lists(t) != before {
		t.Fatalf("before the yes:\n%s", p.lists(t))
	}
	if r := p.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.records(t)[0].ID}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	p.Settle()
	want := "host [" + later + "]\ngit [{ from = [\"docs\"], way = \"next_turn\" }, " + other + ", " + lateItem + "]\ndocs -"
	if p.lists(t) != want || p.states(t) != "applied applied" {
		t.Errorf("%s\n%s\nwant\n%s", p.states(t), p.lists(t), want)
	}
}

// settling has the warden do what a call began before the command goes on.
type settling struct{ h *coretest.Harness }

func (c settling) Call(req api.Request) (api.Response, error) {
	r, err := harnessTerminal{c.h}.Call(req)
	c.h.Settle()
	return r, err
}

// inPlace gives the extension a manifest that its commands read.
func (p *menuPlace) inPlace(t *testing.T, name string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	text := extdir.Head(name, "1.0.0", "bring in messages") + `, "messages": {"send": "what others write"}}`
	putFile(t, filepath.Join(dir, manifest.File), text)
	if err := coretest.ChangeExtension(p.Layout, name, func(r *extform.Row) { r.Source.Address, r.Manifest = dir, text }); err != nil {
		t.Fatal(err)
	}
	core.Extensions(p.c).Changed(name)
	p.Settle()
	p.atWork(t)
}

// atWork lets the commands see the folders, and what their calls begin be done.
func (p *menuPlace) atWork(t *testing.T) {
	t.Helper()
	p.env.Folders = func() []string { return []string{"entry", "git", "docs"} }
	clk, stop := clocktest.PumpedOf(1)
	t.Cleanup(stop)
	p.env.Clock, p.env.Client = clk, settling{p.Harness}
}

// The menu of an extension writes into the same lists. Where these are not the same it says
// so; saved untouched it changes none, and what is picked goes into all of them.
func TestTheMenuOfAnExtensionWritesIntoTheSameLists(t *testing.T) {
	const git, docs = `{ from = "docs", way = "next_turn" }, { from = "extension:alpha", session = "git/3", way = "automatic" }`, `{ from = "extension:alpha", way = "next_turn" }`
	p := place(t, "", git, docs)
	p.carries(t, "alpha")
	p.inPlace(t, "alpha")
	before := p.lists(t)
	code, left, all := p.run(keyEnd+keyUp+keyEnter, "extensions", "set", "alpha")
	if code != 0 || p.lists(t) != before || !shown(all, "Message delivery differs by folder") || !shown(all, "Session git/3 The release") {
		t.Fatalf("untouched: %d %q\n%s\n%s", code, left, p.lists(t), all)
	}
	code, left, all = p.run(keyDown+keyEnter+keyDown+keyDown+keyEnter+keyEnd+keyUp+keyEnter, "extensions", "set", "alpha")
	want := `host [{ from = "extension:alpha", session = "git/3", way = "automatic" }]
git [` + git + `]
docs [{ from = "extension:alpha", way = "automatic" }]`
	if code != 0 || p.lists(t) != want || !strings.Contains(left, "alpha was changed. The delivery lists of the host and docs were changed; messages of alpha for no folder go by the host's.") {
		t.Errorf("%d %q\n%s\nwant\n%s\n%s", code, left, p.lists(t), want, all)
	}
	if !shown(all, "Each turn uses usage and reads the whole context of") {
		t.Errorf("what it spends was not said\n%s", all)
	}
}

// Added with the rows of the delivery left alone an extension goes by the list of the folder
// that is ticked, as it is and as it is changed later; no list is written.
func TestAnExtensionThatIsAddedGoesByTheListsAsTheyAre(t *testing.T) {
	p := place(t, "", `{ way = "automatic", session = "git/3" }`, "-")
	p.atWork(t)
	dir := filepath.Join(t.TempDir(), "alpha")
	putFile(t, filepath.Join(dir, manifest.File), extdir.Head("alpha", "1.0.0", "bring in messages")+`, "messages": {"send": "what others write"}}`)
	before := p.lists(t)
	code, left, all := p.run(keyEnter+keyEnter+keyDown+" "+keyEnter+keyEnd+keyUp+keyEnter, "extensions", "add", dir)
	if code != 0 || !strings.Contains(left, "alpha was added") || strings.Contains(left, "delivery list") || p.lists(t) != before {
		t.Fatalf("%d %q\n%s\n%s", code, left, p.lists(t), all)
	}
	if !shown(all, "Message delivery Manual") || !shown(all, "Message delivery Automatic") || !shown(all, "Session git/3 The release") {
		t.Errorf("the menu:\n%s", all)
	}
	ways := func() extform.DeliveryWay { return extapi.Ways(p.c, "alpha", []string{"git"})["git"] }
	if w := ways(); w.Way != "automatic" {
		t.Errorf("it comes in by %+v", w)
	}
	r := p.Call(coretest.Terminal(), true, "settings", map[string]any{"changes": []extform.DeliveryEdit{{Key: "folder.deliver", Folder: "git", Value: `[{ way = "next_turn" }]`}}})
	var made change.Proposed
	if p.Decode(r, &made); !r.OK || made.NeedsConfirm && !p.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: made.ID}).OK {
		t.Fatalf("%+v", r.Error)
	}
	p.Settle()
	if w := ways(); w.Way != "next_turn" {
		t.Errorf("after a change of the list it comes in by %+v", w)
	}
}
