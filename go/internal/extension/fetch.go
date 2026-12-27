package extension

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// versionTag is the form of a tag that names a version.
var versionTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// Fetched is a version of an extension fetched from its repository, in a
// folder of its own under the extensions' that the caller places or
// removes.
type Fetched struct {
	Version string // as its tag names it, without the v
	Dir     string // its code
	tmp     string
}

// Discard removes what was fetched and is not placed, and what Place kept. Who
// fetches calls it once the step is done.
func (f Fetched) Discard() { _ = os.RemoveAll(f.tmp) }

// Git runs the git program for fetching; env is the user's environment, so
// that a private repository works with the user's own access.
type Git struct {
	Env []string
	// LookPath finds a program in PATH.
	LookPath func(name string) (string, error)
	// Clock bounds a fetch; nil is the real one.
	Clock clock.Clock
}

// fetchLimit is how long Get waits for git; gitStopWait how long a git that
// was ended may keep its output open.
const (
	fetchLimit  = 10 * time.Minute
	gitStopWait = 5 * time.Second
)

// ErrNoGit says the git program is missing.
var ErrNoGit = errors.New("the program git is needed to fetch an extension from an address; install it and try again")

// Latest is the highest version the repository at address names by a tag
// vX.Y.Z, without the v.
func (g Git) Latest(ctx context.Context, address string) (string, error) {
	out, err := g.run(ctx, "", "ls-remote", "--tags", "--refs", "--", address)
	if err != nil {
		return "", err
	}
	best, bestKey := "", [3]int{-1}
	for _, line := range strings.Split(out, "\n") {
		_, ref, ok := strings.Cut(line, "\t")
		tag, isTag := strings.CutPrefix(strings.TrimSpace(ref), "refs/tags/")
		if !ok || !isTag {
			continue
		}
		if key, ok := versionKey(tag); ok && later(key, bestKey) {
			best, bestKey = tag[1:], key
		}
	}
	if best == "" {
		return "", fmt.Errorf("%s has no tag that names a version, as v1.0.0", address)
	}
	return best, nil
}

// Fetch gets version of the repository at address into a new folder under
// the extensions' folder.
func (g Git) Fetch(ctx context.Context, lay layout.Layout, address, version string) (Fetched, error) {
	if err := fsx.EnsureDir(lay.Extensions()); err != nil {
		return Fetched{}, err
	}
	tmp, err := os.MkdirTemp(lay.Extensions(), ".fetch-")
	if err != nil {
		return Fetched{}, err
	}
	f := Fetched{Version: version, Dir: filepath.Join(tmp, "code"), tmp: tmp}
	// The tag itself, not a branch that happens to have its name.
	tag := "refs/tags/v" + version
	for _, args := range [][]string{{"init", "--quiet", f.Dir}, {"-C", f.Dir, "fetch", "--quiet", "--depth", "1", "--", address, tag + ":" + tag},
		{"-C", f.Dir, "-c", "advice.detachedHead=false", "checkout", "--quiet", tag}} {
		if _, err := g.run(ctx, "", args...); err != nil {
			f.Discard()
			return Fetched{}, err
		}
	}
	if err := os.RemoveAll(filepath.Join(f.Dir, ".git")); err != nil {
		f.Discard()
		return Fetched{}, err
	}
	return f, nil
}

// Place makes what was fetched the code of version of the extension name. A
// folder of that version from before, to which --back can go, is kept until
// Discard, for Unplace.
func (f Fetched) Place(lay layout.Layout, name string) error {
	to := lay.ExtensionVersion(name, f.Version)
	if err := fsx.EnsureDir(filepath.Dir(to)); err != nil {
		return err
	}
	if err := renameIfThere(to, f.before()); err != nil {
		return err
	}
	if err := os.Rename(f.Dir, to); err != nil {
		return errors.Join(err, renameIfThere(f.before(), to))
	}
	if _, err := os.Lstat(f.before()); errors.Is(err, os.ErrNotExist) {
		f.Discard() // nothing is kept
	}
	return nil
}

// before is where the folder is kept whose place the fetched one took.
func (f Fetched) before() string { return filepath.Join(filepath.Dir(f.Dir), "before") }

// Unplace takes back what Place did, for a step that did not come to its end.
func (f Fetched) Unplace(lay layout.Layout, name string) {
	to := lay.ExtensionVersion(name, f.Version)
	_ = os.RemoveAll(to)
	_ = renameIfThere(f.before(), to)
}

// run runs git and gives its output; the error holds the last line it
// wrote on its error output.
func (g Git) run(ctx context.Context, dir string, args ...string) (string, error) {
	look := g.LookPath
	if look == nil {
		look = exec.LookPath
	}
	path, err := look("git")
	if err != nil {
		return "", ErrNoGit
	}
	cmd := exec.CommandContext(ctx, path, args...)
	// A repository that is missing or needs a login git does not have
	// fails at once, instead of asking for a user name; without a terminal
	// of its own, ssh cannot ask for a passphrase or a host key either.
	cmd.Dir, cmd.Env = dir, append(g.env(), "GIT_TERMINAL_PROMPT=0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// Ended, git is ended with what it started, its session of its own.
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = gitStopWait
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("git did not finish within %d minutes", int(fetchLimit.Minutes()))
		} else if ctx.Err() != nil {
			return "", errors.New("the fetch was stopped")
		}
		lines := strings.Split(strings.TrimSpace(errOut.String()), "\n")
		why := strings.TrimSpace(lines[len(lines)-1])
		switch {
		case strings.Contains(why, "terminal prompts disabled"):
			why = "the repository does not exist, or reading it needs a login git does not have"
		case why == "":
			why = err.Error()
		}
		what := args[0]
		for i := 0; i < len(args) && strings.HasPrefix(what, "-"); i += 2 { // past -C <dir> and -c <setting>
			what = args[min(i+2, len(args)-1)]
		}
		return "", fmt.Errorf("git %s failed: %s", what, why)
	}
	return out.String(), nil
}

func (g Git) env() []string {
	if g.Env == nil {
		return os.Environ()
	}
	return slices.Clone(g.Env)
}

// versionKey reads a tag vX.Y.Z.
func versionKey(tag string) ([3]int, bool) {
	m := versionTag.FindStringSubmatch(tag)
	if m == nil {
		return [3]int{}, false
	}
	var k [3]int
	for i := range k {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return [3]int{}, false
		}
		k[i] = n
	}
	return k, true
}

// Earlier reports whether version a (as 1.2.0) comes before version b; a
// version that cannot be read comes before none.
func Earlier(a, b string) bool {
	ka, okA := versionKey("v" + a)
	kb, okB := versionKey("v" + b)
	return okA && okB && later(kb, ka)
}

func later(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// Check checks what was fetched as manifest.Check does, and that its manifest names
// the version its tag does.
func (f Fetched) Check(h manifest.Host) manifest.Report {
	r := manifest.Check(f.Dir, h)
	if r.Manifest != nil && r.Manifest.Version != f.Version {
		r.Problems = append(r.Problems, fmt.Sprintf("its manifest says version %s, its tag v%s", r.Manifest.Version, f.Version))
	}
	return r
}

// Get fetches a version of the extension at address, the highest when
// version is "", and checks it; nil, with the reason in the report, when it
// cannot be fetched.
func (g Git) Get(lay layout.Layout, address, version string, h manifest.Host) (*Fetched, manifest.Report) {
	// Ctrl+C or a stalled remote ends git and what it fetched, not nestbox
	// alone, which would leave them behind.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	clk := g.Clock
	if clk == nil {
		clk = clock.Real()
	}
	ctx, cancel := clock.WithTimeout(ctx, clk, fetchLimit)
	defer cancel()
	var err error
	if version == "" {
		version, err = g.Latest(ctx, address)
	}
	var f Fetched
	if err == nil {
		f, err = g.Fetch(ctx, lay, address, version)
	}
	if err != nil { // git may name the address, token and all
		why := strings.ReplaceAll(err.Error(), address, Source{Kind: FromGit, Address: address}.Shown())
		return nil, manifest.Report{Problems: []string{why}}
	}
	return &f, f.Check(h)
}
