package core_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/core/settingsfile"
	"nestbox/internal/coretest"
	"nestbox/internal/settings"
)

// copies is a settings keeper that holds the confirmed copies in memory.
type copies map[settings.File][]byte

func (c copies) Confirmed(f settings.File) ([]byte, bool) { b, ok := c[f]; return b, ok }
func (c copies) Written(f settings.File, b []byte)        { c[f] = b }

func appendLine(line string) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) { return append(src, []byte(line+"\n")...), nil }
}

func TestAModuleWriteKeepsAnUnconfirmedDirectEditOutOfForce(t *testing.T) {
	t.Parallel()
	m := &testModule{name: "m"}
	h := coretest.New(t, coretest.Options{}, m)
	path := h.Layout.FolderSettings()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	confirmed := "schema = 2\n"
	edited := confirmed + "\n[[folder]]\nshort = \"hand\"\npath = \"/srv/hand\"\n"
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	k := copies{settings.FoldersFile: []byte(confirmed)}
	m.c.SettingsFiles().Keep(k)
	if set, err := m.c.SettingsFiles().Reload(); err != nil || set.HasFolder("hand") {
		t.Fatalf("a reload took up the unconfirmed edit (err %v)", err)
	}
	set, err := m.c.SettingsFiles().Edit(settings.FoldersFile, appendLine("\n[[folder]]\nshort = \"web\"\npath = \"/srv/web\""))
	if err != nil {
		t.Fatal(err)
	}
	if !set.HasFolder("web") || set.HasFolder("hand") {
		t.Fatalf("in force: %v", set.Folders())
	}
	disk, _ := os.ReadFile(path)
	if !strings.Contains(string(disk), "hand") || !strings.Contains(string(disk), "web") {
		t.Fatalf("the file lost an edit:\n%s", disk)
	}
	if c := string(k[settings.FoldersFile]); strings.Contains(c, "hand") || !strings.Contains(c, "web") {
		t.Fatalf("the confirmed copy:\n%s", c)
	}
	if m.c.SettingsFiles().Registry() == nil {
		t.Fatal("no registry")
	}
}

func TestAModuleWriteThatBreaksTheFileIsRefused(t *testing.T) {
	t.Parallel()
	m := &testModule{name: "m"}
	coretest.New(t, coretest.Options{}, m)
	if _, err := m.c.SettingsFiles().Edit(settings.HostFile, appendLine("not = [toml")); err == nil {
		t.Fatal("a broken file was written")
	}
	var _ settingsfile.Keeper = copies{}
}
