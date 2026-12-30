package changes_test

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/store"
)

// confirmPendingEdit confirms the one pending direct edit by its code.
func (w *world) confirmPendingEdit() string {
	w.T.Helper()
	rec, ok := w.pendingEdit()
	if !ok {
		w.T.Fatal("no pending direct edit")
	}
	p := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpDisplay, change.IDArgs{ID: rec.ID}))
	w.confirmByCode(p)
	return rec.ID
}

// revert proposes the revert of id from a terminal and confirms it by its
// code when it needs confirmation.
func (w *world) revert(id string) change.Proposed {
	w.T.Helper()
	p := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: id}))
	if p.NeedsConfirm {
		w.confirmByCode(p)
	}
	return p
}

func TestRevertingAHandEditKeepsAFolderAddedLater(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.FolderSettings(), w.folder+"capacity = 3\n")
	w.Advance(6 * time.Second)
	id := w.confirmPendingEdit()
	if _, err := w.o.c.SettingsFiles().Edit(settingsFolders(), appendFolder("api", w.web+"/api")); err != nil {
		t.Fatal(err)
	}
	w.Advance(6 * time.Second)
	w.revert(id)
	file := readFile(t, w.Layout.FolderSettings())
	if !strings.Contains(file, `"api"`) || !w.o.c.Settings().HasFolder("api") {
		t.Fatalf("the folder added later is gone:\n%s", file)
	}
	if strings.Contains(file, "capacity") || keyCapacity.For(w.o.c.Settings(), "web").Set {
		t.Fatalf("the reverted key is still there:\n%s", file)
	}
	w.Advance(6 * time.Second)
	if _, ok := w.pendingEdit(); ok {
		t.Fatal("the revert left a difference taken for a direct edit")
	}
}

func TestRevertingAHandEditLeavesAPendingHandEditPending(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n\n[usage]\ninterval = \"20m\"\n")
	w.Advance(6 * time.Second)
	if keyInterval.Get(w.o.c.Settings()) != 20*time.Minute {
		t.Fatal("the first hand edit was not applied")
	}
	var l change.ListReply
	w.Decode(w.Call(coretest.Other(), false, coredecl.OpList, map[string]bool{"all": true}), &l)
	first := l.Changes[0].ID
	writeFile(t, w.Layout.HostSettings(),
		"schema = 2\n\n[usage]\ninterval = \"20m\"\n\n[entry]\npermission_mode = \"plan\"\n")
	w.Advance(6 * time.Second)
	pend, ok := w.pendingEdit()
	if !ok {
		t.Fatal("the second hand edit is not pending")
	}
	w.revert(first)
	file := readFile(t, w.Layout.HostSettings())
	if !strings.Contains(file, `permission_mode = "plan"`) {
		t.Fatalf("the pending hand edit was wiped:\n%s", file)
	}
	if strings.Contains(file, "20m") || keyInterval.Get(w.o.c.Settings()) != 10*time.Minute {
		t.Fatalf("the reverted key is still there:\n%s", file)
	}
	if keyEntryMode.Get(w.o.c.Settings()).Set {
		t.Fatal("the pending hand edit came into force")
	}
	w.Advance(6 * time.Second)
	again, ok := w.pendingEdit()
	if !ok || again.ID != pend.ID {
		t.Fatalf("the pending hand edit is not pending under its id: %+v", again)
	}
	// Rejecting it now puts back the file without it, and keeps it.
	w.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: again.ID})
	if strings.Contains(readFile(t, w.Layout.HostSettings()), "permission_mode") {
		t.Fatal("rejecting did not put the file back")
	}
	saved, _ := os.ReadDir(w.Layout.Rejected())
	if len(saved) != 1 {
		t.Fatalf("rejected content kept: %d", len(saved))
	}
	b, _ := os.ReadFile(w.Layout.Rejected() + "/" + saved[0].Name())
	if !strings.Contains(string(b), "permission_mode") {
		t.Fatalf("the kept content lacks the edit:\n%s", b)
	}
}

func TestRevertingAHandAddedFolderGoesThroughTheFoldersRemoval(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.FolderSettings(), w.folder+"\n[[folder]]\nshort = \"api\"\npath = \"/srv/api\"\n")
	w.Advance(6 * time.Second)
	id := w.confirmPendingEdit()
	p := w.revert(id)
	if len(w.o.listed) != 2 || !strings.Contains(w.o.listed[1], `"folder":"api"`) ||
		!strings.Contains(w.o.listed[1], `"source":"direct_edit:`+p.ID+`"`) {
		t.Fatalf("the folders removal was not asked for: %v", w.o.listed)
	}
}

func TestRevertingAValueChangedSinceShowsBothValues(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n\n[usage]\ninterval = \"20m\"\n")
	w.Advance(6 * time.Second)
	var l change.ListReply
	w.Decode(w.Call(coretest.Other(), false, coredecl.OpList, map[string]bool{"all": true}), &l)
	first := l.Changes[0].ID
	w.proposed(w.Call(coretest.Terminal(), true, "setting", map[string]string{"key": "usage.interval", "value": "30m"}))
	p := w.revert(first)
	if !strings.Contains(p.Statement, "usage.interval: from 30m to not set (changed since; the edit set it to 20m)") || !strings.Contains(p.Statement, "which changes 1 setting; 1 setting was changed again since, undoing "+first+".\n\n") {
		t.Fatalf("the description does not show both values:\n%s", p.Statement)
	}
}

func TestAPendingRevertOfAHandEditIsNotWithdrawnByTheNextCompare(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.FolderSettings(), w.folder+"capacity = 3\n")
	w.Advance(6 * time.Second)
	id := w.confirmPendingEdit()
	p := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: id}))
	if !p.NeedsConfirm || p.State != "pending" {
		t.Fatalf("the revert is not pending: %+v", p)
	}
	w.Advance(12 * time.Second)
	if rec := w.record(p.ID); rec.State != "pending" {
		t.Fatalf("the pending revert ended: %+v", rec)
	}
	w.confirmByCode(p)
	if keyCapacity.For(w.o.c.Settings(), "web").Set {
		t.Fatal("not reverted")
	}
}

// A hand edit recorded before its keys were kept cannot be put back key by
// key; its revert is refused and the answer says which file to edit by hand.
func TestRevertingAHandEditRecordedWithoutItsKeysIsRefusedAndNamesTheFile(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.FolderSettings(), w.folder+"capacity = 3\n")
	w.Advance(6 * time.Second)
	id := w.confirmPendingEdit()
	err := w.o.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE changes SET details = '{"changes":["capacity"]}' WHERE id = ?`, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	w.Restart()
	r := w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: id})
	if r.OK || r.Error == nil || r.Error.Code != "not_revertible" ||
		!strings.Contains(r.Error.Message, "recorded without its keys") || !strings.Contains(r.Error.Message, "folders.toml") {
		t.Fatalf("the revert of a record with no keys: %+v", r)
	}
}

// A hand edit that changed no setting, a comment, has nothing to put back: its revert
// is refused as that of any change that changed nothing, and is not told as applied.
func TestRevertingAHandEditOfACommentIsRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	rows := func() []string {
		var l change.ListReply
		w.Decode(w.Call(coretest.Other(), false, coredecl.OpList, map[string]bool{"all": true}), &l)
		var ids []string
		for _, c := range l.Changes {
			ids = append(ids, c.ID)
		}
		return ids
	}
	edited := readFile(t, w.Layout.HostSettings()) + "# mine\n"
	before := len(rows())
	writeFile(t, w.Layout.HostSettings(), edited)
	w.Advance(6 * time.Second)
	had := rows()
	if len(had) != before+1 {
		t.Fatalf("the edit has no row of its own: %q", had)
	}
	r := w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: had[0]})
	if r.OK || r.Error == nil || r.Error.Code != "not_revertible" ||
		r.Error.Message != "Change "+had[0]+" changed nothing, so there is nothing to undo." {
		t.Errorf("the revert of an edit that changed no setting: %+v", r)
	}
	if now := rows(); !slices.Equal(now, had) {
		t.Errorf("the rows are %q, were %q", now, had)
	}
	if got := readFile(t, w.Layout.HostSettings()); got != edited {
		t.Errorf("the file has changed:\n%s", got)
	}
}
