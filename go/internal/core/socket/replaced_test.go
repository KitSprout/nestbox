package socket

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// A warden can end late, when another one listens at the same path already:
// after its keeper was killed and started again, say.
func TestAServerThatClosesLeavesTheSocketOfTheOneThatReplacedIt(t *testing.T) {
	dir, err := os.MkdirTemp("", "nbsock")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "w.sock")
	listen := func() *Server {
		t.Helper()
		s, err := Listen(path, Options{})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	earlier, later := listen(), listen()
	for range 2 { // it is closed at the end of its context, and by its owner
		_ = earlier.Close()
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatalf("the later one cannot be reached once the earlier one closed: %v", err)
		}
		conn.Close()
	}
	if err := later.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("its own socket is left behind: %v", err)
	}
	// A file of another kind in its place is not its own either.
	s := listen()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("what was put in its place is gone: %v", err)
	}
}
