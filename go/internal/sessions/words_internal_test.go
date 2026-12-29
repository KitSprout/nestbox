package sessions

import (
	"context"
	"strings"
	"testing"

	"nestbox/internal/coretest"
	"nestbox/internal/sessions/activity"
	"nestbox/internal/store"
)

// A session with a word that nestbox has no meaning for would never be idle, or be idle
// in the middle of its work: none is taken from the store.
func TestARowWithAWordThatNestboxDoesNotHaveIsRefused(t *testing.T) {
	t.Parallel()
	db, err := store.Open(coretest.TempLayout(t), store.Options{Reader: 2, Version: "t"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(store.Module{Name: Name, Migrations: migrations}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind, does string
		known      bool
	}{
		{kindService, activity.Working, true}, {kindBackground, activity.Waiting, true}, {kindHand, activity.Idle, true}, {kindService, activity.Background, true},
		{kindService, activity.Unknown, true}, {kindService, "", true},
		{kindService, "turn", false}, {"manual", activity.Idle, false}, {"hand", activity.Idle, false}, {"", activity.Idle, false},
	} {
		err := db.Tx(context.Background(), func(tx *store.Tx) error {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO sessions (id, folder, kind, state, activity, track, created, updated)
				VALUES ('a', 'web', ?, 'active', ?, json_object('Activity', ?), 1, 1)`, c.kind, c.does, c.does); err != nil {
				return err
			}
			_, err := loadSessions(tx, stateActive)
			return err
		})
		if refused := err != nil && strings.Contains(err.Error(), "no word that nestbox has"); refused == c.known {
			t.Errorf("a session of the kind %q that does %q: %v", c.kind, c.does, err)
		}
	}
}
