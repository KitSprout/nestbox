package extension

import (
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/layout"
)

// loopedData is an extension "x" whose data folder cannot be read (a link
// to itself), with a file in data.prev.
func loopedData(t *testing.T) layout.Layout {
	t.Helper()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	if err := os.MkdirAll(lay.ExtensionDataPrev("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lay.ExtensionDataPrev("x"), "kept"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(lay.ExtensionData("x"), lay.ExtensionData("x")); err != nil {
		t.Fatal(err)
	}
	return lay
}

func TestAnUpdateStopsWhenTheDataCannotBeRead(t *testing.T) {
	lay := loopedData(t)
	if _, err := Advance(lay, "x", Record{Version: "1.0.0"}, "1.1.0", "", saves(lay, "x")); err == nil {
		t.Fatal("advanced over data it could not read")
	}
	if _, err := os.Stat(filepath.Join(lay.ExtensionDataPrev("x"), "kept")); err != nil {
		t.Errorf("data.prev lost: %v", err)
	}
}

func TestDataThatCannotBeReadCountsAsKept(t *testing.T) {
	lay := loopedData(t)
	if !Data(lay, "x") {
		t.Error("data that cannot be read counted as none")
	}
	if err := Remove(lay, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(lay.ExtensionData("x")); err != nil {
		t.Errorf("the folder with the data went: %v", err)
	}
}
