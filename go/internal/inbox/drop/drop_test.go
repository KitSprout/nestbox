package drop

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestARequestIsTakenOnceRenamedAndAnsweredBesideItself(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Disk [1]")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.json"), []byte(`{"session":"c1","body":"hi"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.json"), []byte(`not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Take(context.Background(), dir)
	if err != nil || len(got) != 1 || got[0].Session != "c1" || got[0].Body != "hi" {
		t.Fatalf("taken %+v %v", got, err)
	}
	if again, _ := Take(context.Background(), dir); len(again) != 0 {
		t.Fatalf("taken twice: %+v", again)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.done")); err != nil {
		t.Fatal(err)
	}
	got[0].Answer(map[string]string{"id": "x"})
	if b, err := os.ReadFile(filepath.Join(dir, "a.result")); err != nil || string(b) != `{"id":"x"}` {
		t.Fatalf("answer %q %v", b, err)
	}
}
