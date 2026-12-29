package app

import (
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/clock"
)

func TestAnAddressIsGivenToTheOpenerAsOneArgument(t *testing.T) {
	dir := t.TempDir()
	path, out := filepath.Join(dir, "opener"), filepath.Join(dir, "out")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '%s|' \"$#\" \"$1\" > "+out+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	const address = "http://127.0.0.1:1/?a=$(id)&b='x'"
	if err := opened(path, address, clock.Real()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); string(b) != "1|"+address+"|" {
		t.Errorf("it was given %s", b)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 3\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := opened(path, address, clock.Real()); err == nil {
		t.Error("an opener that failed opened it")
	}
	if err := opened(filepath.Join(dir, "none"), address, clock.Real()); err == nil {
		t.Error("one that is not there opened it")
	}
}
