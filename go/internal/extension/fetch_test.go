package extension

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// gitEnv is an environment in which git reads no configuration of the
// user's.
func gitEnv(home string) []string {
	return []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}
}

// gitRepo makes a repository in dir with a commit for each version of an
// extension: its files, name to content, beside those of the versions before.
// "tag" names a tag at it, "branch" a branch of its own for it.
func gitRepo(t *testing.T, dir string, versions ...map[string]string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	var in strings.Builder // of git fast-import: one start for all of it
	for i, files := range versions {
		branch := cmp.Or(files["branch"], "main")
		fmt.Fprintf(&in, "commit refs/heads/%s\ncommitter t <t@example.com> %d +0000\ndata 0\n", branch, i)
		if files["branch"] != "" {
			in.WriteString("from refs/heads/main\n")
		}
		for name, text := range files {
			if name != "tag" && name != "branch" {
				fmt.Fprintf(&in, "M 100755 inline %s\ndata %d\n%s\n", name, len(text), text)
			}
		}
		if files["tag"] != "" {
			fmt.Fprintf(&in, "\nreset refs/tags/%s\nfrom refs/heads/%s\n\n", files["tag"], branch)
		}
	}
	for _, args := range [][]string{{"init", "--quiet", dir}, {"-C", dir, "fast-import", "--quiet"}} {
		cmd := exec.Command("git", args...)
		cmd.Env, cmd.Stdin = gitEnv(filepath.Dir(dir)), strings.NewReader(in.String())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}

func manifestOf(version string) string {
	return extdir.Head("fetched", version, "b") + `,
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
}

func TestAManifestThatNamesAnotherVersionThanItsTagIsSaid(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := filepath.Join(home, "wrong")
	gitRepo(t, repo, map[string]string{manifest.File: manifestOf("1.0.0"), "go": "#!/bin/sh\n", "tag": "v1.0.1"})
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	f, rep := Git{Env: gitEnv(home)}.Get(lay, "file://"+repo, "", manifest.ThisHost("0.3.0"))
	if f == nil || rep.OK() || rep.Problems[0] != "its manifest says version 1.0.0, its tag v1.0.1" {
		t.Errorf("%+v", rep)
	}
	if f != nil {
		f.Discard()
	}
}

func TestWhatCannotBeFetchedIsSaid(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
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
	// Git reads another address in its place, so that nothing leaves the host.
	const signed = "https://tok@example.invalid/you/nestbox-x"
	config := filepath.Join(home, "config")
	if err := os.WriteFile(config, []byte("[url \""+address+"\"]\n\tinsteadOf = "+signed+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	g.Env = append(g.Env, "GIT_CONFIG_GLOBAL="+config)
	if _, rep := g.Get(lay, signed, "", manifest.ThisHost("0.3.0")); len(rep.Problems) != 1 ||
		rep.Problems[0] != "https://example.invalid/you/nestbox-x has no tag that names a version, as v1.0.0" {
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
	rec, err := Advance(lay, "xx", rec, "1.1.0", "uv", saves(lay, "xx"))
	if err != nil || rec.Version != "1.1.0" || rec.Previous != "1.0.0" || rec.Environment != "uv" || read(filepath.Join(lay.ExtensionDataPrev("xx"), "n")) != "one" {
		t.Fatalf("advance: %+v %v", rec, err)
	}
	write(filepath.Join(lay.ExtensionData("xx"), "n"), "two")
	if rec, err = Advance(lay, "xx", rec, "1.2.0", "pip", saves(lay, "xx")); err != nil || rec.Previous != "1.1.0" || rec.PreviousEnvironment != "uv" || read(filepath.Join(lay.ExtensionDataPrev("xx"), "n")) != "two" {
		t.Fatalf("advance again: %+v %v", rec, err)
	}
	if _, err := os.Stat(lay.ExtensionVersion("xx", "1.0.0")); !os.IsNotExist(err) {
		t.Errorf("the version before the previous one stays: %v", err)
	}
	write(filepath.Join(lay.ExtensionData("xx"), "n"), "three")
	if rec, err = Back(lay, "xx", rec, saves(lay, "xx")); err != nil || rec.Version != "1.1.0" || rec.Previous != "1.2.0" ||
		rec.Environment != "uv" || rec.PreviousEnvironment != "pip" ||
		read(filepath.Join(lay.ExtensionData("xx"), "n")) != "two" || read(filepath.Join(lay.ExtensionDataPrev("xx"), "n")) != "three" {
		t.Fatalf("back: %+v %v", rec, err)
	}
	if rec, err = Back(lay, "xx", rec, saves(lay, "xx")); err != nil || rec.Version != "1.2.0" || read(filepath.Join(lay.ExtensionData("xx"), "n")) != "three" {
		t.Errorf("back again: %+v %v", rec, err)
	}
	if x, err := open(lay, manifest.ThisHost("0.3.0"), "xx"); err != nil || x.Record.Version != "1.2.0" || x.Record.Previous != "1.1.0" {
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
	rec, err := Advance(lay, "xx", Record{Source: Source{Kind: FromGit, Address: "a"}, Version: "1.0.0"}, "1.1.0", "", saves(lay, "xx"))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(data, "pipe"), 0o600); err != nil { // a pipe is not copied
		t.Skip(err)
	}
	if _, err := Advance(lay, "xx", rec, "1.2.0", "", saves(lay, "xx")); err == nil {
		t.Fatal("the copy did not fail")
	}
	if b, err := os.ReadFile(filepath.Join(prev, "n")); err != nil || string(b) != "one" {
		t.Errorf("data.prev: %q %v", b, err)
	}
	if x, err := open(lay, manifest.ThisHost("0.3.0"), "xx"); err != nil || x.Record.Version != "1.1.0" || x.Record.Previous != "1.0.0" {
		t.Errorf("the record: %+v %v", x, err)
	}
	if entries, _ := os.ReadDir(lay.Extension("xx")); len(entries) != 2 {
		t.Errorf("something is left: %v", entries)
	}
}

func TestCarryDropsWhatTheOtherVersionHasNot(t *testing.T) {
	m, err := manifest.Parse([]byte(extdir.Head("cc", "2.0.0", "b")+`,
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
		_, err := manifest.Parse([]byte(extdir.Head("cc", "1.0.0", "b")+`,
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
	gitRepo(t, repo, map[string]string{manifest.File: manifestOf("1.0.0"), "go": "#!/bin/sh\n", "tag": "v1.0.0"},
		map[string]string{"go": "#!/bin/sh\necho branch\n", "branch": "v1.0.0"})
	g := Git{Env: gitEnv(home)}
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	f, rep := g.Get(lay, "file://"+repo, "1.0.0", manifest.ThisHost("0.3.0")) // asked for by name
	if f == nil || !rep.OK() {
		t.Fatalf("%+v", rep)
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
	t.Parallel()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	pid, line := fifo(t)
	clk := clocktest.New(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	// Git reaches the other host with a program that starts another one, says
	// which, and never ends.
	g := Git{Clock: clk, Env: append(gitEnv(home), "GIT_SSH_COMMAND=sleep 60 & echo $! > '"+pid+"'; wait; :")}
	done := make(chan manifest.Report)
	go func() {
		_, rep := g.Get(lay, "ssh://git@example.com/you/nestbox-x", "1.0.0", manifest.ThisHost("0.3.0"))
		done <- rep
	}()
	left := child(t, line()) // once git runs
	clk.BlockUntil(1)
	start := clock.Real().Now()
	clk.Advance(fetchLimit)
	rep := <-done
	// The program git started holds git's output open: had it stayed, Get
	// would have waited out gitStopWait.
	if waited := clock.Real().Now().Sub(start); waited >= gitStopWait {
		t.Errorf("the program git started was not ended; Get waited %v", waited)
	}
	gone(t, "the program git started", left)
	if len(rep.Problems) != 1 || !strings.Contains(rep.Problems[0], "did not finish within 10 minutes") {
		t.Errorf("report: %v", rep.Problems)
	}
	if entries, _ := os.ReadDir(lay.Extensions()); len(entries) != 0 {
		t.Errorf("something is left: %v", entries)
	}
}
