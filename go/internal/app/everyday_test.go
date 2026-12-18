package app

import (
	"os"
	"path/filepath"
	"testing"
)

// nestbox help prints what its expected file holds word for word.
func TestHelpPrintsItsExpectedText(t *testing.T) {
	code, out, errOut := runCanned(t, cannedClient{}, "help")
	want, err := os.ReadFile(filepath.Join("testdata", "everyday", "help.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got := "$ nestbox help\n" + out + errOut; code != 0 || got != string(want) {
		t.Errorf("exit %d; the program prints\n%s\nthe expected file is\n%s", code, got, want)
	}
}

// Every event code the program declares has its short phrase, which the
// default status shows for it.
func TestEveryDeclaredEventCodeHasItsShortPhrase(t *testing.T) {
	n := 0
	for _, d := range programDecls() {
		for _, c := range d.Codes() {
			n++
			if c.Brief() == "" {
				t.Errorf("the event code %s declares no short phrase", c.Name())
			}
		}
	}
	if n < 40 {
		t.Errorf("only %d event codes are declared", n)
	}
}
