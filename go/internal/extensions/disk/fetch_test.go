package disk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/coretest/progtest"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// gitEnv is an environment in which git reads no configuration of the
// user's.
func gitEnv(home string) []string {
	return append([]string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}, extdir.GitAtRest...)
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
	f, rep := g.Get(context.Background(), lay, "file://"+repo, "", manifest.ThisHost("0.3.0"))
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
	if f.Discard(); len(Copies(lay)) != 0 {
		t.Errorf("a copy stays: %v", Copies(lay))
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
	f, rep := Git{Env: gitEnv(home)}.Get(context.Background(), lay, "file://"+repo, "", manifest.ThisHost("0.3.0"))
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
	if _, rep := g.Get(context.Background(), lay, address, "", manifest.ThisHost("0.3.0")); len(rep.Problems) != 1 ||
		rep.Problems[0] != address+" has no tag that names a version, as v1.0.0" {
		t.Errorf("no version tag: %+v", rep)
	}
	if _, rep := g.Get(context.Background(), lay, "file://"+filepath.Join(home, "none"), "", manifest.ThisHost("0.3.0")); len(rep.Problems) != 1 ||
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
	if _, rep := g.Get(context.Background(), lay, signed, "", manifest.ThisHost("0.3.0")); len(rep.Problems) != 1 ||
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

func TestTheTagIsFetchedNotABranchOfTheSameName(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := filepath.Join(home, "repo")
	gitRepo(t, repo, map[string]string{manifest.File: manifestOf("1.0.0"), "go": "#!/bin/sh\n", "tag": "v1.0.0"},
		map[string]string{"go": "#!/bin/sh\necho branch\n", "branch": "v1.0.0"})
	g := Git{Env: gitEnv(home)}
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	f, rep := g.Get(context.Background(), lay, "file://"+repo, "1.0.0", manifest.ThisHost("0.3.0")) // asked for by name
	if f == nil || !rep.OK() {
		t.Fatalf("%+v", rep)
	}
	defer f.Discard()
	if got, _ := os.ReadFile(filepath.Join(f.Dir, "go")); string(got) != "#!/bin/sh\n" {
		t.Errorf("fetched the branch: %q", got)
	}
}

func TestAFetchThatHangsIsEndedWithWhatItStartedAndLeavesNothing(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	pid, line := progtest.Fifo(t)
	clk := clocktest.New(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	// Git reaches the other host with a program that starts another one, says
	// which, and never ends.
	g := Git{Clock: clk, Env: append(gitEnv(home), "GIT_SSH_COMMAND=sleep 60 & echo $! > '"+pid+"'; wait; :")}
	done := make(chan manifest.Report)
	go func() {
		_, rep := g.Get(context.Background(), lay, "ssh://git@example.com/you/nestbox-x", "1.0.0", manifest.ThisHost("0.3.0"))
		done <- rep
	}()
	left := progtest.Child(t, line()) // once git runs
	clk.BlockUntil(1)
	start := clock.Real().Now()
	clk.Advance(extform.FetchLimit)
	rep := clocktest.Receive(t, "the end of the fetch", done)
	// The program git started holds git's output open: had it stayed, Get
	// would have waited out gitStopWait.
	if waited := clock.Real().Now().Sub(start); waited >= gitStopWait {
		t.Errorf("the program git started was not ended; Get waited %v", waited)
	}
	progtest.Gone(t, "the program git started", left)
	if len(rep.Problems) != 1 || !strings.Contains(rep.Problems[0], "did not finish within 10 minutes") {
		t.Errorf("report: %v", rep.Problems)
	}
	if entries, _ := os.ReadDir(lay.Extensions()); len(entries) != 0 {
		t.Errorf("something is left: %v", entries)
	}
}

// After a fetch git looks after the repository by itself, in the background; nestbox takes
// the repository away then, so none of its commands lets git do that. The computer's own
// git says what it starts.
func TestAFetchLeavesNothingRunningInItsRepository(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo, trace := filepath.Join(home, "repo"), filepath.Join(home, "trace")
	gitRepo(t, repo, map[string]string{manifest.File: manifestOf("1.0.0"), "tag": "v1.0.0"})
	env := append(slices.DeleteFunc(gitEnv(home), func(v string) bool { return slices.Contains(extdir.GitAtRest, v) }), "GIT_TRACE="+trace)
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	f, err := Git{Env: env}.Fetch(context.Background(), lay, "file://"+repo, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Discard()
	b, _ := os.ReadFile(trace)
	if said := string(b); !strings.Contains(said, "fetch --quiet") || strings.Contains(said, "maintenance run") || strings.Contains(said, "gc --auto") {
		t.Errorf("git ran:\n%s", said)
	}
	_, err = Git{Env: env}.Fetch(context.Background(), lay, "file://"+repo, "2.0.0")
	if err == nil || !strings.HasPrefix(err.Error(), "git fetch failed: ") {
		t.Errorf("a tag that is not there: %v", err)
	}
}

// Git writes who moved a branch into its log, and where the user has set no address it
// makes one of the computer's own name, which it asks the network for: on some that takes
// half a minute. The repository is taken away at once, so git is told to keep no log.
func TestAFetchHasGitKeepNoLogThatNamesTheUser(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo, bin, seen := filepath.Join(home, "repo"), filepath.Join(home, "bin"), filepath.Join(home, "seen")
	gitRepo(t, repo, map[string]string{manifest.File: manifestOf("1.0.0"), "tag": "v1.0.0"})
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	progtest.Script(t, filepath.Join(bin, "git"), fmt.Sprintf(`'%s' "$@"; e=$?; echo "$*" >> '%s'
find '%s' -path '*/.git/logs/*' -type f >> '%[2]s'; exit $e`, git, seen, lay.Extensions()))
	f, err := Git{Env: gitEnv(home), LookPath: func(string) (string, error) { return filepath.Join(bin, "git"), nil }}.Fetch(context.Background(), lay, "file://"+repo, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Discard()
	b, _ := os.ReadFile(seen)
	if said := string(b); !strings.Contains(said, "checkout --quiet") || strings.Contains(said, "/.git/logs/") {
		t.Errorf("git ran, and left:\n%s", said)
	}
}
