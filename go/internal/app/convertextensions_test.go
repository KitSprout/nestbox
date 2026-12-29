package app

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/switchlog"
)

// installedRows are the extensions in the database, each with what must not be lost.
func installedRows(t *testing.T, lay layout.Layout) []string {
	t.Helper()
	return queryAll(t, openRaw(t, lay.DB()), `SELECT name || '|' || source || '|' || version || '|' || credential || '|' || choices || '|' || failure || '|' || unsettled || '|' || (unread != '')
		FROM extensions_installed ORDER BY name`)
}

// However far a conversion came before it was cut off, one that is begun again without
// the data having been put back ends as one that was not, and where the data is put back
// it is as it was: each extension is there once, with all that was chosen for it.
func TestNoExtensionIsLostByAConversionThatIsCutOff(t *testing.T) {
	t.Parallel()
	whole := releaseLocation(t, "0.4.1")
	convertData(t, newSwitching(whole))
	want := installedRows(t, whole)
	if len(want) != 5 {
		t.Fatalf("rows %q", want)
	}
	errCut := errors.New("cut off")
	for n := 1; ; n++ {
		lay := releaseLocation(t, "0.4.1")
		before := filesOf(t, lay)
		s := newSwitching(lay)
		j := save(t, s)
		atStage(t, lay, j, switchlog.StageConvert)
		at, where := 0, ""
		s.at = func(point string) error {
			if at++; at == n {
				where = point
				return errCut
			}
			return nil
		}
		err := s.run(ctx, switchlog.StageConvert, lay.SwitchJournal())
		if where == "" {
			if err != nil {
				t.Errorf("not cut off: %v", err)
			}
			if n < 10 {
				t.Errorf("only %d points", n)
			}
			return
		}
		if !errors.Is(err, errCut) {
			t.Errorf("cut at %d, %s: %v", n, where, err)
		}
		if n%2 == 0 { // it is put back, and begun anew
			if err := switchlog.PutBack(lay, j.Set); err != nil {
				t.Fatal(err)
			}
			back := filesOf(t, lay)
			for p, was := range before {
				if strings.HasPrefix(p, "extensions/") && back[p] != was {
					t.Errorf("cut at %d, %s: %s is not as it was", n, where, p)
				}
			}
			convertData(t, newSwitching(lay))
		} else {
			s.at = nil
			if err := s.run(ctx, switchlog.StageConvert, lay.SwitchJournal()); err != nil {
				t.Errorf("cut at %d, %s, again: %v", n, where, err)
			}
		}
		if got := installedRows(t, lay); !slices.Equal(got, want) {
			t.Errorf("cut at %d, %s:\n%q\nwant\n%q", n, where, got, want)
		}
		for p := range filesOf(t, lay) {
			if base := filepath.Base(p); strings.HasPrefix(p, "extensions/") && (base == "record.json" && p != "extensions/torn/record.json" || base == "failure.json" || base == "report.json") {
				t.Errorf("cut at %d, %s: %s stays", n, where, p)
			}
		}
	}
}

// Without a database and a copy of one the extensions come over all the same, and one
// whose manifest is broken or gone keeps all that was chosen for it.
func TestTheExtensionsOutliveTheDatabaseAndTheirManifests(t *testing.T) {
	t.Parallel()
	whole := releaseLocation(t, "0.4.1")
	convertData(t, newSwitching(whole))
	want := installedRows(t, whole)
	for name, spoil := range map[string]func(layout.Layout) error{
		"no database": func(lay layout.Layout) error {
			return errors.Join(os.RemoveAll(lay.DBBackups()), os.Remove(lay.DB()))
		},
		"a broken manifest": func(lay layout.Layout) error {
			return os.WriteFile(filepath.Join(lay.ExtensionVersion("mail", "1.1.0"), manifest.File), []byte("{"), 0o600)
		},
		"no code at all": func(lay layout.Layout) error { return os.RemoveAll(lay.ExtensionVersion("mail", "")) },
	} {
		lay := releaseLocation(t, "0.4.1")
		if err := spoil(lay); err != nil {
			t.Fatal(err)
		}
		j := convertData(t, newSwitching(lay))
		if got := installedRows(t, lay); !slices.Equal(got, want) {
			t.Errorf("%s:\n%q\nwant\n%q", name, got, want)
		}
		lines, err := switchlog.ReadRecord(lay, j.ID)
		if err != nil {
			t.Fatal(err)
		}
		told := map[string]int{}
		for _, l := range switchlog.Told(lines) {
			told[fmt.Sprintf("%s %s", l.What, l.Entry)]++
		}
		if told["extensions/*/record.json torn"] != 1 || (told[databasePath+" "] == 1) != (name == "no database") {
			t.Errorf("%s: told %v", name, maps.Collect(maps.All(told)))
		}
	}
}

// What a change that was cut off had come to is told by which was written first; that is
// told alike after the data was put back, as by a switch that failed.
func TestWhereACutOffUpdateStoodIsKnownAfterTheDataWasPutBack(t *testing.T) {
	t.Parallel()
	for _, switched := range []bool{false, true} {
		lay := releaseLocation(t, "0.4.1")
		record, dir := lay.ExtensionRecord("mail"), lay.Extension("mail")
		for _, n := range []string{"data", "data.prev", "aside"} {
			putFile(t, filepath.Join(dir, n, "was"), n)
		}
		if err := os.Rename(filepath.Join(dir, "aside"), filepath.Join(dir, "data.prev.old")); err != nil {
			t.Fatal(err)
		}
		at, want := clock.Real().Now().Add(-time.Hour), extension.LeftBefore
		if switched {
			at, want = at.Add(2*time.Hour), extension.LeftSwitched
		}
		if err := os.Chtimes(record, at, at); err != nil {
			t.Fatal(err)
		}
		for try := range 3 {
			j := convertData(t, newSwitching(lay))
			if got := queryAll(t, openRaw(t, lay.DB()), `SELECT unsettled FROM extensions_installed WHERE name = 'mail'`); got[0] != want {
				t.Errorf("try %d: %q, want %q", try, got[0], want)
			}
			if err := switchlog.PutBack(lay, j.Set); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A file goes only where the database has what it held; and a manifest is taken up only
// where it is what the user agreed to.
func TestAConversionDropsAndTakesUpNothingTheUserDidNotSee(t *testing.T) {
	t.Parallel()
	lay := releaseLocation(t, "0.4.1")
	putFile(t, lay.ExtensionRecord("later"), `{"v": 2, "source": {"kind": "git", "address": "x"}, "version": "1.0.0"}`)
	desk := filepath.Join(lay.Home, "desk")
	putFile(t, filepath.Join(desk, manifest.File), `{"interface": 1, "name": "desk", "version": "2.0.0", "brief": "b", "messages": {"subscribe": [{"kind": "reply", "run": ["./more.sh"]}]}}`)
	b, err := os.ReadFile(lay.ExtensionRecord("desk"))
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, lay.ExtensionRecord("desk"), strings.Replace(string(b), "/Users/you/src/desk", desk, 1))
	convertData(t, newSwitching(lay))
	db := openRaw(t, lay.DB())
	if got := queryAll(t, db, `SELECT unread != '' FROM extensions_installed WHERE name = 'later'`); !slices.Equal(got, []string{"1"}) {
		t.Errorf("a record of a later form: %q", got)
	}
	if got := queryAll(t, db, `SELECT manifest FROM extensions_installed WHERE name = 'desk'`); strings.Contains(got[0], "more.sh") || !strings.Contains(got[0], "take.sh") {
		t.Errorf("taken up: %s", got[0])
	}
	// One that has no row, as after everything else was lost, or whose row could not be
	// read, stays also at a later conversion.
	putFile(t, lay.ExtensionRecord("alone"), `{"v": 1}`)
	putFile(t, lay.ExtensionRecord("torn"), `{"v": 1}`)
	s := newSwitching(lay)
	j := save(t, s)
	atStage(t, lay, j, switchlog.StageConvert)
	if err := s.run(ctx, switchlog.StageConvert, lay.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"later", "alone", "torn"} {
		if _, err := os.Stat(lay.ExtensionRecord(name)); err != nil {
			t.Errorf("the record of %s: %v", name, err)
		}
	}
}
