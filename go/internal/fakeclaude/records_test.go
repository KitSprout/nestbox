package fakeclaude

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecordsComeOldestRunFirstWhateverTheFileNames(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// The run of process 9 came first; as text its file name sorts after
	// the one of process 10.
	write := func(name, body string, at time.Time) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	first := time.Unix(1_700_000_000, 0)
	write("service-9.json", `{"pid":9}`, first)
	write("service-10.json", `{"pid":10}`, first.Add(time.Second))

	got := Records(t, dir)
	if len(got) != 2 || got[0].PID != 9 || got[1].PID != 10 {
		t.Fatalf("records in order %+v, want the run of process 9 before the run of process 10", got)
	}
}
