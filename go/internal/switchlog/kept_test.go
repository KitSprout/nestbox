package switchlog

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"nestbox/internal/layout"
)

func TestTheVersionsThatASwitchAndTheSetsNameAreKept(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	lay, err := layout.New(layout.Linux, home, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(lay.DBBackups(), 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 3, 2, 14, 10, 7, 0, time.UTC)
	names := func(want ...string) {
		t.Helper()
		k, err := KeptVersions(lay)
		got := append(slices.Sorted(maps.Keys(k.Nestbox)), slices.Sorted(maps.Keys(k.ClaudeCode))...)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("kept %q, %v; want %q", got, err, want)
		}
	}
	names()

	j := &Journal{ID: "sw-1", Caller: CallerUpdate, Kind: KindConversion, From: "0.4.1", To: "0.6.0", ByWay: []string{"0.5.0"},
		Claude: &Claude{From: "2.1.340", To: "2.1.400"}}
	j.Begin(StageBackup, now)
	if err := Write(lay.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
	names("0.4.1", "0.5.0", "0.6.0", "2.1.340", "2.1.400")

	j.End(OutcomeDone, "", "", now)
	if err := Write(lay.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
	names()

	set := lay.BackupSet(NewSet(now, "0.4.1"))
	if err := os.MkdirAll(set, 0o700); err != nil {
		t.Fatal(err)
	}
	names() // without its list it is no set
	if err := WriteList(set, &List{ID: NewSet(now, "0.4.1"), Versions: Versions{Nestbox: "0.4.1", ClaudeCode: "2.1.340"}}); err != nil {
		t.Fatal(err)
	}
	names("0.4.1", "2.1.340")

	// A set whose list is damaged names the version it was made beside, and
	// stops nothing for good.
	damaged := lay.BackupSet(NewSet(now.Add(-time.Hour), "0.3.0"))
	if err := os.MkdirAll(damaged, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(damaged, listName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	names("0.3.0", "0.4.1", "2.1.340")
	if k, _ := KeptVersions(lay); k.Unread == nil {
		t.Error("nothing says that a set could not be read")
	}

	if err := os.WriteFile(lay.SwitchJournal(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := KeptVersions(lay); err == nil {
		t.Error("a journal that cannot be read names nothing, and nothing says so")
	}
}
