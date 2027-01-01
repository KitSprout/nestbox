package folders_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/folders"
)

func TestEachRefusedFolderIsRefusedWithItsReason(t *testing.T) {
	w := newWorld(t)
	lay := w.h.Layout
	web := w.add(w.dir("web"), "")
	if web != "web" {
		t.Fatalf("short %q", web)
	}
	inner := w.dir("web", "sub")
	w.served[w.dir("busy")] = true
	cases := []struct{ name, path, code string }{
		{"the file system root", "/", "root_folder"},
		{"the config folder", lay.ConfigDir, "config_folder"},
		{"the data location", lay.Data, "data_location"},
		{"inside the data location", filepath.Join(lay.Data, "config"), "data_location"},
		{"the entry's working folder", lay.Entry, "entry_folder"},
		{"a folder containing the data location", filepath.Dir(lay.Data), "contains_data"},
		{"a folder already listed", filepath.Join(w.projects, "web"), "already_listed"},
		{"a folder already served", filepath.Join(w.projects, "busy"), "already_served"},
		{"a path that does not exist", filepath.Join(w.projects, "nowhere"), "path_missing"},
	}
	os.MkdirAll(lay.ConfigDir, 0o755)
	for _, c := range cases {
		_, r := w.propose(folders.KindAdd, folders.AddContent{Path: c.path})
		if got := w.errCode(r); got != c.code {
			t.Errorf("%s: refused as %q, want %q (%s)", c.name, got, c.code, r.Error.Message)
		}
	}
	// Listed folders may contain one another.
	if _, r := w.propose(folders.KindAdd, folders.AddContent{Path: inner}); !r.OK {
		t.Errorf("a folder inside a listed folder was refused: %+v", r.Error)
	}
	if n := len(w.h.EventsOf("change_refused")); n != 0 {
		t.Errorf("%d refusals of a person's own request were recorded, want none", n)
	}
}

// macOS takes a letter with an accent for the same name in both ways of writing
// it: as one character, and as the letter with the accent behind it.
func TestAFolderSpelledInAnotherWayIsListedOnce(t *testing.T) {
	w := newWorld(t)
	short := w.add(w.dir("cafe\u0301"), "")
	other := filepath.Join(w.projects, "caf\u00e9")
	if _, err := os.Stat(other); err != nil {
		t.Skip("the file system tells the two apart")
	}
	if _, r := w.propose(folders.KindAdd, folders.AddContent{Path: other}); w.errCode(r) != "already_listed" {
		t.Errorf("listed twice: %+v", r)
	}
	for _, at := range []string{other, filepath.Join(w.projects, "cafe\u0301")} {
		if got := core.FolderAt(w.c, at); got != short {
			t.Errorf("%q is taken for the folder %q", at, got)
		}
	}
}

//gate:slow ten confirmed changes in a row on one warden, each written and fsynced to disk
func TestShortNamesAreCheckedSuggestedNeverReusedAndACancelledAddReleasesItsName(t *testing.T) {
	w := newWorld(t)
	w.add(w.dir("web"), "")
	for _, bad := range []string{"entry", "web", "Not OK", "averyveryverylongnamethatdoesnotfit"} {
		_, r := w.propose(folders.KindAdd, folders.AddContent{Path: w.dir("api"), Folder: bad})
		if got := w.errCode(r); got != "bad_short" || !strings.Contains(r.Error.Message, "The first usable name is") {
			t.Errorf("%q: %s %q", bad, got, r.Error.Message)
		}
	}
	if s := w.add(w.dir("api"), "interface"); s != "interface" {
		t.Errorf("short %q", s)
	}
	a, b := w.dir("one", "app"), w.dir("two", "app")
	if s := w.add(a, ""); s != "app" {
		t.Fatalf("first %q", s)
	}
	// A pending add holds its name; rejecting it gives the name back.
	p, _ := w.propose(folders.KindAdd, folders.AddContent{Path: b})
	if s := w.shortOf(p.ID); s != "app-2" {
		t.Fatalf("second %q", s)
	}
	if r := w.h.Call(coretestTerminal(), true, "changes_reject", map[string]string{"id": p.ID}); !r.OK {
		t.Fatalf("reject: %+v", r.Error)
	}
	if s := w.add(b, ""); s != "app-2" {
		t.Fatalf("the cancelled add's name was not released: %q", s)
	}
	// Asking twice for one path: the newer proposal replaces the older, whose name is released.
	c := w.dir("c")
	first, _ := w.propose(folders.KindAdd, folders.AddContent{Path: c})
	second, _ := w.propose(folders.KindAdd, folders.AddContent{Path: c})
	if w.state(first.ID) != "superseded" || w.shortOf(second.ID) != "c-2" {
		t.Fatalf("first %s, second %q", w.state(first.ID), w.shortOf(second.ID))
	}
	w.confirm(second)
	if s := w.add(w.dir("other", "c"), ""); s != "c" {
		t.Fatalf("the superseded add's name was not released: %q", s)
	}
	// A removed folder's name is retired for good.
	w.do(folders.KindRemove, folders.RemoveContent{Folder: "app-2"})
	if s := w.add(b, ""); s != "app-3" {
		t.Fatalf("a retired name was issued again: %q", s)
	}
}

func TestARefusalNamesWhatToDoNext(t *testing.T) {
	w := newWorld(t)
	_, r := w.propose(folders.KindState, folders.StateContent{Folder: "nosuch", State: "disabled"})
	if got := w.errCode(r); got != "not_found" || r.Error.Message != api.NoFolder("nosuch") ||
		!strings.Contains(r.Error.Message, "run 'nestbox status' to list folders") {
		t.Errorf("disable of an unknown folder: %q", r.Error.Message)
	}
	_, r = w.propose(folders.KindAdd, folders.AddContent{Path: filepath.Join(w.projects, "nowhere")})
	if !strings.Contains(r.Error.Message, "give an existing folder") {
		t.Errorf("add of a missing path: %q", r.Error.Message)
	}
}
