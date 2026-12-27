package switchlog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheLinksMoveToAVersion(t *testing.T) {
	t.Parallel()
	lay := newLayout(t)
	for _, v := range []string{"0.5.0", "0.5.1", "0.5.1"} {
		if bin, market := MoveLinks(lay, v); bin != nil || market != nil {
			t.Fatal(bin, market)
		}
		if got, _ := os.Readlink(lay.Bin()); got != lay.NestboxExe(v) {
			t.Errorf("bin/nestbox names %s", got)
		}
		if got, _ := os.Readlink(lay.PluginMarket()); got != lay.NestboxDir(v) {
			t.Errorf("the marketplace's link names %s", got)
		}
	}
	// A folder in the place of one link does not keep the other from moving.
	if err := os.Remove(lay.Bin()); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(lay.Bin(), "in the way"), "")
	if bin, market := MoveLinks(lay, "0.6.0"); bin == nil || market != nil {
		t.Errorf("bin/nestbox: %v, the marketplace: %v", bin, market)
	}
	if left, _ := filepath.Glob(lay.Bin() + ".*"); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestAJournalSetAsideNamesTheSetsThatLieThere(t *testing.T) {
	t.Parallel()
	lay, name := aSet(t)
	put(t, lay.SwitchJournal(), "{")
	put(t, filepath.Join(lay.BackupSet("set-20260101T000000Z-0.4.0"), "x"), "") // unfinished
	kept, sets, err := SetAside(lay)
	if err != nil || text(t, kept) != "{" || len(sets) != 2 || sets[0] != name {
		t.Errorf("kept as %s beside %v, %v", kept, sets, err)
	}
	if _, sets, err := SetAside(lay); err == nil || len(sets) != 2 {
		t.Errorf("without a journal: %v, %v", sets, err)
	}
	put(t, lay.SwitchJournal(), "[")
	if kept, _, err := SetAside(lay); err != nil || text(t, kept) != "[" {
		t.Errorf("over an earlier one: %v", err)
	}
}
