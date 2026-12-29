package disk

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/clock"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// converting writes the journal of a switch that has begun to save the stored
// data.
func converting(t *testing.T, lay layout.Layout) {
	t.Helper()
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "0.4.1", To: "0.5.0"}
	j.Begin(switchlog.StageBackup, clock.Real().Now())
	if err := os.MkdirAll(filepath.Dir(lay.SwitchJournal()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := switchlog.Write(lay.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
}

// While the journal cannot be read nothing is changed either: the data may go
// back later.
func TestNothingIsChangedWhileTheJournalCannotBeRead(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	converting(t, lay)
	path := lay.SwitchJournal()
	if err := errors.Join(os.Remove(path), os.Symlink(path, path)); err != nil { // a link to itself: no user can read it
		t.Fatal(err)
	}
	if err := Unswitched(lay); err == nil || !strings.HasPrefix(err.Error(), "nothing is changed: the journal of the last switch of versions cannot be read for now: ") {
		t.Errorf("%v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := Unswitched(lay); err != nil {
		t.Error(err)
	}
	converting(t, lay)
	var u *extform.UpdatingError
	if err := Unswitched(lay); !errors.As(err, &u) || u.Journal.To != "0.5.0" {
		t.Errorf("while a switch is under way: %v", err)
	}
}
