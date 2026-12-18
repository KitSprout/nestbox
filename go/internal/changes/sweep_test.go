package changes_test

import (
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/store"
)

func snapshotCounts(t *testing.T, w *world) map[string]int {
	t.Helper()
	out := map[string]int{}
	err := w.o.c.Tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT file FROM changes_snapshots`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f string
			if err := rows.Scan(&f); err != nil {
				return err
			}
			out[f]++
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func addSnapshot(t *testing.T, w *world, file string, at time.Time) {
	t.Helper()
	err := w.o.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO changes_snapshots (file, confirmed_at, change_id, content) VALUES (?, ?, 'c', 'x')`,
			file, at.UTC().Format(time.RFC3339Nano))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTheSweepDeletesOldConfirmedCopiesButKeepsTheNewestOfEachFile(t *testing.T) {
	w := newWorld(t, "")
	now := w.Clock.Now()
	base := snapshotCounts(t, w)
	for _, f := range []string{"host.toml", "folders.toml"} {
		addSnapshot(t, w, f, now.Add(-100*time.Hour))
		addSnapshot(t, w, f, now.Add(-90*time.Hour))
		addSnapshot(t, w, f, now.Add(-time.Hour))
	}
	// A file whose only copies are old keeps its newest.
	addSnapshot(t, w, "rules.toml", now.Add(-200*time.Hour))
	addSnapshot(t, w, "rules.toml", now.Add(-150*time.Hour))
	w.o.c.Notify(core.NotifySweep, core.Sweep{At: now, LogRetention: 24 * time.Hour})
	w.Settle()
	got := snapshotCounts(t, w)
	if got["host.toml"] != base["host.toml"]+1 || got["folders.toml"] != base["folders.toml"]+1 {
		t.Fatalf("after the sweep %v (at the start %v): the copy inside the retention stays, older ones go", got, base)
	}
	if got["rules.toml"] != base["rules.toml"] {
		t.Fatalf("rules.toml has %d copies, want %d", got["rules.toml"], base["rules.toml"])
	}
}

func TestTheSweepKeepsTheNewestCopyOfAFileThoughItIsOld(t *testing.T) {
	w := newWorld(t, "")
	now := w.Clock.Now()
	addSnapshot(t, w, "host.toml", now.Add(-time.Hour))
	w.o.c.Notify(core.NotifySweep, core.Sweep{At: now.Add(1000 * time.Hour), LogRetention: 24 * time.Hour})
	w.Settle()
	got := snapshotCounts(t, w)
	for _, f := range []string{"host.toml", "folders.toml", "rules.toml"} {
		if got[f] != 1 {
			t.Fatalf("%s has %d copies, want only the newest: %v", f, got[f], got)
		}
	}
}

func TestTheSweepDeletesNoCopyWhileTheRetentionIsOff(t *testing.T) {
	w := newWorld(t, "")
	now := w.Clock.Now()
	addSnapshot(t, w, "host.toml", now.Add(-1000*time.Hour))
	addSnapshot(t, w, "host.toml", now.Add(-900*time.Hour))
	before := snapshotCounts(t, w)
	w.o.c.Notify(core.NotifySweep, core.Sweep{At: now})
	w.Settle()
	if got := snapshotCounts(t, w); got["host.toml"] != before["host.toml"] {
		t.Fatalf("copies %v, want %v", got, before)
	}
}
