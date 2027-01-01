package folders_test

import (
	"nestbox/internal/events"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/folders"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
)

func (w *world) running(short string) bool {
	for _, s := range w.h.Keeper.Services() {
		if s.Name == short {
			return s.State == ipc.StateRunning
		}
	}
	return false
}

func TestDisablingOneOfThreeFoldersLeavesTheOthersRunningAndWaitsForItsTurnAndTheEntryCannotBeDisabled(t *testing.T) {
	w := newWorld(t)
	a, b, c := w.add(w.dir("a"), ""), w.add(w.dir("b"), ""), w.add(w.dir("c"), "")
	w.setBusy(b, true)
	w.setBusy(c, true)
	p := w.do(folders.KindState, folders.StateContent{Folder: b, State: "disabled"})
	if w.state(p.ID) != "applying" || !w.running(b) || len(w.disabled()) != 0 {
		t.Fatalf("a disable did not wait for the turn: %s %v", w.state(p.ID), w.disabled())
	}
	if len(w.h.W.Waits(ipc.Folder(b))) != 1 {
		t.Fatal("status does not show the disable that waits")
	}
	if !strings.Contains(w.foldersToml(), `short = "b"`) || strings.Contains(w.foldersToml(), "disabled") {
		t.Fatal("the list changed before the turn ended")
	}
	w.setBusy(b, false)
	if !slices.Equal(w.disabled(), []string{b}) || w.running(b) || !w.running(a) || !w.running(c) {
		t.Fatalf("after the turn: disabled %v, a %v b %v c %v", w.disabled(), w.running(a), w.running(b), w.running(c))
	}
	if w.state(p.ID) != "applied" || w.stateOf(b) != "disabled" {
		t.Fatalf("state %s, status %v", w.state(p.ID), w.stateOf(b))
	}
	// At once with --now, in the middle of a turn.
	w.do(folders.KindState, folders.StateContent{Folder: c, State: "disabled", Now: true})
	if !slices.Equal(w.disabled(), []string{b, c}) || w.running(c) {
		t.Fatalf("disabled %v", w.disabled())
	}
	// It stays disabled across a restart of the warden.
	w.h.Restart()
	if !slices.Equal(w.disabled(), []string{b, c}) || w.running(b) {
		t.Fatalf("after a restart: disabled %v", w.disabled())
	}
	if !strings.Contains(w.foldersToml(), `state = "disabled"`) {
		t.Fatalf("list: %s", w.foldersToml())
	}
	// Enabling brings the service back and carries what the modules warn of
	// for it, such as the new-computer warning.
	w.impact["enable:"+b] = []string{"may come back as a new computer"}
	p, _ = w.propose(folders.KindState, folders.StateContent{Folder: b, State: "enabled"})
	if !strings.Contains(p.Statement, "new computer") {
		t.Fatalf("enable confirmation: %s", p.Statement)
	}
	w.confirm(p)
	if !slices.Equal(w.disabled(), []string{c}) || !w.running(b) {
		t.Fatalf("after enabling: disabled %v running %v", w.disabled(), w.running(b))
	}
	// The entry cannot be disabled or removed; an unknown folder or an unchanged state is refused.
	for op, content := range map[string]any{folders.KindState: folders.StateContent{Folder: "entry", State: "disabled"},
		folders.KindRemove: folders.RemoveContent{Folder: "entry"}} {
		_, r := w.propose(op, content)
		if got := w.errCode(r); got != "entry_fixed" {
			t.Errorf("%s: %s", op, got)
		}
	}
	_, r := w.propose(folders.KindExpiry, folders.ExpireContent{Folder: "entry", At: "1h", Action: "remove"})
	if w.errCode(r) != "entry_fixed" {
		t.Error("an expiry for the entry was accepted")
	}
	_, r = w.propose(folders.KindState, folders.StateContent{Folder: "nope", State: "enabled"})
	if w.errCode(r) != "not_found" {
		t.Error("an unknown folder was accepted")
	}
	web := a
	_, r = w.propose(folders.KindState, folders.StateContent{Folder: web, State: "enabled"})
	if w.errCode(r) != "no_change" {
		t.Error("enabling an enabled folder was accepted")
	}
	if !w.running("entry") {
		t.Fatal("the entry does not run")
	}
}

func TestRemovingAFolderIsOneActionThatKeepsRecordsAndSettings(t *testing.T) {
	w := newWorld(t)
	dir := w.dir("web")
	web := w.add(dir, "")
	w.impact[web] = []string{"3 unhandled messages", "1 rule"}
	pointers := w.h.Layout.BridgePointers(dir)
	pointers = append(pointers, pointers[1]+layout.Unfinished)
	for _, p := range pointers {
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("{}"), 0o600)
	}
	os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("mine"), 0o644)
	w.writeGlobal(strings.Replace(w.readGlobal(), "}", `, "other": 1}`, 1))

	p, _ := w.propose(folders.KindRemove, folders.RemoveContent{Folder: web})
	for _, want := range []string{"3 unhandled messages", "1 rule", "Trust: taken back"} {
		if !strings.Contains(p.Statement, want) {
			t.Errorf("the confirmation lacks %q:\n%s", want, p.Statement)
		}
	}
	// What it affects is said with counts, by the affected lines; no fixed
	// sentence about messages or rules that may not exist, no "trust key".
	if strings.Contains(p.Statement, "trust key") || strings.Contains(p.Statement, "rules pointing to it") {
		t.Errorf("the confirmation:\n%s", p.Statement)
	}
	w.confirm(p)
	if w.state(p.ID) != "applied" {
		t.Fatalf("state %s", w.state(p.ID))
	}
	if strings.Contains(w.foldersToml(), `"web"`) {
		t.Fatalf("still listed: %s", w.foldersToml())
	}
	saved, _ := filepath.Glob(filepath.Join(w.h.Layout.Removed(), "web-*.toml"))
	if len(saved) != 1 {
		t.Fatalf("saved entries %v", saved)
	}
	if b, _ := os.ReadFile(saved[0]); !strings.Contains(string(b), `short = "web"`) {
		t.Fatalf("saved entry: %s", b)
	}
	for _, p := range pointers {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("the pointer stays: %s", p)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "keep.txt")); string(b) != "mine" {
		t.Fatal("a file on disk changed")
	}
	if trustedIn(w.readGlobal(), dir) || !strings.Contains(w.readGlobal(), `"other": 1`) {
		t.Fatalf("trust: %s", w.readGlobal())
	}
	if _, ok := w.keeperSpec(web); ok {
		t.Fatal("the keeper still holds the folder's spec")
	}
	if slices.Contains(w.h.W.Facts().Folders(), web) {
		t.Fatal("the core still knows the folder")
	}
	if len(w.removed) != 1 || w.removed[0].Short != web || w.removed[0].Path != dir {
		t.Fatalf("notifications %+v", w.removed)
	}
	// The same path added again is a new folder: confirmed again, a new
	// short name, trust written again.
	again, r := w.propose(folders.KindAdd, folders.AddContent{Path: dir})
	if !r.OK || !again.NeedsConfirm || w.shortOf(again.ID) != "web-2" {
		t.Fatalf("re-adding: %+v %+v", r, again)
	}
	w.confirm(again)
	if !trustedIn(w.readGlobal(), dir) {
		t.Fatal("trust was not written for the new folder")
	}
}

// A removed folder's open events close with the removal, whichever module
// raised them: the folder they are about is gone, and the default status
// has no row to show them on. Another folder's and the host's stay.
func TestRemovingAFolderClosesItsOpenEventsOnly(t *testing.T) {
	w := newWorld(t)
	web := w.add(w.dir("web"), "")
	docs := w.add(w.dir("docs"), "")
	for _, f := range []string{web, docs, ""} {
		w.c.Emit(codeOther, events.Occurrence{Folder: f, What: "Something needs the user."})
	}
	w.do(folders.KindRemove, folders.RemoveContent{Folder: web})
	open := map[string]bool{}
	for _, e := range w.h.Events(false) {
		open[e.Folder] = true
	}
	if open[web] || !open[docs] || !open[""] {
		t.Fatalf("open events by folder %v: want docs's and the host's only", open)
	}
}

// An event a removed folder still had open, as an earlier build left it,
// closes at the next start.
func TestAnOpenEventOfAFolderRemovedEarlierClosesAtTheNextStart(t *testing.T) {
	w := newWorld(t)
	web := w.add(w.dir("web"), "")
	docs := w.add(w.dir("docs"), "")
	w.do(folders.KindRemove, folders.RemoveContent{Folder: web})
	for _, f := range []string{web, docs} {
		w.c.Emit(codeOther, events.Occurrence{Folder: f, What: "Something needs the user."})
	}
	w.h.Restart()
	open := map[string]bool{}
	for _, e := range w.h.Events(false) {
		open[e.Folder] = true
	}
	if open[web] || !open[docs] {
		t.Fatalf("open events by folder %v: want docs's only", open)
	}
}

func TestRemovingAFolderInATurnWaitsForTheTurnToEnd(t *testing.T) {
	w := newWorld(t)
	web := w.add(w.dir("web"), "")
	w.setBusy(web, true)
	p := w.do(folders.KindRemove, folders.RemoveContent{Folder: web})
	if w.state(p.ID) != "applying" || !w.running(web) || !strings.Contains(w.foldersToml(), `short = "web"`) {
		t.Fatalf("a removal did not wait for the turn: %s", w.state(p.ID))
	}
	w.setBusy(web, false)
	if w.state(p.ID) != "applied" || strings.Contains(w.foldersToml(), `short = "web"`) {
		t.Fatalf("after the turn: %s", w.state(p.ID))
	}
}

// The sessions that nestbox opened end with their folder, so a removal waits for their
// turns too, whether or not the service runs. Being disabled ends none of them.
func TestARemovalWaitsForTheSessionsThatNestboxOpened(t *testing.T) {
	w := newWorld(t)
	web, docs := w.add(w.dir("web"), ""), w.add(w.dir("docs"), "")
	opened := func(folder string, busy bool) {
		w.c.Publish(facts.SetBusyOpened(folder, busy))
		w.h.Settle()
	}
	opened(web, true)
	opened(docs, true)
	w.setBusy(web, true)
	p := w.do(folders.KindRemove, folders.RemoveContent{Folder: web})
	w.setBusy(web, false)
	if w.state(p.ID) != "applying" || !w.running(web) {
		t.Fatalf("a removal cut the turn of such a session off: %s", w.state(p.ID))
	}
	if n := len(w.c.Services().Waits(ipc.Folder(web))); n != 1 {
		t.Errorf("%d actions wait", n)
	}
	if d := w.do(folders.KindState, folders.StateContent{Folder: docs, State: "disabled"}); w.state(d.ID) != "applied" || w.running(docs) {
		t.Errorf("a disable waited: %s", w.state(d.ID))
	}
	opened(web, false)
	if w.state(p.ID) != "applied" || strings.Contains(w.foldersToml(), `short = "web"`) {
		t.Fatalf("after its turn: %s", w.state(p.ID))
	}
}

func TestATrustKeyThatWasThereBeforeStaysAndASharedOneStaysUntilBothFoldersAreGone(t *testing.T) {
	w := newWorld(t)
	repo := w.dir("repo")
	os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	a, b := w.dir("repo", "a"), w.dir("repo", "b")
	other := w.dir("other")
	w.writeGlobal(`{"projects": {"` + other + `": {"hasTrustDialogAccepted": true}}}`)

	p, _ := w.propose(folders.KindAdd, folders.AddContent{Path: a})
	if !strings.Contains(p.Statement, "whole git repository at "+repo) {
		t.Fatalf("the confirmation does not say how far the trust reaches:\n%s", p.Statement)
	}
	w.confirm(p)
	sa := w.shortOf(p.ID)
	sb := w.add(b, "")
	so := w.add(other, "")
	if !trustedIn(w.readGlobal(), repo) || trustedIn(w.readGlobal(), a) {
		t.Fatalf("the trust is not at the repository root: %s", w.readGlobal())
	}
	w.do(folders.KindRemove, folders.RemoveContent{Folder: sa})
	if !trustedIn(w.readGlobal(), repo) {
		t.Fatal("the shared trust was revoked while another folder uses it")
	}
	w.do(folders.KindRemove, folders.RemoveContent{Folder: sb})
	if trustedIn(w.readGlobal(), repo) {
		t.Fatal("the trust nestbox wrote stays after both folders are gone")
	}
	// Trust that was there before the add is not touched.
	w.do(folders.KindRemove, folders.RemoveContent{Folder: so})
	if !trustedIn(w.readGlobal(), other) {
		t.Fatal("trust that predates the add was revoked")
	}
}

func TestATrustKeyThatCannotBeRevokedIsTriedAgainAtStartUnlessUsedAgain(t *testing.T) {
	w := newWorld(t)
	dirA, dirB := w.dir("a"), w.dir("b")
	a, b := w.add(dirA, ""), w.add(dirB, "")
	good := w.readGlobal()
	w.writeGlobal("not json")
	w.do(folders.KindRemove, folders.RemoveContent{Folder: a})
	w.do(folders.KindRemove, folders.RemoveContent{Folder: b})
	if strings.Contains(w.foldersToml(), `short = "`) {
		t.Fatal("the failed revoke stopped the removal")
	}
	evs := w.h.EventsOf("trust_revoke_failed")
	if len(evs) != 2 || evs[0].State != "open" || evs[1].State != "open" {
		t.Fatalf("events %+v", evs)
	}
	w.writeGlobal(good)
	w.add(dirB, "") // b's key is used again
	w.h.Restart()
	if trustedIn(w.readGlobal(), dirA) {
		t.Fatal("the trust was not revoked at the next start")
	}
	if !trustedIn(w.readGlobal(), dirB) {
		t.Fatal("a key in use was revoked at start")
	}
	for _, e := range w.h.EventsOf("trust_revoke_failed") {
		if e.State == "open" {
			t.Fatalf("an event stays open: %+v", e)
		}
	}
}

func TestTheHomeDirectoryIsListedLikeAnyFolderItsTrustIsRevokedOnlyWhereNestboxWroteItAndItIsRefusedWhereItCannotBeListed(t *testing.T) {
	w := newWorld(t)
	home := w.h.Layout.Home
	p, r := w.propose(folders.KindAdd, folders.AddContent{Path: home})
	if !r.OK || !strings.Contains(p.Statement, " and trust everything under it, which is your home directory.\n") {
		t.Fatalf("home: %+v\n%s", r, p.Statement)
	}
	w.confirm(p)
	short := w.shortOf(p.ID)
	spec, _ := w.keeperSpec(short)
	if spec.Cwd != home && spec.Cwd != resolved(t, home) {
		t.Fatalf("spec cwd %q", spec.Cwd)
	}
	if !trustedIn(w.readGlobal(), resolved(t, home)) {
		t.Fatalf("trust: %s", w.readGlobal())
	}
	w.do(folders.KindRemove, folders.RemoveContent{Folder: short})
	if trustedIn(w.readGlobal(), resolved(t, home)) {
		t.Fatal("home trust nestbox wrote stays")
	}
	// Trust already there stays.
	w.writeGlobal(`{"projects": {"` + resolved(t, home) + `": {"hasTrustDialogAccepted": true}}}`)
	short = w.add(home, "")
	w.do(folders.KindRemove, folders.RemoveContent{Folder: short})
	if !trustedIn(w.readGlobal(), resolved(t, home)) {
		t.Fatal("home trust that was there before was revoked")
	}
	// Where the home directory cannot be listed, adding it is refused. Root
	// lists a folder whatever its mode, and no other means makes a folder
	// that exists unlistable, so this part runs only for other users.
	if os.Geteuid() == 0 {
		t.Skip("running as root: the parts above passed; the refusal of a home directory that cannot be listed is not checked, since root can list it")
	}
	if err := os.Chmod(home, 0o111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(home, 0o755) })
	_, r = w.propose(folders.KindAdd, folders.AddContent{Path: home})
	if got := w.errCode(r); got != "home_not_listable" {
		t.Fatalf("refused as %s", got)
	}
}

func resolved(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

var _ = core.EntryFolder

func TestADisableSaysWhatItAffectsOnlyWithCounts(t *testing.T) {
	w := newWorld(t)
	web := w.add(w.dir("web"), "")
	p, _ := w.propose(folders.KindState, folders.StateContent{Folder: web, State: "disabled"})
	if strings.Contains(p.Statement, "index") || strings.Contains(p.Statement, "While disabled") {
		t.Errorf("the confirmation carries a fixed sentence:\n%s", p.Statement)
	}
}

// A removal waits for a turn in progress, as a disable does; with --now it
// goes at once, and its confirmation says so.
func TestARemovalWaitsForTheTurnAndWithNowGoesAtOnce(t *testing.T) {
	w := newWorld(t)
	a, b := w.add(w.dir("a"), ""), w.add(w.dir("b"), "")
	w.setBusy(a, true)
	w.setBusy(b, true)
	p := w.do(folders.KindRemove, folders.RemoveContent{Folder: a})
	if w.state(p.ID) != "applying" || !strings.Contains(w.foldersToml(), `short = "a"`) {
		t.Fatalf("a removal did not wait for the turn: %s", w.state(p.ID))
	}
	p, _ = w.propose(folders.KindRemove, folders.RemoveContent{Folder: b, Now: true})
	if !strings.Contains(p.Statement, "now, even in the middle of a turn") {
		t.Fatalf("the confirmation of a removal at once:\n%s", p.Statement)
	}
	w.confirm(p)
	if w.state(p.ID) != "applied" || strings.Contains(w.foldersToml(), `short = "b"`) || w.running(b) {
		t.Fatalf("a removal with now waited: %s\n%s", w.state(p.ID), w.foldersToml())
	}
	w.setBusy(a, false)
	if strings.Contains(w.foldersToml(), `short = "a"`) {
		t.Fatalf("still listed after the turn: %s", w.foldersToml())
	}
}
