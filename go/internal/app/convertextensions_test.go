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
	"nestbox/internal/extensions/disk"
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

// uncutRows are the rows that a conversion gives that was not cut off, and the points at
// which it could have been.
func uncutRows(t *testing.T) (rows, points []string) {
	t.Helper()
	lay, _ := convertedRelease(t)
	rows, points = installedRows(t, lay), wholeConversion.points
	if len(rows) != 5 || len(points) < 9 {
		t.Fatalf("rows %q, points %q", rows, points)
	}
	return rows, points
}

// However far a conversion came before it was cut off, one that is begun again without
// the data having been put back ends as one that was not: each extension is there once,
// with all that was chosen for it. Here it is cut off again and again, a point further
// each time, and once more between two of the files that go.
//
//gate:slow it cuts the conversion of a whole release off at each of its points
func TestNoExtensionIsLostByAConversionThatIsCutOffAndGoesOn(t *testing.T) {
	t.Parallel()
	want, points := uncutRows(t)
	lay := releaseLocation(t, "0.4.1")
	s := newSwitching(lay)
	atStage(t, lay, save(t, s), switchlog.StageConvert)
	cuts := map[string]int{}
	for cutConversion(t, s, func(point string, nth int) bool {
		if nth <= cuts[point] || nth > 2 {
			return false
		}
		cuts[point]++
		return true
	}) {
	}
	for _, p := range points {
		// The database was converted by an earlier try, and that one copies it.
		if cuts[p] == 0 && p != "copying the database" || p == "dropping files" && cuts[p] != 2 {
			t.Errorf("cut off at %v, of %q", cuts, points)
		}
	}
	isWhole(t, lay, want)
}

// Where the data is put back after the cut it is as it was, and the next conversion is
// like the first.
//
//gate:slow it cuts the conversion of a whole release off at each of its points and puts the data back
func TestNoExtensionIsLostByAConversionThatIsCutOffAndPutBack(t *testing.T) {
	t.Parallel()
	want, _ := uncutRows(t)
	lay := releaseLocation(t, "0.4.1")
	before := filesOf(t, lay)
	for where, at := range map[string]int{"in the database": 1, "dropping files": 3, "copying the database": 1} {
		s := newSwitching(lay)
		j := save(t, s)
		atStage(t, lay, j, switchlog.StageConvert)
		if !cutConversion(t, s, func(point string, nth int) bool { return point == where && nth == at }) {
			t.Errorf("%s: not cut off", where)
		}
		if err := switchlog.PutBack(lay, j.Set); err != nil {
			t.Fatal(err)
		}
		back := filesOf(t, lay)
		for p, was := range before {
			if strings.HasPrefix(p, "extensions/") && back[p] != was {
				t.Errorf("cut at %s: %s is not as it was", where, p)
			}
		}
	}
	convertData(t, newSwitching(lay))
	isWhole(t, lay, want)
}

// cutConversion runs the conversion of s until cut says so, of a point that it comes to
// for the nth time; false when it ended.
func cutConversion(t *testing.T, s *switching, cut func(point string, nth int) bool) bool {
	t.Helper()
	errCut, seen := errors.New("cut off"), map[string]int{}
	s.at = func(point string) error {
		if seen[point]++; cut(point, seen[point]) {
			return errCut
		}
		return nil
	}
	err := s.run(ctx, switchlog.StageConvert, s.lay.SwitchJournal())
	if err != nil && !errors.Is(err, errCut) {
		t.Fatalf("after %v: %v", seen, err)
	}
	return err != nil
}

// isWhole: the rows are want, and of the files only the one that cannot be read is left.
func isWhole(t *testing.T, lay layout.Layout, want []string) {
	t.Helper()
	if got := installedRows(t, lay); !slices.Equal(got, want) {
		t.Errorf("%q\nwant\n%q", got, want)
	}
	for p := range filesOf(t, lay) {
		if base := filepath.Base(p); strings.HasPrefix(p, "extensions/") && (base == "record.json" && p != "extensions/torn/record.json" || base == "failure.json" || base == "report.json") {
			t.Errorf("%s stays", p)
		}
	}
}

// Without a database and a copy of one the extensions come over all the same, and one
// whose manifest is broken or gone keeps all that was chosen for it.
//
//gate:slow it converts the data of a whole release once for each way in which it can be damaged
func TestTheExtensionsOutliveTheDatabaseAndTheirManifests(t *testing.T) {
	t.Parallel()
	want, _ := uncutRows(t)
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
//
//gate:slow it converts the data of a whole release several times
func TestWhereACutOffUpdateStoodIsKnownAfterTheDataWasPutBack(t *testing.T) {
	t.Parallel()
	lay := releaseLocation(t, "0.4.1")
	now := clock.Real().Now()
	for name, at := range map[string]time.Time{"mail": now.Add(-time.Hour), "relay": now.Add(time.Hour)} { // relay's record was written last
		dir := lay.Extension(name)
		for _, n := range []string{"data", "data.prev", "aside"} {
			putFile(t, filepath.Join(dir, n, "was"), n)
		}
		if err := errors.Join(os.Rename(filepath.Join(dir, "aside"), filepath.Join(dir, "data.prev.old")), os.Chtimes(lay.ExtensionRecord(name), at, at)); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"mail " + disk.LeftBefore, "relay " + disk.LeftSwitched}
	for try := range 2 {
		j := convertData(t, newSwitching(lay))
		if got := queryAll(t, openRaw(t, lay.DB()), `SELECT name || ' ' || unsettled FROM extensions_installed WHERE name IN ('mail', 'relay') ORDER BY name`); !slices.Equal(got, want) {
			t.Errorf("try %d: %q, want %q", try, got, want)
		}
		if err := switchlog.PutBack(lay, j.Set); err != nil {
			t.Fatal(err)
		}
	}
}

// A file goes only where the database has what it held; and a manifest is taken up only
// where it is what the user agreed to.
func TestAConversionDropsAndTakesUpNothingTheUserDidNotSee(t *testing.T) {
	t.Parallel()
	lay := releaseLocation(t, "0.4.1")
	putFile(t, lay.ExtensionRecord("later"), `{"v": 2, "source": {"kind": "git", "address": "x"}, "version": "1.0.0"}`)
	desk := filepath.Join(t.TempDir(), "desk")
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

// What was allowed for sessions opened by hand by a tick of its own is named in the record,
// and told where the action is allowed nowhere without it.
func TestATickForSessionsOpenedByHandIsNamedInTheRecord(t *testing.T) {
	t.Parallel()
	lay := releaseLocation(t, "0.4.1")
	b, err := os.ReadFile(lay.ExtensionRecord("mail"))
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, lay.ExtensionRecord("mail"), strings.Replace(string(b), `"allowed": {`, `"allowed": {"send": {"by_hand": true}, "list": {"all": true}, "never": {},`, 1))
	s := newSwitching(lay)
	j := save(t, s)
	atStage(t, lay, j, switchlog.StageConvert)
	if err := s.run(ctx, switchlog.StageConvert, lay.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	lines, err := switchlog.ReadRecord(lay, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range lines {
		if l.What == "extensions/*/record.json" && l.Entry == "mail" {
			got = append(got, fmt.Sprintf("%v %s", l.Tell, l.Text))
		}
	}
	const now, was = "which count as sessions of their folder now", " of the extension mail was "
	if want := []string{
		`false The action "drop"` + was + `also allowed in sessions you open by hand, ` + now + `; it is allowed in every session.`,
		`false The action "fetch"` + was + `also allowed in sessions you open by hand, ` + now + `; it is allowed in the sessions of web.`,
		`true The action "send"` + was + `allowed only in sessions you open by hand, ` + now + `; it is allowed nowhere until you choose with 'nestbox extensions set mail'.`,
	}; !slices.Equal(got, want) {
		t.Errorf("the record has\n%s", strings.Join(got, "\n"))
	}
}
