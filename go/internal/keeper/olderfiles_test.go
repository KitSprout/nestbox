package keeper

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/layout"
)

// Of the services' former folders only what nestbox made goes, and nothing is
// reached through a link.
func TestOnlyWhatNestboxMadeGoesOfTheFormerServiceFiles(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	root, away := l.OlderServiceFiles(), t.TempDir()
	at := func(p ...string) string { return filepath.Join(append([]string{root}, p...)...) }
	if err := errors.Join(putFile(at("web", "settings.json"), "{}"), putFile(at("web", "settings.next.json"), "{}"),
		putFile(at("web", "settings.prev.json"), "{}"), putFile(at("web", ".settings.json.tmp-12"), "{"),
		putFile(at("docs", "settings.json"), "{}"), putFile(at("docs", "mine.txt"), "mine"),
		putFile(at("docs", "settings.json.bak"), "mine"), putFile(at("notes.txt"), "mine"),
		putFile(filepath.Join(away, "settings.json"), "mine"),
		os.Symlink(away, at("linked")), os.Mkdir(at("lab"), 0o700),
		os.Symlink(filepath.Join(away, "settings.json"), at("lab", "settings.json"))); err != nil {
		t.Fatal(err)
	}
	if err := dropOlderServiceFiles(l); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{at("web"): false, at("docs", "settings.json"): false, at("docs", "mine.txt"): true,
		at("docs", "settings.json.bak"): true, at("notes.txt"): true, at("linked"): true, at("lab", "settings.json"): true,
		filepath.Join(away, "settings.json"): true} {
		if _, err := os.Lstat(path); (err == nil) != want {
			t.Errorf("%s: %v, want it there: %v", path, err, want)
		}
	}
}

func TestAFormerFolderThatIsALinkIsLeftAlone(t *testing.T) {
	t.Parallel()
	for name, linked := range map[string]func(l layout.Layout) string{
		"itself":           layout.Layout.OlderServiceFiles,
		"the one it is in": func(l layout.Layout) string { return filepath.Dir(l.OlderServiceFiles()) },
	} {
		l, away := newLayout(t), t.TempDir()
		link := linked(l)
		rel, err := filepath.Rel(link, filepath.Join(l.OlderServiceFiles(), "web", "settings.json"))
		if err != nil {
			t.Fatal(err)
		}
		there := filepath.Join(away, rel)
		if err := errors.Join(putFile(there, "{}"), os.RemoveAll(link), os.MkdirAll(filepath.Dir(link), 0o700), os.Symlink(away, link)); err != nil {
			t.Fatal(err)
		}
		if err := dropOlderServiceFiles(l); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(there); err != nil {
			t.Errorf("%s: deleted through the link: %v", name, err)
		}
		if _, err := os.Lstat(link); err != nil {
			t.Errorf("%s: the link is gone", name)
		}
	}
}
