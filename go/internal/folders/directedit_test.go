package folders_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/folders"
	"nestbox/internal/settings"
)

// editKind stands in for the kind of a confirmed direct edit: its apply
// carries out the folder-list part through the folders module's own add and
// removal, as the warden's own proposal.
type editKind struct {
	c     core.Core
	props []change.Proposed
}

func (e *editKind) Name() string       { return "editor" }
func (e *editKind) Declare(*decl.Decl) {}
func (e *editKind) Start(c core.Core) error {
	e.c = c
	c.Changes().Register(change.Kind{Name: "direct_edit",
		Plan: func(change.PlanRequest) (change.Plan, error) {
			return change.Plan{Target: "folders.toml", Targets: []confirm.Target{{File: "edit"}}}, nil
		},
		Apply: func(a *change.Applying) {
			var x struct {
				Kind string
				Body json.RawMessage
			}
			_ = json.Unmarshal([]byte(a.Change.Content), &x)
			var m map[string]any
			_ = json.Unmarshal(x.Body, &m)
			m["source"] = "direct_edit:" + a.Change.ID
			b, _ := json.Marshal(m)
			p, err := c.Changes().Propose(change.Proposal{Kind: x.Kind, Content: b})
			if err != nil {
				a.Refuse(err)
				return
			}
			e.props = append(e.props, p)
			a.Done()
		}})
	return nil
}

func TestAConfirmedDirectEditAddsAndRemovesThroughTheFoldersOwnSteps(t *testing.T) {
	t.Parallel()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	w := &world{t: t, projects: root, served: map[string]bool{}, impact: map[string][]string{}, busy: map[string]bool{}}
	w.mod = folders.New(folders.WithServed(func(p string) bool { return w.served[p] }))
	ed := &editKind{}
	w.h = coretest.New(t, coretest.Options{}, w.mod, standIn{w}, onlineModule{w}, ed)
	dir := w.dir("api")
	body, _ := json.Marshal(folders.AddContent{Path: dir, Folder: "api"})
	content, _ := json.Marshal(map[string]any{"Kind": folders.KindAdd, "Body": json.RawMessage(body)})
	if _, err := ed.c.Changes().Propose(change.Proposal{Kind: "direct_edit", Content: content}); err != nil {
		t.Fatal(err)
	}
	w.advance(0)
	if len(ed.props) != 1 || ed.props[0].NeedsConfirm {
		t.Fatalf("the add asked for a second confirmation: %+v", ed.props)
	}
	if !w.c.Settings().HasFolder("api") {
		t.Fatalf("not listed:\n%s", w.foldersToml())
	}
	body, _ = json.Marshal(folders.RemoveContent{Folder: "api"})
	content, _ = json.Marshal(map[string]any{"Kind": folders.KindRemove, "Body": json.RawMessage(body)})
	if _, err := ed.c.Changes().Propose(change.Proposal{Kind: "direct_edit", Content: content}); err != nil {
		t.Fatal(err)
	}
	w.advance(0)
	if len(ed.props) != 2 || ed.props[1].NeedsConfirm {
		t.Fatalf("the removal asked for a second confirmation: %+v", ed.props)
	}
	// The same source from a terminal is refused.
	body, _ = json.Marshal(folders.AddContent{Path: w.dir("web"), Source: "direct_edit:" + ed.props[0].ID})
	r := w.h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: folders.KindAdd, Content: body})
	if r.OK || !strings.Contains(r.Error.Message, `no field "source"`) {
		t.Fatalf("a terminal's add with a source: %+v", r)
	}
}

// A listed folder whose entry could not be used is off the list while its name
// is still its own: the direct edit that puts the entry right brings it back
// under that name. Another folder does not get it.
func TestAConfirmedDirectEditBringsAFolderBackUnderItsOwnName(t *testing.T) {
	t.Parallel()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	w := &world{t: t, projects: root, served: map[string]bool{}, impact: map[string][]string{}, busy: map[string]bool{}}
	w.mod = folders.New(folders.WithServed(func(p string) bool { return w.served[p] }))
	ed := &editKind{}
	w.h = coretest.New(t, coretest.Options{}, w.mod, standIn{w}, onlineModule{w}, ed)
	edit := func(dir string) {
		t.Helper()
		body, _ := json.Marshal(folders.AddContent{Path: dir, Folder: "api"})
		content, _ := json.Marshal(map[string]any{"Kind": folders.KindAdd, "Body": json.RawMessage(body)})
		if _, err := ed.c.Changes().Propose(change.Proposal{Kind: "direct_edit", Content: content}); err != nil {
			t.Fatal(err)
		}
		w.advance(0)
	}
	dir := w.dir("api")
	edit(dir)
	if _, err := w.c.SettingsFiles().Edit(settings.FoldersFile, func([]byte) ([]byte, error) { return settings.NewFile(settings.FoldersFile), nil }); err != nil {
		t.Fatal(err)
	}
	if edit(w.dir("other")); w.c.Settings().HasFolder("api") {
		t.Fatal("another folder got the name")
	}
	if edit(dir); !w.c.Settings().HasFolder("api") {
		t.Fatalf("not back on the list:\n%s", w.foldersToml())
	}
}

// A list that could not be used is put right, and the path in it is written in other
// letters than on the disk: the folder is served under its own name.
func TestAListPutRightInOtherLettersServesItsFolder(t *testing.T) {
	t.Parallel()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	w := &world{t: t, projects: root, served: map[string]bool{}, impact: map[string][]string{}, busy: map[string]bool{}}
	w.mod = folders.New(folders.WithServed(func(p string) bool { return w.served[p] }))
	ed := &editKind{}
	w.h = coretest.New(t, coretest.Options{}, w.mod, standIn{w}, onlineModule{w}, ed)
	dir := w.dir("Api")
	other := inOtherLetters(t, dir)
	w.add(dir, "")
	list := strings.ReplaceAll(w.foldersToml(), dir, other)
	write := func(text []byte) {
		t.Helper()
		if _, err := w.c.SettingsFiles().Edit(settings.FoldersFile, func([]byte) ([]byte, error) { return text, nil }); err != nil {
			t.Fatal(err)
		}
	}
	write(settings.NewFile(settings.FoldersFile))
	w.h.Restart()
	write([]byte(list))
	if _, served := w.c.Facts().Enabled("api"); served {
		t.Fatal("served before the edit is taken up")
	}
	body, _ := json.Marshal(folders.AddContent{Path: other, Folder: "api"})
	content, _ := json.Marshal(map[string]any{"Kind": folders.KindAdd, "Body": json.RawMessage(body)})
	if _, err := ed.c.Changes().Propose(change.Proposal{Kind: "direct_edit", Content: content}); err != nil {
		t.Fatal(err)
	}
	w.h.Advance(2 * time.Minute)
	if len(ed.props) != 1 || w.state(ed.props[0].ID) != "applied" || !w.running("api") {
		t.Errorf("proposed %+v, running %v", ed.props, w.running("api"))
	}
	if got := core.FolderAt(w.c, dir); got != "api" {
		t.Errorf("%s is taken for the folder %q", dir, got)
	}
}
