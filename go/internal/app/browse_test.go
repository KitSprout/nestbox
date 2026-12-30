package app

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
)

func TestAnAddressIsGivenToTheOpenerAsOneArgument(t *testing.T) {
	dir, still := t.TempDir(), clocktest.New(coretest.Start) // so the wait ends with the opener alone
	path, out := filepath.Join(dir, "opener"), filepath.Join(dir, "out")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '%s|' \"$#\" \"$1\" > "+out+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	const address = "http://127.0.0.1:1/?a=$(id)&b='x'"
	if err := opened(path, address, still); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); string(b) != "1|"+address+"|" {
		t.Errorf("it was given %s", b)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 3\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := opened(path, address, still); err == nil {
		t.Error("an opener that failed opened it")
	}
	if err := opened(filepath.Join(dir, "none"), address, still); err == nil {
		t.Error("one that is not there opened it")
	}
}

// An opener that is the browser itself goes on: after a while the address counts as opened.
func TestAnOpenerThatGoesOnIsNotWaitedFor(t *testing.T) {
	dir := t.TempDir()
	pipe := func(name string) (string, *os.File) { // open both ways, so that nobody waits for the other end
		path := filepath.Join(dir, name)
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return path, f
	}
	goOn, end := pipe("end")
	gone, ended := pipe("ended")
	path := filepath.Join(dir, "opener")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nread -r x <"+goOn+"\necho gone >"+gone+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	clk := clocktest.New(coretest.Start)
	done := make(chan error, 1)
	go func() { done <- opened(path, "http://127.0.0.1:1/", clk) }()
	clk.BlockUntil(1)
	clk.Advance(browseWait - 1)
	select {
	case err := <-done:
		t.Errorf("not waited for to the end: %v", err)
	default:
		clk.Advance(1)
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if _, err := end.WriteString("\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := ended.Read(make([]byte, 5)); err != nil { // it leaves nothing behind
		t.Fatal(err)
	}
}
