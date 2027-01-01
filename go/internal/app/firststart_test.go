package app

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/store"
)

// A first start that ends at any moment while it makes the tables, by a kill or
// with the power, is made up for by the next one. The write-ahead log up to each
// of its transactions is what such an end leaves, so the migrations have to run here
// (store.Options.OwnTables).
//
//gate:slow it makes all tables anew after each transaction of a first start
func TestAFirstStartCutOffAfterAnyTransactionIsMadeUpFor(t *testing.T) {
	t.Parallel()
	var mods []store.Module
	for _, d := range Declarations() {
		if d.Module() != "store" && len(d.Migrations()) > 0 {
			mods = append(mods, store.Module{Name: d.Module(), Migrations: d.Migrations()})
		}
	}
	at := func(t *testing.T) layout.Layout {
		lay, err := layout.New(layout.Linux, t.TempDir(), func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		return lay
	}
	start := func(lay layout.Layout) (*store.DB, error) {
		db, err := store.Open(lay, store.Options{Reader: store.Form, Version: "0.5.0", OwnTables: true})
		if err != nil {
			return nil, err
		}
		return db, db.Migrate(mods...)
	}
	whole := at(t)
	db, err := start(whole)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	file, err := os.ReadFile(whole.DB())
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(whole.DB() + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	// The log has a header of 32 bytes, then frames of 24 and a page; the last
	// frame of a transaction names the size of the database.
	const header, frameHeader = 32, 24
	frame := frameHeader + int(binary.BigEndian.Uint32(log[8:]))
	var cuts []int // the ends of the transactions
	for end := header + frame; end <= len(log); end += frame {
		if binary.BigEndian.Uint32(log[end-frame+4:]) != 0 {
			cuts = append(cuts, end)
		}
	}
	if len(cuts) < len(mods) {
		t.Errorf("%d transactions of %d modules", len(cuts), len(mods))
	}
	const groups = 8
	for g := range groups {
		t.Run(fmt.Sprint(g), func(t *testing.T) {
			t.Parallel()
			for i := g; i < len(cuts); i += groups {
				lay := at(t)
				if err := os.MkdirAll(filepath.Dir(lay.DB()), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(lay.DB(), file, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(lay.DB()+"-wal", log[:cuts[i]], 0o600); err != nil {
					t.Fatal(err)
				}
				next, err := start(lay)
				if err != nil {
					t.Errorf("after transaction %d: %v", i+1, err)
				}
				if next != nil {
					next.Close()
				}
			}
		})
	}
}
