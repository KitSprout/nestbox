package entryplace

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"nestbox/internal/layout"
)

func TestCheckPlaceRefusesWhatInstallWouldBreak(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	data := filepath.Join(home, "data")
	listed := filepath.Join(home, "work")
	file := filepath.Join(root, "file")
	for _, d := range []string{data, listed} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	lay := layout.Layout{Home: home, Data: data}
	cases := []struct {
		name, place, want string // want is "" when the place is accepted
	}{
		{"a new folder beside the data", filepath.Join(home, "entry"), ""},
		{"a folder not yet made below one that exists", filepath.Join(home, "a", "b"), ""},
		{"the data location", data, "data location"},
		{"inside the data location", filepath.Join(data, "x"), "data location"},
		{"containing the data location", home, "contain it"},
		{"a listed folder", listed, "is a listed folder"},
		{"inside a listed folder", filepath.Join(listed, "x"), "inside the listed folder"},
		{"a file", file, "not a folder"},
		{"below a file", filepath.Join(file, "x"), "cannot create or write"},
	}
	for _, c := range cases {
		err := CheckPlace(c.place, lay, []string{listed, home + "/"})
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want a refusal naming %q", c.name, err, c.want)
		}
	}
}

func TestOwnFilesAreWhatNestboxPutThere(t *testing.T) {
	cases := []struct {
		name string
		p    Place
		want []string
	}{
		{"both its own", Place{}, []string{ClaudeMDFile, SettingsFile}},
		{"the user's CLAUDE.md kept", Place{ClaudeMD: ClaudeMDKept}, []string{SettingsFile}},
		{"the CLAUDE.md overwritten", Place{ClaudeMD: ClaudeMDOverwritten}, []string{ClaudeMDFile, SettingsFile}},
		{"settings there before", Place{HadSettings: true}, []string{ClaudeMDFile}},
		{"neither", Place{ClaudeMD: ClaudeMDKept, HadSettings: true}, nil},
	}
	for _, c := range cases {
		if got := OwnFiles(c.p); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
