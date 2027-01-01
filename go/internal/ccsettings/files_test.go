package ccsettings

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/layout"
)

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func testLocator(t *testing.T) (Locator, string) {
	t.Helper()
	root := t.TempDir()
	return Locator{
		UserSettings: filepath.Join(root, "home", ".claude", "settings.json"),
		ManagedDir:   filepath.Join(root, "managed"),
		Entry:        filepath.Join(root, "data", "nestbox-entry"),
	}, root
}

func TestLocatorFromTheLayoutUsesTheConfigFolderAndThePlatformsManagedFolder(t *testing.T) {
	l, err := layout.New(layout.MacOS, "/Users/u", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	loc := NewLocator(l, "darwin")
	if loc.UserSettings != "/Users/u/.claude/settings.json" || loc.Entry != l.Entry {
		t.Fatalf("locator %+v", loc)
	}
	if loc.ManagedDir != "/Library/Application Support/ClaudeCode" {
		t.Fatalf("managed folder on macOS: %q", loc.ManagedDir)
	}
	if d := NewLocator(l, "linux").ManagedDir; d != "/etc/claude-code" {
		t.Fatalf("managed folder on Linux: %q", d)
	}
}

func TestFilesOfAFolderOutsideARepository(t *testing.T) {
	loc, root := testLocator(t)
	folder := filepath.Join(root, "work", "notes")
	mkdir(t, folder)
	set, err := loc.Files(folder)
	if err != nil {
		t.Fatal(err)
	}
	if set.Entry {
		t.Fatal("a listed folder taken for the entry")
	}
	if set.Shared.Path != filepath.Join(folder, ".claude", "settings.json") || set.Shared.Scope != Shared {
		t.Fatalf("shared file %+v", set.Shared)
	}
	if set.Local.Path != filepath.Join(folder, ".claude", "settings.local.json") || set.Local.Scope != Local {
		t.Fatalf("local file %+v", set.Local)
	}
	if set.User.Path != loc.UserSettings || set.User.Scope != User {
		t.Fatalf("user settings %+v", set.User)
	}
	if len(set.Managed) != 1 || set.Managed[0].Path != filepath.Join(loc.ManagedDir, "managed-settings.json") {
		t.Fatalf("managed files %+v", set.Managed)
	}
	if set.Service.Path != "" {
		t.Fatalf("service settings file set by Files: %+v", set.Service)
	}
}

func TestTheLocalFileOfAFolderInARepositoryIsAtTheRepositoryRoot(t *testing.T) {
	loc, root := testLocator(t)
	repo := filepath.Join(root, "repo")
	mkdir(t, filepath.Join(repo, ".git"))
	a := filepath.Join(repo, "apps", "a")
	b := filepath.Join(repo, "apps", "b")
	mkdir(t, a)
	mkdir(t, b)
	sa, err := loc.Files(a)
	if err != nil {
		t.Fatal(err)
	}
	sb, _ := loc.Files(b)
	want := filepath.Join(repo, ".claude", "settings.local.json")
	if sa.Local.Path != want || sb.Local.Path != want {
		t.Fatalf("local files %q and %q, want %q", sa.Local.Path, sb.Local.Path, want)
	}
	if sa.Shared.Path != filepath.Join(a, ".claude", "settings.json") {
		t.Fatalf("the shared file stays the folder's own: %q", sa.Shared.Path)
	}
	shared, err := loc.SharingLocal(want, []string{a, b, filepath.Join(root, "elsewhere")})
	if err != nil {
		t.Fatal(err)
	}
	if len(shared) != 2 || shared[0] != a || shared[1] != b {
		t.Fatalf("folders sharing the local file: %v", shared)
	}
}

func TestTheLocalFileOfAWorktreeIsInTheMainCheckout(t *testing.T) {
	loc, root := testLocator(t)
	main := filepath.Join(root, "main")
	gitdir := filepath.Join(main, ".git", "worktrees", "feature")
	mkdir(t, gitdir)
	writeFile(t, filepath.Join(gitdir, "commondir"), "../..\n")
	wt := filepath.Join(root, "wt", "feature")
	writeFile(t, filepath.Join(wt, ".git"), "gitdir: "+gitdir+"\n")
	set, err := loc.Files(filepath.Join(wt, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(main, ".claude", "settings.local.json"); set.Local.Path != want {
		t.Fatalf("local file %q, want %q", set.Local.Path, want)
	}
}

func TestASubmoduleIsItsOwnRepositoryRoot(t *testing.T) {
	loc, root := testLocator(t)
	super := filepath.Join(root, "super")
	mods := filepath.Join(super, ".git", "modules", "lib")
	mkdir(t, mods)
	lib := filepath.Join(super, "lib")
	writeFile(t, filepath.Join(lib, ".git"), "gitdir: ../.git/modules/lib\n")
	set, err := loc.Files(lib)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(lib, ".claude", "settings.local.json"); set.Local.Path != want {
		t.Fatalf("local file %q, want %q", set.Local.Path, want)
	}
}

func TestManagedDropInsFollowTheMainFileInNameOrder(t *testing.T) {
	loc, root := testLocator(t)
	writeFile(t, filepath.Join(loc.ManagedDir, "managed-settings.d", "20-b.json"), "{}")
	writeFile(t, filepath.Join(loc.ManagedDir, "managed-settings.d", "10-a.json"), "{}")
	writeFile(t, filepath.Join(loc.ManagedDir, "managed-settings.d", ".hidden.json"), "{}")
	writeFile(t, filepath.Join(loc.ManagedDir, "managed-settings.d", "notes.txt"), "")
	set, err := loc.Files(filepath.Join(root, "f"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range set.Managed {
		if f.Scope != Managed {
			t.Fatalf("scope %v", f.Scope)
		}
		got = append(got, filepath.Base(f.Path))
	}
	if len(got) != 3 || got[0] != "managed-settings.json" || got[1] != "10-a.json" || got[2] != "20-b.json" {
		t.Fatalf("managed files %v", got)
	}
}

// Claude Code merges managed-settings.json first and then each drop-in over
// it, so the last drop-in that sets a key decides.
func TestAManagedDropInCountsOverTheMainFileAndALaterOneOverAnEarlier(t *testing.T) {
	loc, root := testLocator(t)
	writeFile(t, filepath.Join(loc.ManagedDir, "managed-settings.json"), `{"model":"main","outputStyle":"main","language":"main"}`)
	writeFile(t, filepath.Join(loc.ManagedDir, "managed-settings.d", "10-a.json"), `{"model":"a","outputStyle":"a"}`)
	writeFile(t, filepath.Join(loc.ManagedDir, "managed-settings.d", "20-b.json"), `{"model":"b"}`)
	set, err := loc.Files(filepath.Join(root, "f"))
	if err != nil {
		t.Fatal(err)
	}
	e := ReadEffective(set, "")
	for key, want := range map[string]string{"model": `"b"`, "outputStyle": `"a"`, "language": `"main"`} {
		if s, ok := e.Setting(key); !ok || string(s.Value) != want {
			t.Errorf("%s is %s, want %s", key, s.Value, want)
		}
	}
}

func TestTheEntryDefaultsToItsSharedFileAndAFolderToItsLocalFile(t *testing.T) {
	loc, root := testLocator(t)
	entry, err := loc.Files(loc.Entry)
	if err != nil {
		t.Fatal(err)
	}
	if !entry.Entry {
		t.Fatal("the entry folder not recognised")
	}
	if f, err := entry.Target(0); err != nil || f.Path != filepath.Join(loc.Entry, ".claude", "settings.json") {
		t.Fatalf("entry default target %+v %v", f, err)
	}
	folder, _ := loc.Files(filepath.Join(root, "f"))
	if f, err := folder.Target(0); err != nil || f != folder.Local {
		t.Fatalf("folder default target %+v %v", f, err)
	}
	if f, err := folder.Target(Shared); err != nil || f != folder.Shared {
		t.Fatalf("named shared target %+v %v", f, err)
	}
	if f, err := folder.Target(User); err != nil || f != folder.User {
		t.Fatalf("user target %+v %v", f, err)
	}
	if _, err := folder.Target(Managed); !errors.Is(err, ErrManaged) {
		t.Fatalf("managed target: %v", err)
	}
	if _, err := folder.Target(Service); !errors.Is(err, ErrNotTarget) {
		t.Fatalf("service settings file target: %v", err)
	}
}

func TestOrderedListsTheFilesByPrecedenceHighestFirst(t *testing.T) {
	loc, root := testLocator(t)
	set, _ := loc.Files(filepath.Join(root, "f"))
	set.Service = File{Scope: Service, Path: filepath.Join(root, "service.json")}
	var scopes []Scope
	for _, f := range set.Ordered() {
		scopes = append(scopes, f.Scope)
	}
	want := []Scope{Managed, Service, Local, Shared, User}
	if len(scopes) != len(want) {
		t.Fatalf("scopes %v", scopes)
	}
	for i := range want {
		if scopes[i] != want[i] {
			t.Fatalf("scopes %v, want %v", scopes, want)
		}
	}
}

func TestFilesRefusesARelativeFolder(t *testing.T) {
	loc, _ := testLocator(t)
	if _, err := loc.Files("rel/folder"); err == nil {
		t.Fatal("a relative folder accepted")
	}
}

func TestAWorktreeOfABareRepositoryIsItsOwnRepositoryRoot(t *testing.T) {
	loc, root := testLocator(t)
	bare := filepath.Join(root, "project.git")
	gitdir := filepath.Join(bare, "worktrees", "feature")
	mkdir(t, gitdir)
	writeFile(t, filepath.Join(gitdir, "commondir"), "../..\n")
	wt := filepath.Join(root, "wt", "feature")
	writeFile(t, filepath.Join(wt, ".git"), "gitdir: "+gitdir+"\n")
	set, err := loc.Files(filepath.Join(wt, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	// A bare repository has no main checkout to hold the local file.
	if want := filepath.Join(wt, ".claude", "settings.local.json"); set.Local.Path != want {
		t.Fatalf("local file %q, want %q", set.Local.Path, want)
	}
}

func TestAFolderBelowARepositoryRootAlsoReadsItsOwnLocalFile(t *testing.T) {
	loc, root := testLocator(t)
	repo := filepath.Join(root, "repo")
	mkdir(t, filepath.Join(repo, ".git"))
	sub := filepath.Join(repo, "apps", "a")
	mkdir(t, sub)
	set, err := loc.Files(sub)
	if err != nil {
		t.Fatal(err)
	}
	want := File{Scope: Local, Path: filepath.Join(sub, ".claude", "settings.local.json")}
	if set.OwnLocal != want {
		t.Fatalf("the folder's own local file %+v, want %+v", set.OwnLocal, want)
	}
	if set.Local.Path != filepath.Join(repo, ".claude", "settings.local.json") {
		t.Fatalf("the write target stays the root's local file: %q", set.Local.Path)
	}
	var paths []string
	for _, f := range set.Ordered() {
		paths = append(paths, f.Path)
	}
	own, rootLocal := indexOf(paths, want.Path), indexOf(paths, set.Local.Path)
	// Claude Code merges the two as one level and reads the root's file
	// after the folder's own, so on the same key the root's value wins.
	if own < 0 || rootLocal < 0 || rootLocal > own {
		t.Fatalf("the root's local file must rank above the folder's own: %v", paths)
	}
	atRoot, _ := loc.Files(repo)
	if atRoot.OwnLocal != (File{}) {
		t.Fatalf("a folder at the root has one local file: %+v", atRoot.OwnLocal)
	}
}

func indexOf(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}

func TestTheRepositoryRootsLocalValueWinsOverTheFoldersOwnLocalFile(t *testing.T) {
	loc, root := testLocator(t)
	repo := filepath.Join(root, "repo")
	mkdir(t, filepath.Join(repo, ".git"))
	sub := filepath.Join(repo, "sub")
	for dir, text := range map[string]string{
		repo: `{"env":{"WIN":"root","ROOTONLY":"r"}}`,
		sub:  `{"env":{"WIN":"sub","SUBONLY":"s"}}`,
	} {
		mkdir(t, filepath.Join(dir, ".claude"))
		if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.local.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	set, err := loc.Files(sub)
	if err != nil {
		t.Fatal(err)
	}
	e := ReadEffective(set, "")
	for path, want := range map[string]string{"env.WIN": `"root"`, "env.ROOTONLY": `"r"`, "env.SUBONLY": `"s"`} {
		if s, ok := e.Setting(path); !ok || string(s.Value) != want {
			t.Errorf("%s = %+v, want %s", path, s, want)
		}
	}
	// A folder setting is written to the root's file, where it takes effect.
	if f, err := set.Target(0); err != nil || f.Path != set.Local.Path {
		t.Errorf("write target %+v, %v; want the root's local file", f, err)
	}
}
