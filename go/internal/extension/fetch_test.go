package extension

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// gitEnv is an environment in which git reads no configuration of the
// user's.
func gitEnv(home string) []string {
	return []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}
}

// gitRepo makes a repository in dir that tags each version of an
// extension; files are written before each tag, name to content.
func gitRepo(t *testing.T, dir string, versions ...map[string]string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = dir, gitEnv(dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	git("init", "--quiet")
	for _, files := range versions {
		for name, text := range files {
			if name == "tag" {
				continue
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		git("add", "--all")
		git("commit", "--quiet", "--allow-empty", "-m", "a version")
		if files["tag"] != "" {
			git("tag", files["tag"])
		}
	}
}

func manifestOf(version string) string {
	return `{"interface": 1, "name": "fetched", "version": "` + version + `", "brief": "b",
		"commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["./go"]}]}`
}

func TestTheHighestVersionTagIsFetchedWithoutItsHistory(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := filepath.Join(home, "repo")
	gitRepo(t, repo,
		map[string]string{manifest.File: manifestOf("1.2.0"), "go": "#!/bin/sh\n", "tag": "v1.2.0"},
		map[string]string{manifest.File: manifestOf("1.10.0"), "tag": "v1.10.0"},
		map[string]string{manifest.File: manifestOf("1.9.0"), "tag": "v1.9.0"},
		map[string]string{manifest.File: manifestOf("3.0"), "tag": "v3.0"},
		map[string]string{"tag": "latest"})
	g := Git{Env: gitEnv(home)}
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	f, rep := g.Get(lay, "file://"+repo, "", manifest.ThisHost("0.3.0"))
	if f == nil || !rep.OK() || f.Version != "1.10.0" || rep.Manifest.Version != "1.10.0" {
		t.Fatalf("got %+v %+v", f, rep)
	}
	if _, err := os.Stat(filepath.Join(f.Dir, ".git")); !os.IsNotExist(err) {
		t.Errorf("its history was kept: %v", err)
	}
	if err := f.Place(lay, "fetched"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(lay.ExtensionVersion("fetched", "1.10.0"), "go")); err != nil {
		t.Errorf("not placed: %v", err)
	}
	if entries, _ := os.ReadDir(lay.Extensions()); len(entries) != 1 {
		t.Errorf("something is left beside it: %v", entries)
	}

	// A version asked for by name; one whose manifest says another.
	if f, rep := g.Get(lay, "file://"+repo, "1.9.0", manifest.ThisHost("0.3.0")); f == nil || !rep.OK() {
		t.Errorf("1.9.0: %+v", rep)
	} else {
		f.Discard()
	}
	gitRepo(t, filepath.Join(home, "wrong"), map[string]string{manifest.File: manifestOf("1.0.0"), "go": "#!/bin/sh\n", "tag": "v1.0.1"})
	f, rep = g.Get(lay, "file://"+filepath.Join(home, "wrong"), "", manifest.ThisHost("0.3.0"))
	if f == nil || rep.OK() || rep.Problems[0] != "its manifest says version 1.0.0, its tag v1.0.1" {
		t.Errorf("a tag and a manifest that differ: %+v", rep)
	}
	if f != nil {
		f.Discard()
	}
}

func TestWhatCannotBeFetchedIsSaid(t *testing.T) {
	home := t.TempDir()
	// A git that names the address it could not reach, token and all.
	git := filepath.Join(home, "git")
	if err := os.WriteFile(git, []byte("#!/bin/sh\necho \"fatal: unable to access '$5': not found\" >&2\nexit 128\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Parallel() // once the program is written, see script
	gitRepo(t, filepath.Join(home, "untagged"), map[string]string{manifest.File: manifestOf("1.0.0"), "tag": "v1"})
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	g := Git{Env: gitEnv(home)}
	address := "file://" + filepath.Join(home, "untagged")
	if _, rep := g.Get(lay, address, "", manifest.ThisHost("0.3.0")); len(rep.Problems) != 1 ||
		rep.Problems[0] != address+" has no tag that names a version, as v1.0.0" {
		t.Errorf("no version tag: %+v", rep)
	}
	if _, rep := g.Get(lay, "file://"+filepath.Join(home, "none"), "", manifest.ThisHost("0.3.0")); len(rep.Problems) != 1 ||
		!strings.HasPrefix(rep.Problems[0], "git ls-remote failed: ") {
		t.Errorf("no repository: %+v", rep)
	}
	g.LookPath = func(string) (string, error) { return git, nil }
	if _, rep := g.Get(lay, "https://tok@example.com/you/nestbox-x", "", manifest.ThisHost("0.3.0")); len(rep.Problems) != 1 ||
		strings.Contains(rep.Problems[0], "tok") || !strings.Contains(rep.Problems[0], "https://example.com/you/nestbox-x") {
		t.Errorf("the token is shown: %+v", rep)
	}
	g.LookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	if _, err := g.Latest(t.Context(), address); !errors.Is(err, ErrNoGit) {
		t.Errorf("without git: %v", err)
	}
	if entries, _ := os.ReadDir(lay.Extensions()); len(entries) != 0 {
		t.Errorf("something is left: %v", entries)
	}
}

func TestAnUpdateKeepsOnePreviousVersionAndItsData(t *testing.T) {
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string { b, _ := os.ReadFile(path); return string(b) }
	for _, v := range []string{"1.0.0", "1.1.0", "1.2.0"} {
		write(filepath.Join(lay.ExtensionVersion("xx", v), manifest.File), v)
	}
	rec := Record{Source: Source{Kind: FromGit, Address: "a"}, Version: "1.0.0"}
	write(filepath.Join(lay.ExtensionData("xx"), "n"), "one")
	rec, err := Advance(lay, "xx", rec, "1.1.0", "uv")
	if err != nil || rec.Version != "1.1.0" || rec.Previous != "1.0.0" || rec.Environment != "uv" || read(filepath.Join(lay.ExtensionDataPrev("xx"), "n")) != "one" {
		t.Fatalf("advance: %+v %v", rec, err)
	}
	write(filepath.Join(lay.ExtensionData("xx"), "n"), "two")
	if rec, err = Advance(lay, "xx", rec, "1.2.0", "pip"); err != nil || rec.Previous != "1.1.0" || rec.PreviousEnvironment != "uv" || read(filepath.Join(lay.ExtensionDataPrev("xx"), "n")) != "two" {
		t.Fatalf("advance again: %+v %v", rec, err)
	}
	if _, err := os.Stat(lay.ExtensionVersion("xx", "1.0.0")); !os.IsNotExist(err) {
		t.Errorf("the version before the previous one stays: %v", err)
	}
	write(filepath.Join(lay.ExtensionData("xx"), "n"), "three")
	if rec, err = Back(lay, "xx", rec); err != nil || rec.Version != "1.1.0" || rec.Previous != "1.2.0" ||
		rec.Environment != "uv" || rec.PreviousEnvironment != "pip" ||
		read(filepath.Join(lay.ExtensionData("xx"), "n")) != "two" || read(filepath.Join(lay.ExtensionDataPrev("xx"), "n")) != "three" {
		t.Fatalf("back: %+v %v", rec, err)
	}
	if rec, err = Back(lay, "xx", rec); err != nil || rec.Version != "1.2.0" || read(filepath.Join(lay.ExtensionData("xx"), "n")) != "three" {
		t.Errorf("back again: %+v %v", rec, err)
	}
	if x, err := Open(lay, manifest.ThisHost("0.3.0"), "xx"); err != nil || x.Record.Version != "1.2.0" || x.Record.Previous != "1.1.0" {
		t.Errorf("the record: %+v %v", x, err)
	}
}

func TestAFailedCopyKeepsTheDataBeforeTheUpdate(t *testing.T) {
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	data, prev := lay.ExtensionData("xx"), lay.ExtensionDataPrev("xx")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "n"), []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec, err := Advance(lay, "xx", Record{Source: Source{Kind: FromGit, Address: "a"}, Version: "1.0.0"}, "1.1.0", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(data, "pipe"), 0o600); err != nil { // a pipe is not copied
		t.Skip(err)
	}
	if _, err := Advance(lay, "xx", rec, "1.2.0", ""); err == nil {
		t.Fatal("the copy did not fail")
	}
	if b, err := os.ReadFile(filepath.Join(prev, "n")); err != nil || string(b) != "one" {
		t.Errorf("data.prev: %q %v", b, err)
	}
	if x, err := Open(lay, manifest.ThisHost("0.3.0"), "xx"); err != nil || x.Record.Version != "1.1.0" || x.Record.Previous != "1.0.0" {
		t.Errorf("the record: %+v %v", x, err)
	}
	if entries, _ := os.ReadDir(lay.Extension("xx")); len(entries) != 3 {
		t.Errorf("something is left: %v", entries)
	}
}

func TestCarryDropsWhatTheOtherVersionHasNot(t *testing.T) {
	m, err := manifest.Parse([]byte(`{"interface": 1, "name": "cc", "version": "2.0.0", "brief": "b",
		"settings": [{"key": "kept", "ask": "k"}],
		"commands": [{"name": "act", "kind": "action", "brief": "b", "run": ["sh"]},
			{"name": "now-query", "kind": "query", "brief": "b", "run": ["sh"]}]}`), "0.3.0")
	if err != nil {
		t.Fatal(err)
	}
	rec := Carry(Record{Settings: map[string]string{"kept": "1", "gone": "2"},
		Allowed: map[string]Allowed{"act": {All: true}, "now-query": {All: true}, "gone": {All: true}}}, m)
	if len(rec.Settings) != 1 || rec.Settings["kept"] != "1" || len(rec.Allowed) != 1 || !rec.Allowed["act"].All {
		t.Errorf("carried: %+v", rec)
	}
}

func TestASecretIsATextWithoutDefaultOrChoices(t *testing.T) {
	for more, ok := range map[string]bool{
		``:                        true,
		`, "optional": true`:      true,
		`, "default": "x"`:        false,
		`, "choices": ["a", "b"]`: false,
		`, "type": "number"`:      false,
		`, "type": "path"`:        false,
	} {
		_, err := manifest.Parse([]byte(`{"interface": 1, "name": "cc", "version": "1.0.0", "brief": "b",
			"settings": [{"key": "k", "ask": "k", "secret": true`+more+`}],
			"commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]}`), "0.3.0")
		if (err == nil) != ok {
			t.Errorf("%s: %v", more, err)
		}
	}
}

func TestTheTagIsFetchedNotABranchOfTheSameName(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := filepath.Join(home, "repo")
	gitRepo(t, repo, map[string]string{manifest.File: manifestOf("1.0.0"), "go": "#!/bin/sh\n", "tag": "v1.0.0"})
	branch := exec.Command("git", "checkout", "--quiet", "-b", "v1.0.0")
	branch.Dir, branch.Env = repo, gitEnv(repo)
	if out, err := branch.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	gitRepo(t, repo, map[string]string{"go": "#!/bin/sh\necho branch\n"})
	g := Git{Env: gitEnv(home)}
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	f, err := g.Fetch(t.Context(), lay, "file://"+repo, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Discard()
	if got, _ := os.ReadFile(filepath.Join(f.Dir, "go")); string(got) != "#!/bin/sh\n" {
		t.Errorf("fetched the branch: %q", got)
	}
}

func TestAnAddressIsShownWithoutWhatItSignsInWith(t *testing.T) {
	for address, want := range map[string]string{
		"https://tok@example.com/you/nestbox-x":        "https://example.com/you/nestbox-x",
		"https://you:pw@example.com/you/nestbox-x.git": "https://example.com/you/nestbox-x.git",
		"https://example.com/you/nestbox-x":            "https://example.com/you/nestbox-x",
		"git@example.com:you/nestbox-x.git":            "git@example.com:you/nestbox-x.git",
		"ssh://git@example.com/you/nestbox-x":          "ssh://git@example.com/you/nestbox-x",
		"https://to%zz@example.com/you/nestbox-x":      "https://example.com/you/nestbox-x", // url.Parse refuses it
	} {
		src, _ := SourceOf(address, "/Users/you", "/Users/you")
		if got := src.Shown(); got != want {
			t.Errorf("%s: %s", address, got)
		}
	}
}

func TestAFetchThatHangsIsEndedWithWhatItStartedAndLeavesNothing(t *testing.T) {
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	pid, git := filepath.Join(home, "pid"), filepath.Join(home, "git")
	if err := syscall.Mkfifo(pid, 0o600); err != nil {
		t.Skip(err)
	}
	// A git that starts a program of its own, says which, and never ends.
	script := "#!/bin/sh\nsleep 60 &\necho $! > " + pid + "\nexec sleep 60\n"
	if err := os.WriteFile(git, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Parallel() // once the program is written, see script
	clk := clocktest.New(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	g := Git{Env: gitEnv(home), Clock: clk, LookPath: func(string) (string, error) { return git, nil }}
	done := make(chan manifest.Report)
	go func() {
		_, rep := g.Get(lay, "https://example.com/you/nestbox-x", "1.0.0", manifest.ThisHost("0.3.0"))
		done <- rep
	}()
	b, err := os.ReadFile(pid) // once git runs
	child, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || child <= 0 {
		t.Fatalf("%q %v", b, err)
	}
	clk.BlockUntil(1)
	start := clock.Real().Now()
	clk.Advance(fetchLimit)
	rep := <-done
	// The program git started holds git's output open: had it stayed, Get
	// would have waited out gitStopWait.
	if waited := clock.Real().Now().Sub(start); waited >= gitStopWait {
		t.Errorf("the program git started was not ended; Get waited %v", waited)
	}
	if len(rep.Problems) != 1 || !strings.Contains(rep.Problems[0], "did not finish within 10 minutes") {
		t.Errorf("report: %v", rep.Problems)
	}
	if entries, _ := os.ReadDir(lay.Extensions()); len(entries) != 0 {
		t.Errorf("something is left: %v", entries)
	}
}
