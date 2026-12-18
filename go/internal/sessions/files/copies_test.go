package files

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestATranscriptCopyUnchangedSinceTheLastScanIsNotReadAgain(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bridge-transcript-cse_a.jsonl")
	write := func(body string, mod time.Time) {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	mod := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	running := `{"type":"user"}` + "\n" + `{"type":"system"}` + "\n"
	ended := `{"type":"user"}` + "\n" + `{"type":"result"}` + "\n"
	c := Copies{}
	write(running, mod)
	if tr, _, _ := c.Turns(p); tr.Ended() {
		t.Fatal("a running turn read as ended")
	}
	// Same size and time: the earlier read stands.
	write(ended, mod)
	if tr, _, _ := c.Turns(p); tr.Ended() {
		t.Fatal("an unchanged copy was read again")
	}
	write(ended, mod.Add(time.Second))
	if tr, _, _ := c.Turns(p); !tr.Ended() {
		t.Fatal("a changed copy was not read again")
	}
	c.Prune()
	c.Prune()
	if len(c) != 0 {
		t.Fatal("a copy no longer read is kept")
	}
}
