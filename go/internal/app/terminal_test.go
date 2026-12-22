package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/proc"
)

func TestARealTerminalIsBothInputAndOutputBeingTerminals(t *testing.T) {
	master, slave, err := proc.OpenPTY()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	plain, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if !realTerminal(slave, slave) {
		t.Error("a pseudo-terminal is not a real terminal")
	}
	if realTerminal(slave, plain) || realTerminal(plain, slave) || realTerminal(plain, plain) {
		t.Error("a file counts as a terminal")
	}
	if realTerminal(strings.NewReader(""), &bytes.Buffer{}) || realTerminal(slave, &bytes.Buffer{}) {
		t.Error("a buffer counts as a terminal")
	}
}
