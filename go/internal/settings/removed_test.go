package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/layout"
)

const removedList = `schema = 2

# not for others
[[folder]]
short = "secret"
path = "/work/secret"

[folder.backup]
exclude = true

[[folder]]
short = "secret-2"
path = "/work/web"
`

func TestARemovedFoldersEntryIsReadAsItWasLast(t *testing.T) {
	l := layout.Layout{Data: t.TempDir()}
	exclude := Bool("folder.backup.exclude", false, decl.Folder)
	at := time.Date(2027, 3, 2, 14, 0, 0, 0, time.UTC)
	read := func(short string) string {
		t.Helper()
		s, err := RemovedFolder(l, short)
		switch {
		case err != nil:
			return "error"
		case s == nil:
			return "nothing"
		case exclude.For(s, short):
			return "excluded"
		}
		return "not excluded"
	}
	save := func(short, entry string, at time.Time) {
		t.Helper()
		if err := SaveRemoved(l, short, []byte(entry), at); err != nil {
			t.Fatal(err)
		}
	}
	entry := string(FolderText([]byte(removedList), "secret"))
	if !strings.HasPrefix(entry, "# not for others\n[[folder]]\n") || !strings.HasSuffix(entry, "exclude = true\n") {
		t.Fatalf("the entry:\n%s", entry)
	}
	if got := read("secret"); got != "nothing" {
		t.Errorf("before a removal: %s", got)
	}
	// The other folder's name begins as this one's does.
	save("secret-2", "[[folder]]\nshort = \"secret-2\"\npath = \"/work/web\"\n", at.Add(time.Hour))
	if got := read("secret"); got != "nothing" {
		t.Errorf("by another's entry: %s", got)
	}
	save("secret", entry, at)
	save("secret", entry, at.Add(time.Minute))
	if files, _ := filepath.Glob(filepath.Join(l.Removed(), "secret-2027*")); len(files) != 1 {
		t.Errorf("one entry was kept as %v", files)
	}
	if got := read("secret") + ", " + read("secret-2"); got != "excluded, not excluded" {
		t.Errorf("read: %s", got)
	}
	save("secret", strings.Replace(entry, "true", "false", 1), at.Add(2*time.Minute))
	if got := read("secret"); got != "not excluded" {
		t.Errorf("the newest: %s", got)
	}
	save("secret", "[[folder]\n", at.Add(3*time.Minute))
	if got := read("secret"); got != "error" {
		t.Errorf("one that does not read: %s", got)
	}
}

// What version 0.4.1 kept of a folder that another follows on the list is the entry
// turned round; its file is as that version wrote it.
func TestAnEntryThatAnEarlierVersionKeptTurnedRoundIsRead(t *testing.T) {
	for name, text := range map[string]string{
		"another follows": `ecret"
path = "/work/secret"

[folder.backup]
exclude = true

[[folder]]
short = "s`,
		"another follows with a comment as this one's": `ecret"
path = "/work/secret"
[folder.backup]
exclude = true

# mine
[[folder]]
short = "s`,
		"another follows with a comment after its header": "short = \"secret\"\npath = \"/work/secret\"\n\n[folder.backup]\nexclude = true\n\n[[folder]]",
		"the last on the list":                            "[[folder]]\nshort = \"secret\"\npath = \"/work/secret\"\n\n[folder.backup]\nexclude = true\n",
	} {
		l := layout.Layout{Data: t.TempDir()}
		if err := os.MkdirAll(l.Removed(), 0o700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(l.Removed(), "secret-20270101T000000Z.toml")
		if err := os.WriteFile(file, []byte("# the entry of folder secret as it was when the folder was removed\n"+text), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := RemovedFolder(l, "secret")
		if err != nil || s == nil || !Bool("folder.backup.exclude", false, decl.Folder).For(s, "secret") {
			t.Errorf("%s: %v %v", name, s, err)
		}
	}
}
