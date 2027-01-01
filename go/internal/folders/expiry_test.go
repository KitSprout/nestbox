package folders_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/folders"
)

func (w *world) expiresAt(d time.Duration) string {
	return w.h.Clock.Now().Add(d).Format(time.RFC3339)
}

func TestADisableExpirySetAtTheAddPassesWithNothingAsked(t *testing.T) {
	w := newWorld(t)
	dir := w.dir("web")
	p, _ := w.propose(folders.KindAdd, folders.AddContent{Path: dir, Expires: &folders.ExpiryContent{At: "1h", Action: "disable"}})
	at := w.h.Clock.Now().Add(time.Hour).Format("2006-01-02 15:04")
	if first, _, _ := strings.Cut(p.Statement, "\n"); !strings.HasSuffix(first, " as web until "+at+", start its service and trust everything under it.") ||
		!strings.HasSuffix(p.Statement, "\nExpires: disabled when idle at "+at) {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	w.confirm(p)
	web := w.shortOf(p.ID)
	if !strings.Contains(w.foldersToml(), "expires = { at = ") {
		t.Fatalf("expiry not in the list: %s", w.foldersToml())
	}
	if w.contributed(web, "expires") == nil {
		t.Fatal("status does not show the expiry")
	}
	w.jump(59 * time.Minute)
	if !w.running(web) {
		t.Fatal("the folder stopped before its expiry")
	}
	w.jump(2 * time.Minute)
	if w.running(web) || !slices.Contains(w.disabled(), web) {
		t.Fatalf("expired: running %v, disabled %v", w.running(web), w.disabled())
	}
	if r := w.contributed(web, "reason"); r != "expired" {
		t.Fatalf("status reason of a folder its expiry disabled: %v", r)
	}
	evs := w.h.EventsOf("folder_expired")
	if len(evs) != 1 || !strings.Contains(evs[0].What, "disabled") {
		t.Fatalf("events %+v", evs)
	}
	// The expiry's own change is recorded, with the change that set it as its source.
	var list change.ListReply
	w.h.Decode(w.h.Call(coretestTerminal(), false, coredecl.OpList, map[string]bool{"all": true}), &list)
	var found bool
	for _, c := range list.Changes {
		if c.Kind == folders.KindState && strings.HasPrefix(c.Source, "expiry set by change "+p.ID) && c.State == "applied" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no recorded change from the expiry: %+v", list.Changes)
	}
	// Enabling a folder disabled by expiry clears the expiry.
	w.do(folders.KindState, folders.StateContent{Folder: web, State: "enabled"})
	if strings.Contains(w.foldersToml(), "expires") || !w.running(web) {
		t.Fatalf("after enabling: %s", w.foldersToml())
	}
	w.jump(5 * time.Minute)
	if !w.running(web) {
		t.Fatal("the expiry acted again after enabling")
	}
	if r := w.contributed(web, "reason"); r == "expired" {
		t.Fatal("an enabled folder still shows the reason expired")
	}
}

func TestARemoveExpiryDuringATurnRemovesTheFolderAfterItAndListsWhatItAffected(t *testing.T) {
	w := newWorld(t)
	dir := w.dir("web")
	web := w.add(dir, "")
	w.impact[web] = []string{"2 unhandled messages"}
	p, _ := w.propose(folders.KindExpiry, folders.ExpireContent{Folder: web, At: "2h", Action: "remove"})
	if !strings.Contains(p.Statement, "2 unhandled messages") || !strings.HasPrefix(p.What, "expiry: remove at ") {
		t.Fatalf("confirmation:\n%s", p.Statement)
	}
	w.confirm(p)
	w.setBusy(web, true)
	w.jump(3 * time.Hour)
	if !strings.Contains(w.foldersToml(), `"web"`) || !w.running(web) {
		t.Fatal("the folder was removed in the middle of a turn")
	}
	w.setBusy(web, false)
	if strings.Contains(w.foldersToml(), `"web"`) || w.running(web) {
		t.Fatalf("not removed after the turn: %s", w.foldersToml())
	}
	evs := w.h.EventsOf("folder_expired")
	if len(evs) != 1 || !strings.Contains(evs[0].What, "removed") || !strings.Contains(evs[0].What, "2 unhandled messages") {
		t.Fatalf("events %+v", evs)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("the folder on disk changed")
	}
}

func TestExtendingOrCancellingAnExpiryIsConfirmedAndTheOldTimePassesWithNoAction(t *testing.T) {
	w := newWorld(t)
	a, b := w.add(w.dir("a"), ""), w.add(w.dir("b"), "")
	w.do(folders.KindExpiry, folders.ExpireContent{Folder: a, At: "1h", Action: "remove"})
	w.do(folders.KindExpiry, folders.ExpireContent{Folder: b, At: "1h", Action: "disable"})
	p, r := w.propose(folders.KindExpiry, folders.ExpireContent{Folder: a, At: "5h", Action: "remove"})
	if !r.OK || !p.NeedsConfirm || !strings.Contains(p.What, " (was remove at ") || !strings.Contains(p.Statement, "\nInstead of: removing it at ") {
		t.Fatalf("extension: %+v %s", r, p.Statement)
	}
	w.confirm(p)
	c, _ := w.propose(folders.KindExpiry, folders.ExpireContent{Folder: b, Cancel: true})
	if !c.NeedsConfirm {
		t.Fatal("a cancellation needs no confirmation")
	}
	w.confirm(c)
	w.jump(2 * time.Hour)
	if !w.running(a) || !w.running(b) {
		t.Fatal("an old expiry time acted after it was extended or cancelled")
	}
	w.jump(4 * time.Hour)
	if strings.Contains(w.foldersToml(), `"a"`) {
		t.Fatal("the extended expiry did not act")
	}
}

func TestRevertingAnExpiryChangeRestoresTheExpiryBefore(t *testing.T) {
	w := newWorld(t)
	web := w.add(w.dir("web"), "")
	w.do(folders.KindExpiry, folders.ExpireContent{Folder: web, At: w.expiresAt(2 * time.Hour), Action: "remove"})
	c := w.do(folders.KindExpiry, folders.ExpireContent{Folder: web, Cancel: true})
	if strings.Contains(w.foldersToml(), "expires") {
		t.Fatal("the expiry was not cancelled")
	}
	rev := w.h.Call(coretestTerminal(), true, coredecl.OpRevert, change.IDArgs{ID: c.ID})
	var p change.Proposed
	w.h.Decode(rev, &p)
	w.confirm(p)
	if !strings.Contains(w.foldersToml(), `action = "remove"`) {
		t.Fatalf("the expiry was not restored: %s", w.foldersToml())
	}
	// And the setting of the expiry is reverted by cancelling it.
	set := w.do(folders.KindExpiry, folders.ExpireContent{Folder: web, At: w.expiresAt(9 * time.Hour), Action: "disable"})
	var p2 change.Proposed
	w.h.Decode(w.h.Call(coretestTerminal(), true, coredecl.OpRevert, change.IDArgs{ID: set.ID}), &p2)
	w.confirm(p2)
	if !strings.Contains(w.foldersToml(), `action = "remove"`) || strings.Contains(w.foldersToml(), `"disable"`) {
		t.Fatalf("list: %s", w.foldersToml())
	}
}

//gate:slow three adds, six confirmed changes and a restart on one warden, each written and fsynced to disk
func TestAnExpiryThatPassedWhileOffActsAtStartARemoveExpiryRemovesADisabledFolderAndADisableExpiryJustEnds(t *testing.T) {
	w := newWorld(t)
	a, b, c := w.add(w.dir("a"), ""), w.add(w.dir("b"), ""), w.add(w.dir("c"), "")
	w.do(folders.KindExpiry, folders.ExpireContent{Folder: a, At: "1h", Action: "remove"})
	w.do(folders.KindExpiry, folders.ExpireContent{Folder: b, At: "1h", Action: "disable"})
	w.do(folders.KindExpiry, folders.ExpireContent{Folder: c, At: "1h", Action: "remove"})
	w.do(folders.KindState, folders.StateContent{Folder: a, State: "disabled", Now: true})
	w.do(folders.KindState, folders.StateContent{Folder: b, State: "disabled", Now: true})
	// The warden is off while the time passes; c's expiry acts at the start.
	w.h.W.Close()
	w.h.Clock.Advance(3 * time.Hour)
	w.h.Restart()
	toml := w.foldersToml()
	if strings.Contains(toml, `"a"`) || strings.Contains(toml, `"c"`) {
		t.Fatalf("a remove expiry did not remove: %s", toml)
	}
	if !strings.Contains(toml, `"b"`) || strings.Contains(toml, "expires") {
		t.Fatalf("a disable expiry on a disabled folder: %s", toml)
	}
	if n := len(w.h.EventsOf("folder_expired")); n != 2 {
		t.Fatalf("%d expiry events, want 2 (a and c): %+v", n, w.h.Events(true))
	}
	_, r := w.propose(folders.KindAdd, folders.AddContent{Path: w.dir("x"), Expires: &folders.ExpiryContent{At: "-1h", Action: "remove"}})
	if got := w.errCode(r); got != "expiry_not_future" && got != "bad_expiry" {
		t.Fatalf("a past expiry was accepted: %s", got)
	}
}

func TestAPathThatGoesMissingGivesOneEventAndTheFolderIsOnlineAgainWhenItReturns(t *testing.T) {
	w := newWorld(t)
	dir := w.dir("web")
	web := w.add(dir, "")
	moved := dir + "-away"
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	w.advance(61 * time.Second)
	w.advance(5 * time.Minute)
	evs := w.h.EventsOf("folder_missing")
	if len(evs) != 1 || evs[0].State != "open" || evs[0].Folder != web {
		t.Fatalf("events %+v", evs)
	}
	if w.stateOf(web) != "missing" {
		t.Fatalf("state %v", w.stateOf(web))
	}
	_, _, holds := w.h.Keeper.State()
	if len(holds) != 1 || holds[0].Reason != "path_missing" {
		t.Fatalf("holds %v", holds)
	}
	if err := os.Rename(moved, dir); err != nil {
		t.Fatal(err)
	}
	w.advance(61 * time.Second)
	if w.h.EventsOf("folder_missing")[0].State == "open" {
		t.Fatal("the event stays open after the path returned")
	}
	if _, _, holds := w.h.Keeper.State(); len(holds) != 0 {
		t.Fatalf("holds %v", holds)
	}
	if w.stateOf(web) != "online" {
		t.Fatalf("state %v", w.stateOf(web))
	}
}

func TestAFolderHeldForAMissingPathIsFreedWhenTheWardenRestartsWithThePathBack(t *testing.T) {
	w := newWorld(t)
	dir := w.dir("web")
	web := w.add(dir, "")
	moved := dir + "-away"
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	w.advance(61 * time.Second)
	if _, _, holds := w.h.Keeper.State(); len(holds) != 1 {
		t.Fatalf("holds %v", holds)
	}
	// The path returns while the warden is away, as when a disk is mounted
	// again at boot.
	if err := os.Rename(moved, dir); err != nil {
		t.Fatal(err)
	}
	w.h.Restart()
	w.advance(5 * time.Minute)
	if w.h.EventsOf("folder_missing")[0].State == "open" {
		t.Fatal("the event stays open after the path returned")
	}
	if _, _, holds := w.h.Keeper.State(); len(holds) != 0 {
		t.Fatalf("holds %v", holds)
	}
	if w.stateOf(web) != "online" {
		t.Fatalf("state %v", w.stateOf(web))
	}
}

var _ = filepath.Join

func TestAPassedExpiryThatCannotBeCarriedOutIsMarkedAndTriedAgainWhenTheCauseIsGone(t *testing.T) {
	t.Parallel()
	for name, meanwhile := range map[string]func(w *world){"by the same warden": func(*world) {}, "by the next one": func(w *world) { w.h.Restart() }} {
		t.Run(name, func(t *testing.T) { t.Parallel(); blockedExpiry(t, meanwhile) })
	}
}

// blockedExpiry has the cause go away after meanwhile.
func blockedExpiry(t *testing.T, meanwhile func(w *world)) {
	w := newWorld(t)
	dir := w.dir("web")
	p := w.do(folders.KindAdd, folders.AddContent{Path: dir, Expires: &folders.ExpiryContent{At: "1h", Action: "disable"}})
	web := w.shortOf(p.ID)
	w.do(folders.KindState, folders.StateContent{Folder: web, State: "disabled"})
	good := w.foldersToml()
	if !strings.Contains(good, "expires") {
		t.Fatalf("the expiry is not in the list:\n%s", good)
	}
	// The list cannot be edited now, so the expiry of a folder already
	// disabled cannot end.
	if err := os.WriteFile(w.h.Layout.FolderSettings(), []byte("schema = 2\n[[folder\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.jump(2 * time.Hour)
	blocked, _ := w.contributed(web, "expiry_blocked").(string)
	if blocked == "" {
		t.Fatalf("the status does not say the expiry is blocked; fields %v", w.c.Status().Folders[web])
	}
	evs := w.h.EventsOf("folder_needs_action")
	if len(evs) != 1 || evs[0].Fields["reason"] != "expiry_blocked" || evs[0].Folder != web {
		t.Fatalf("events %+v", evs)
	}
	w.jump(2 * time.Minute)
	if got := len(w.h.EventsOf("folder_needs_action")); got != 1 {
		t.Fatalf("%d events after another recheck, want the one", got)
	}
	// Once the file reads again, the next recheck carries the expiry out.
	if err := os.WriteFile(w.h.Layout.FolderSettings(), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	meanwhile(w)
	w.jump(2 * time.Minute)
	if strings.Contains(w.foldersToml(), "expires") {
		t.Fatalf("the expiry did not end:\n%s", w.foldersToml())
	}
	if blocked, _ := w.contributed(web, "expiry_blocked").(string); blocked != "" {
		t.Fatalf("still marked blocked: %q", blocked)
	}
	if evs := w.h.EventsOf("folder_needs_action"); len(evs) != 1 || evs[0].State == "open" {
		t.Errorf("the event stays: %+v", evs)
	}
}
