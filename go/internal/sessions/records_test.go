package sessions_test

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/store"
)

func TestOtherModulesReadTheRecordedSessionsThroughTheCore(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "startup"})
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello", "permission_mode": "dontAsk"})
	w.Signal("web", "cse_b", "SessionStart", map[string]string{"source": "startup"})
	w.Signal("web", "cse_b", "SessionEnd", map[string]string{"reason": "logout"})
	var got []records.SessionRecord
	if err := w.c.Tx(func(tx *store.Tx) (err error) { got, err = records.Sessions(w.c, tx); return }); err != nil {
		t.Fatal(err)
	}
	byID := map[string]records.SessionRecord{}
	for _, r := range got {
		byID[r.ID] = r
	}
	a, b := byID["cse_a"], byID["cse_b"]
	if a.Mode != "dontAsk" || b.Mode != "" {
		t.Errorf("the modes that the hooks told: %q, %q", a.Mode, b.Mode)
	}
	if len(got) != 2 || a.Address != "box/web/1" || a.Folder != "web" || !a.Active || a.State != "active" ||
		a.Kind == "" || a.Created.IsZero() || a.Updated.IsZero() {
		t.Fatalf("records: %+v", got)
	}
	if b.Active || b.State != "ended" || b.Gone || !b.Ended.Equal(w.Clock.Now()) || !a.Ended.IsZero() {
		t.Fatalf("an ended session: %+v, a running one: %+v", b, a)
	}
}

func TestTheRecordOfASessionArchivedOrOfARemovedFolderSaysThatItDoesNotComeBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	var archived []string
	w.c.On(core.OnNotify(core.NotifySessionArchived, core.Observe, func(d any) { archived = append(archived, d.(string)) }))
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Signal("web", "cse_b", "SessionStart", nil)
	w.Advance(5 * time.Second)
	gone := func(id string) bool {
		t.Helper()
		var got []records.SessionRecord
		if err := w.c.Tx(func(tx *store.Tx) (err error) { got, err = records.Sessions(w.c, tx); return }); err != nil {
			t.Fatal(err)
		}
		return got[slices.IndexFunc(got, func(r records.SessionRecord) bool { return r.ID == id })].Gone
	}
	// Its process ends first, so its end is recorded before the archiving.
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "other"})
	if gone("cse_a") || len(archived) != 0 {
		t.Fatalf("an end alone: gone %v, archived %v", gone("cse_a"), archived)
	}
	w.appendLog(filepath.Join(w.Layout.ServiceLogs("folder", "web"), "debug-cse_a.log"),
		"[DEBUG] [print.ts] end_session received, reason=archived")
	w.proc.Remove(700)
	w.Advance(10 * time.Second)
	if !gone("cse_a") || !slices.Equal(archived, []string{"cse_a"}) {
		t.Fatalf("archived: gone %v, archived %v", gone("cse_a"), archived)
	}
	w.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "web"})
	w.Settle()
	if !gone("cse_b") {
		t.Fatal("a removed folder's session comes back")
	}
}
