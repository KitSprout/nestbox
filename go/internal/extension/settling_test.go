package extension

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// folders makes the data folders of the extension notes, each by its name with a file
// that says which it was, and gives what is there now.
func folders(t *testing.T, names ...string) (lay layout.Layout, now func() string) {
	t.Helper()
	home := t.TempDir()
	lay = layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	for _, n := range names {
		dir := filepath.Join(lay.Extension("notes"), n)
		if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "was"), []byte(n), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	return lay, func() string {
		var out []string
		entries, _ := os.ReadDir(lay.Extension("notes"))
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			b, _ := os.ReadFile(filepath.Join(lay.Extension("notes"), e.Name(), "was"))
			out = append(out, e.Name()+"="+string(b))
		}
		return strings.Join(out, " ")
	}
}

// What an update or a --back of an earlier version left at each of its steps: neither
// the data nor the copy to go back to is lost, however often the settling is cut off.
func TestDataFoldersLeftByAChangeThatWasCutOffAreSettled(t *testing.T) {
	const data, prev, swap, fresh, old = "data", "data.prev", "data.swap", "data.prev.new", "data.prev.old"
	for name, c := range map[string]struct {
		there    []string
		switched bool // the record was written after the renames
		left     string
		want     string
		open     bool // it cannot be told
	}{
		"nothing was left":                {[]string{data, prev}, false, "", "data=data data.prev=data.prev", false},
		"--back, after its first rename":  {[]string{swap, prev}, false, LeftBefore, "data=data.swap data.prev=data.prev", false},
		"--back, after its second rename": {[]string{swap, data}, false, LeftBefore, "data=data.swap data.prev=data", false},
		"--back, something ran after it":  {[]string{swap, data, prev}, false, LeftBefore, "data=data data.prev=data.prev data.swap=data.swap", true},
		"update, the copy half made":      {[]string{data, prev, fresh}, false, LeftBefore, "data=data data.prev=data.prev", false},
		"update, the first copy ever":     {[]string{data, fresh}, false, LeftBefore, "data=data", false},
		"update, the old copy aside":      {[]string{data, fresh, old}, false, LeftBefore, "data=data data.prev=data.prev.old", false},
		"update, before the record":       {[]string{data, prev, old}, false, LeftBefore, "data=data data.prev=data.prev.old", false},
		"update, after the record":        {[]string{data, prev, old}, true, LeftSwitched, "data=data data.prev=data.prev", false},
	} {
		lay, now := folders(t, c.there...)
		record := clock.Real().Now().Add(-time.Hour)
		if c.switched {
			record = record.Add(2 * time.Hour)
		}
		if err := errors.Join(os.WriteFile(lay.ExtensionRecord("notes"), []byte("{}"), 0o600), os.Chtimes(lay.ExtensionRecord("notes"), record, record)); err != nil {
			t.Fatal(err)
		}
		left, err := LeftOf(lay, "notes")
		if err != nil || left != c.left {
			t.Errorf("%s: it left %q, want %q: %v", name, left, c.left, err)
		}
		if err := os.Remove(lay.ExtensionRecord("notes")); err != nil { // it went with the conversion
			t.Fatal(err)
		}
		x := Look(lay, manifest.ThisHost("1.0.0"), "notes", Row{Record: Record{Source: Source{Kind: FromFolder, Address: lay.Home}}, Unsettled: left})
		if rests := left != ""; rests && unsettledText(lay, "notes") == "" || x.Problem == "" {
			t.Errorf("%s: until then its problem is %q", name, x.Problem)
		}
		for range 2 { // done again it changes nothing
			done, err := SettleData(lay, "notes", left)
			if err != nil || done == c.open || now() != c.want {
				t.Errorf("%s: %v %v, there is %s, want %s", name, done, err, now(), c.want)
			}
		}
		if why := unsettledText(lay, "notes"); (why != "") != c.open || c.open && !strings.Contains(why, lay.Extension("notes")+"/data.swap") {
			t.Errorf("%s: %q", name, why)
		}
	}
}

// Going back never begins by deleting what a --back that was cut off set aside.
func TestGoingBackKeepsWhatACutOffOneLeft(t *testing.T) {
	lay, now := folders(t, "data.swap", "data.prev")
	if _, err := Back(lay, "notes", Record{Version: "2", Previous: "1"}, saves(lay, "notes")); err != nil || now() != "data=data.prev data.prev=data.swap" {
		t.Errorf("%v: %s", err, now())
	}
	lay, now = folders(t, "data", "data.swap", "data.prev")
	if _, err := Back(lay, "notes", Record{Version: "2", Previous: "1"}, saves(lay, "notes")); err == nil || !strings.Contains(err.Error(), "data.swap") || !strings.Contains(now(), "data.swap=data.swap") {
		t.Errorf("%v: %s", err, now())
	}
}

// A step refuses folders that are not in order: the warden settles them.
func TestNoStepWorksOnFoldersThatAreNotInOrder(t *testing.T) {
	lay, now := folders(t, "data", "data.prev.new", "data.prev.old")
	change(lay, "notes", func(r *Row) { r.Version, r.Previous, r.Unsettled = "2", "1", LeftBefore })
	was := now()
	r, _ := rowsOf(lay).Row("notes")
	s := Steps{Lay: lay, Rows: rowsOf(lay), Clock: clock.Real(), Host: manifest.ThisHost("1.0.0"), Out: &strings.Builder{}}
	if err := s.Update("notes", r.Record, &manifest.Manifest{}, r.Revision, nil); err == nil || !strings.Contains(err.Error(), "not in order") || now() != was {
		t.Errorf("%v: %s", err, now())
	}
}

// A removal keeps the data wherever a change that was cut off left it, and says where.
func TestARemovalKeepsDataThatWasSetAside(t *testing.T) {
	as := func(p string) string { return filepath.Base(p) }
	for _, c := range []struct {
		there     []string
		empty     bool // with an empty folder in the place of the data
		at, keeps string
	}{
		{[]string{"data.swap", "data.prev"}, false, "data.swap", "data.swap=data.swap"},
		{[]string{"data.swap", "data.prev"}, true, "data.swap", "data= data.swap=data.swap"},
		{[]string{"data", "data.swap"}, false, "data and data.swap", "data=data data.swap=data.swap"},
		{[]string{"data", "data.prev", "data.prev.new", "data.prev.old"}, false, "data", "data=data"},
	} {
		lay, now := folders(t, c.there...)
		if c.empty {
			if err := os.Mkdir(lay.ExtensionData("notes"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if at := DataAt(lay, "notes", as); at != c.at {
			t.Errorf("%q: its data is said to be in %s", c.there, at)
		}
		if err := Remove(lay, "notes"); err != nil || now() != c.keeps {
			t.Errorf("%q: %v, there is %s, want %s", c.there, err, now(), c.keeps)
		}
	}
}
