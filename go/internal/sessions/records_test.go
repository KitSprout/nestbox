package sessions_test

import (
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/store"
)

func TestOtherModulesReadTheRecordedSessionsThroughTheCore(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.330", nil)
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "startup"})
	w.Signal("web", "cse_b", "SessionStart", map[string]string{"source": "startup"})
	w.Signal("web", "cse_b", "SessionEnd", map[string]string{"reason": "logout"})
	var got []core.SessionRecord
	if err := w.c.Tx(func(tx *store.Tx) (err error) { got, err = core.Sessions(w.c, tx); return }); err != nil {
		t.Fatal(err)
	}
	byID := map[string]core.SessionRecord{}
	for _, r := range got {
		byID[r.ID] = r
	}
	a, b := byID["cse_a"], byID["cse_b"]
	if len(got) != 2 || a.Address != "box/web/1" || a.Folder != "web" || !a.Active || a.State != "active" ||
		a.Kind == "" || a.Created.IsZero() || a.Updated.IsZero() {
		t.Fatalf("records: %+v", got)
	}
	if b.Active || b.State != "ended" {
		t.Fatalf("an ended session: %+v", b)
	}
}
