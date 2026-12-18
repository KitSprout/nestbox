package api

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDialReachesAListeningSocketAndCarriesACall(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "nbapi")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var req Request
		if ReadMessage(c, &req) == nil {
			r, _ := Reply(map[string]string{"op": req.Op})
			WriteMessage(c, r)
		}
	}()
	conn, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	req, _ := NewRequest("status", "", nil)
	resp, err := Call(conn, req)
	if err != nil || !resp.OK {
		t.Fatalf("%+v %v", resp, err)
	}
}

func TestDialWithNoListenerSaysTheWardenIsNotAnswering(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "nbapi")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	_, err = Dial(context.Background(), filepath.Join(dir, "missing.sock"))
	if !errors.Is(err, ErrNoWarden) || !errors.Is(err, ErrNotSent) {
		t.Fatalf("got %v, want ErrNoWarden and ErrNotSent", err)
	}
}

func TestDialHonoursAnEndedContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Dial(ctx, "/tmp/nbapi-none.sock"); err == nil {
		t.Fatal("dial with an ended context succeeded")
	}
}

// A context whose deadline lies in the real past but has not ended (as one
// measured on a test's fake clock) still lets the connect through.
func TestDialIgnoresTheDeadlineOfAContextThatHasNotEnded(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "nbapi")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	conn, err := Dial(pastDeadline{context.Background()}, path)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

type pastDeadline struct{ context.Context }

func (pastDeadline) Deadline() (time.Time, bool) { return time.Unix(1, 0), true }
