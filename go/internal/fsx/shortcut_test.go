package fsx

import (
	"os"
	"path/filepath"
	"testing"
)

func TestShortcutStates(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin", "nestbox")
	sc := filepath.Join(dir, "sc")
	if got := ShortcutState("", bin); got != ShortcutNone {
		t.Errorf("no path: %q", got)
	}
	if got := ShortcutState(sc, bin); got != ShortcutMissing {
		t.Errorf("nothing there: %q", got)
	}
	if err := os.Symlink("bin/nestbox", sc); err != nil {
		t.Fatal(err)
	}
	if got := ShortcutState(sc, bin); got != ShortcutOurs {
		t.Errorf("a relative link to the executable link: %q", got)
	}
}

func TestAnotherFileOrLinkOfTheShortcutNameIsTaken(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin", "nestbox")
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ShortcutState(file, bin); got != ShortcutTaken {
		t.Errorf("a file: %q", got)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink("/elsewhere", link); err != nil {
		t.Fatal(err)
	}
	if got := ShortcutState(link, bin); got != ShortcutTaken {
		t.Errorf("another link: %q", got)
	}
}
