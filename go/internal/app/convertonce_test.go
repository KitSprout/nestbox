package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// Converting the data of a release takes most of the time of these tests, so what
// begins with the same data is converted once: the cases of one test put their rows into
// one data location before, and each goes on in a copy of what became of it.

// saved is a data location as it was at one time, whole.
type saved struct {
	at      string // where it was
	entries []savedEntry
}

type savedEntry struct {
	path string // in the data location
	mode fs.FileMode
	text string // of a file; what a link names
}

// saveLocation holds what is in lay, whose database nobody has open.
func saveLocation(t *testing.T, lay layout.Layout) saved {
	t.Helper()
	s := saved{at: lay.Data}
	err := filepath.WalkDir(lay.Data, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(lay.Data, p)
		if err != nil {
			return err
		}
		e := savedEntry{path: rel, mode: info.Mode()}
		switch {
		case e.mode&fs.ModeSymlink != 0:
			e.text, err = os.Readlink(p)
		case e.mode.IsRegular():
			var b []byte
			b, err = os.ReadFile(p)
			e.text = string(b)
		}
		s.entries = append(s.entries, e)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// copy is a data location of the test's own that holds the same; the places that the
// record of the switch names are in it.
func (s saved) copy(t *testing.T) layout.Layout {
	t.Helper()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	for _, e := range s.entries {
		p := filepath.Join(lay.Data, e.path)
		var err error
		switch {
		case e.mode.IsDir():
			err = os.Mkdir(p, e.mode.Perm())
		case e.mode&fs.ModeSymlink != 0:
			err = os.Symlink(e.text, p)
		default:
			if p == lay.SwitchLog() {
				e.text = strings.ReplaceAll(e.text, s.at, lay.Data)
			}
			err = os.WriteFile(p, []byte(e.text), e.mode.Perm())
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return lay
}

// convertedWith is the data of a release with the rows of before put into its
// database, converted.
func convertedWith(t *testing.T, before ...string) saved {
	t.Helper()
	lay := releaseLocation(t, "0.4.1")
	execRaw(t, lay, before...)
	convertData(t, newSwitching(lay))
	return saveLocation(t, lay)
}

// settingsAlone is the data of a release without its database and all else, for what
// is asked of its settings files alone: their conversion takes little time.
func settingsAlone(t *testing.T) layout.Layout {
	t.Helper()
	lay := releaseLocation(t, "0.4.1")
	config, confirmed := filepath.Dir(lay.HostSettings()), lay.Confirmed()
	for _, dir := range []string{lay.Data, filepath.Dir(confirmed)} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if p := filepath.Join(dir, e.Name()); p != config && p != confirmed && p != filepath.Dir(confirmed) {
				if err := os.RemoveAll(p); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	return lay
}

// wholeConversion is the conversion of what a release left, with nothing changed before
// it and not cut off. It is made once for all tests.
var wholeConversion struct {
	sync.Once
	by      string // the test that made it
	data    saved
	journal switchlog.Journal
	points  []string // at which it could have been cut off
}

func convertWhole(t *testing.T) {
	t.Helper()
	w := &wholeConversion
	w.Do(func() {
		w.by = t.Name()
		s := newSwitching(releaseLocation(t, "0.4.1"))
		j := save(t, s)
		atStage(t, s.lay, j, switchlog.StageConvert)
		s.at = func(point string) error { w.points = append(w.points, point); return nil }
		if err := s.run(ctx, switchlog.StageConvert, s.lay.SwitchJournal()); err != nil {
			t.Fatal(err)
		}
		w.data, w.journal = saveLocation(t, s.lay), *j
	})
	if len(w.data.entries) == 0 {
		t.Fatalf("the release's data was not converted: %s did it for all, and says why", w.by)
	}
}

// convertedRelease is a copy of the release's data after the conversion, and the
// journal of its switch.
func convertedRelease(t *testing.T) (layout.Layout, *switchlog.Journal) {
	t.Helper()
	convertWhole(t)
	j := wholeConversion.journal
	return wholeConversion.data.copy(t), &j
}
