package sessions_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/sessions"
	"nestbox/internal/sessions/history"
	"nestbox/internal/store"
)

// renamed is a host that was called attic when cse_a began, the first session of web,
// and is box since: cse_b, the second one, began under that name.
func renamed(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, "2.1.356", nil)
	w.c.Contribute(core.FolderReader(func(*store.Tx) (records.FolderRecords, error) {
		return records.FolderRecords{HostNames: []string{"attic", "box"}}, nil
	}))
	w.Signal("web", "cse_a", "SessionStart", nil)
	if err := w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE sessions SET address = 'attic/web/1' WHERE id = 'cse_a'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.Signal("web", "cse_b", "SessionStart", nil)
	w.Advance(10 * time.Minute) // the sessions history has a row of each
	return w
}

// ofRenamed are names to ask with, by the id of the session that each one means; under ""
// those that mean none.
var ofRenamed = map[string][]string{
	"cse_a": {"web/1", "box/web/1", "attic/web/1", "cse_a"},
	"cse_b": {"web/2", "box/web/2", "attic/web/2", "cse_b"},
	"":      {"web/3", "shed/web/1", "docs/1", "web", "box/web"},
}

func TestOneSessionIsListedByItsAddressWithAnyNameOfTheHostOrNone(t *testing.T) {
	t.Parallel()
	w := renamed(t)
	for id, names := range ofRenamed {
		for _, name := range names {
			a := sessions.ListArgs{AddressOrID: name}
			text, err := w.toolOf(sessions.ToolList, a)
			if id == "" {
				want := fmt.Sprintf("No session has the address or id %q.", name)
				if r := w.Call(coretest.Terminal(), true, sessions.OpList, a); r.OK || r.Error.Message != want {
					t.Errorf("%s: %+v", name, r.Error)
				}
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("the tool, %s: %v", name, err)
				}
				continue
			}
			if got := ids(w.query(a).Sessions); got != id {
				t.Errorf("%s lists %q, want %s", name, got, id)
			}
			if err != nil || !strings.Contains(text, "web/"+map[string]string{"cse_a": "1", "cse_b": "2"}[id]) {
				t.Errorf("the tool, %s (%v):\n%s", name, err, text)
			}
		}
	}
}

func TestTheHistoryOfOneSessionIsFoundByItsAddressWithAnyNameOfTheHostOrNone(t *testing.T) {
	t.Parallel()
	w := renamed(t)
	for id, names := range ofRenamed {
		for _, name := range names {
			a := history.Args{AddressOrID: name}
			want := ""
			if id != "" {
				want = id + ":active:0"
			}
			if got := rowsOf(w.history(a).Records); got != want {
				t.Errorf("%s: %q, want %q", name, got, want)
			}
			text, err := w.historyTool(a)
			if err != nil || strings.Contains(text, "web/1") != (id == "cse_a") || strings.Contains(text, "web/2") != (id == "cse_b") {
				t.Errorf("the tool, %s (%v):\n%s", name, err, text)
			}
		}
	}
}
