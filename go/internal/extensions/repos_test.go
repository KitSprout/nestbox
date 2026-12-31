package extensions_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// Fetching a version starts git a dozen times, itself and what it runs, and most of
// these tests ask what the module does with a version that was fetched. They have a
// git that is this test binary: one start for each time nestbox calls it, and no
// program that is new to the computer. The test that adds an extension whole has the
// real one, as those of the package disk do, which fetch newer versions with it too.

// TestMain runs the tests, or is their git.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "git" {
		code := 0
		if err := ownGit(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "fatal: "+err.Error())
			code = 128
		}
		syscall.Exit(code) // os.Exit waits a second in a build that looks for races
	}
	os.Exit(m.Run())
}

// ownGit does what nestbox asks of git, with a repository that is a folder with one
// folder for each tag. What it is not made for is an error.
func ownGit(args []string) error {
	dir := ""
	for len(args) > 1 && (args[0] == "-C" || args[0] == "-c") {
		if args[0] == "-C" {
			dir = args[1]
		}
		args = args[2:]
	}
	tagged := func(address, ref string) string {
		return filepath.Join(strings.TrimPrefix(address, "file://"), strings.TrimPrefix(ref, "refs/tags/"))
	}
	from := filepath.Join(dir, ".git", "from")
	switch asked := strings.Join(args, " "); {
	case len(args) == 5 && strings.HasPrefix(asked, "ls-remote --tags --refs -- file://"):
		tags, err := os.ReadDir(tagged(args[4], ""))
		for _, tag := range tags {
			fmt.Printf("%040d\trefs/tags/%s\n", 1, tag.Name())
		}
		return err
	case len(args) == 3 && strings.HasPrefix(asked, "init --quiet "):
		return os.MkdirAll(filepath.Join(args[2], ".git"), 0o700)
	case len(args) == 7 && dir != "" && strings.HasPrefix(asked, "fetch --quiet --depth 1 -- file://"):
		ref, to, _ := strings.Cut(args[6], ":")
		if _, err := os.Stat(tagged(args[5], ref)); err != nil || to != ref {
			return errors.Join(err, fmt.Errorf("couldn't find remote ref %s", args[6]))
		}
		return os.WriteFile(from, []byte(args[5]), 0o600)
	case len(args) == 3 && dir != "" && strings.HasPrefix(asked, "checkout --quiet refs/tags/"):
		address, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		return os.CopyFS(dir, os.DirFS(tagged(string(address), args[2])))
	default:
		return fmt.Errorf("the tests' own git does not know: git %s", asked)
	}
}

// ownGitPath is a PATH in which git is this test binary.
func ownGitPath(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(exe, filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	return dir + string(os.PathListSeparator) + os.Getenv("PATH")
}

// repo is a repository of an extension whose versions a test makes: of the real git, or
// of the tests' own.
type repo struct {
	t        *testing.T
	dir      string
	real     bool
	versions map[string]map[string]string // the files of each, by their names
}

func newRepo(t *testing.T) repo {
	t.Helper()
	r := repo{t: t, dir: filepath.Join(t.TempDir(), "repo"), versions: map[string]map[string]string{}}
	if err := os.Mkdir(r.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return r
}

// newGitRepo is a repository for a world of newVersionsWith the PATH of the computer.
func newGitRepo(t *testing.T) repo {
	t.Helper()
	r := newRepo(t)
	r.real = true
	r.git("", "-c", "init.defaultBranch=main", "init", "--quiet")
	return r
}

var gitEnv = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=/nonexistent", "GIT_CONFIG_NOSYSTEM=1"}, extdir.GitAtRest...)

func (r repo) git(input string, args ...string) {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env, cmd.Stdin = r.dir, gitEnv, strings.NewReader(input)
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("git %q: %v\n%s", args, err, out)
	}
}

// tag makes a version with the manifest's rest and a program that says which it is.
func (r repo) tag(version, rest string) { r.t.Helper(); r.tagFor(extdir.Interface, version, rest) }

// tagFor is tag for a version that is written for the interface.
func (r repo) tagFor(number, version, rest string) {
	r.t.Helper()
	first := len(r.versions) == 0
	files := map[string]string{manifest.File: strings.Replace(extdir.Head("notes", version, "keep short notes"), extdir.Interface, number, 1) + rest + "}", "go.sh": "#!/bin/sh\necho " + version + "\n"}
	r.versions[version] = files
	if !r.real {
		r.write(version, filepath.Join(r.dir, "v"+version))
		return
	}
	// One start of git writes the commit and its tag.
	const branch = "refs/heads/main"
	var in strings.Builder
	fmt.Fprintf(&in, "commit %s\ncommitter a <a@example.com> 1767225600 +0000\ndata 0\n", branch)
	if !first {
		fmt.Fprintf(&in, "from %s^0\n", branch)
	}
	for name, text := range files {
		fmt.Fprintf(&in, "M 100755 inline %s\ndata %d\n%s\n", name, len(text), text)
	}
	fmt.Fprintf(&in, "\nreset refs/tags/v%s\nfrom %s\n\ndone\n", version, branch)
	r.git(in.String(), "fast-import", "--quiet", "--done")
}

// write puts the files of a version into the folder to.
func (r repo) write(version, to string) {
	r.t.Helper()
	files, ok := r.versions[version]
	if !ok {
		r.t.Fatalf("no version %s was made", version)
	}
	if err := os.MkdirAll(to, 0o700); err != nil {
		r.t.Fatal(err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(to, name), []byte(text), fs.FileMode(0o700)); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r repo) address() string { return "file://" + r.dir }

// place puts the code of a version of notes where an installed one lies.
func (r repo) place(lay layout.Layout, version string) {
	r.t.Helper()
	r.write(version, lay.ExtensionVersion("notes", version))
}
