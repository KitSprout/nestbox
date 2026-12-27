package claudecli

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/claudetext"
)

func TestTheRecordsOfTheOpenSessionsAreReadByTheirId(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "config [1]")
	put := func(name, text string, at time.Time) {
		p := filepath.Join(dir, "sessions", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	put("10.json", `{"sessionId":"a","status":"idle","messagingSocketPath":"/s/10"}`, now)
	put("9.json", `{"sessionId":"a","status":"busy","messagingSocketPath":"/s/9"}`, now.Add(-time.Hour))
	put("11.json", `not JSON`, now)
	got := OpenSessions(dir)
	if len(got) != 1 || got["a"] != (claudetext.OpenSession{ID: "a", Status: "idle", Socket: "/s/10"}) {
		t.Fatalf("%+v", got)
	}
	if n := len(OpenSessions(t.TempDir())); n != 0 {
		t.Fatalf("%d without a folder", n)
	}
}

func TestALineIsWrittenAsAPromptOfItsOwn(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "nbl") // a socket's path is short on macOS
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	got := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		s, _ := bufio.NewReader(c).ReadString('\n')
		got <- s
	}()
	if err := SendLine(context.Background(), socket, "a <line>"); err != nil {
		t.Fatal(err)
	}
	if s := <-got; s != `{"message":{"content":"a \u003cline\u003e","role":"user"},"type":"user"}`+"\n" {
		t.Fatalf("%q", s)
	}
	if SendLine(context.Background(), socket+"x", "a") == nil {
		t.Fatal("no error without a socket")
	}
}
