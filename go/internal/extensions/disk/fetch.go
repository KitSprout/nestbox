package disk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/extform"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/proc"
)

// fetchPrefix begins the name of a folder that holds what was fetched.
const fetchPrefix = ".fetch-"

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

// Copy is the folder that holds all that was fetched; CopyOf is what lies in one.
func (f Fetched) Copy() string { return f.tmp }

func CopyOf(folder, version string) Fetched {
	return Fetched{Version: version, Dir: filepath.Join(folder, "code"), tmp: folder}
}

// KeepAddress keeps beside what was fetched the address that it came from, which can
// hold what signs in there and so stands in no record; Address reads it.
func (f Fetched) KeepAddress(address string) error {
	return fsx.WriteFile(filepath.Join(f.tmp, "address"), []byte(address), layout.FileMode)
}

func (f Fetched) Address() (string, error) {
	b, err := os.ReadFile(filepath.Join(f.tmp, "address"))
	return string(b), err
}

// Discard removes what was fetched and is not placed.
func (f Fetched) Discard() { _ = os.RemoveAll(f.tmp) }

// Git runs the git program for fetching; env is the user's environment, so
// that a private repository works with the user's own access.
type Git struct {
	Env []string
	// LookPath finds a program; nil: in this process's PATH.
	LookPath func(name string) (string, error)
	// Clock bounds a fetch; nil is the real one.
	Clock clock.Clock
}

// gitStopWait is how long after git's end its output may stay open; a variable
// for the tests.
var gitStopWait = 5 * time.Second

// ErrNoGit says the git program is missing.
var ErrNoGit = errors.New("the program git is needed to fetch an extension from an address; install it and try again")

// Latest is the highest version the repository at address names by a tag
// vX.Y.Z, without the v.
func (g Git) Latest(ctx context.Context, address string) (string, error) {
	out, err := g.run(ctx, "ls-remote", "--tags", "--refs", "--", address)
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

// atRest has git start nothing in the background after what it did, which would go on in
// the repository while that is taken away, and keep no log of what moved: that names the
// user, and where no address of theirs is set git asks the network for the computer's own
// name, which can take half a minute.
var atRest = []string{"-c", "maintenance.auto=false", "-c", "gc.auto=0", "-c", "core.logAllRefUpdates=false"}

// Fetch gets version of the repository at address into a new folder under
// the extensions' folder.
func (g Git) Fetch(ctx context.Context, lay layout.Layout, address, version string) (Fetched, error) {
	if err := fsx.EnsureDir(lay.Extensions()); err != nil {
		return Fetched{}, err
	}
	tmp, err := os.MkdirTemp(lay.Extensions(), fetchPrefix)
	if err != nil {
		return Fetched{}, err
	}
	f := Fetched{Version: version, Dir: filepath.Join(tmp, "code"), tmp: tmp}
	// The tag itself, not a branch that happens to have its name.
	tag := "refs/tags/v" + version
	for _, args := range [][]string{{"init", "--quiet", f.Dir}, {"-C", f.Dir, "fetch", "--quiet", "--depth", "1", "--", address, tag + ":" + tag},
		{"-C", f.Dir, "-c", "advice.detachedHead=false", "checkout", "--quiet", tag}} {
		if _, err := g.run(ctx, append(slices.Clone(atRest), args...)...); err != nil {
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
// folder of that version from before, to which --back can go, is kept beside it
// until the step has ended (settle).
func (f Fetched) Place(lay layout.Layout, name string) error {
	to := lay.ExtensionVersion(name, f.Version)
	if err := fsx.EnsureDir(filepath.Dir(to)); err != nil {
		return err
	}
	if err := renameIfThere(to, before(lay, name, f.Version)); err != nil {
		return err
	}
	if err := os.Rename(f.Dir, to); err != nil {
		return errors.Join(err, renameIfThere(before(lay, name, f.Version), to))
	}
	return nil
}

// run runs git and gives its output; the error holds the last line it
// wrote on its error output.
func (g Git) run(ctx context.Context, args ...string) (string, error) {
	look := g.LookPath
	if look == nil {
		look = proc.LookPath
	}
	path, err := look("git")
	if err != nil {
		return "", ErrNoGit
	}
	// A repository that is missing or needs a login git does not have
	// fails at once, instead of asking for a user name; without a terminal
	// of its own, ssh cannot ask for a passphrase or a host key either.
	// What of it could not be ended (KillErr) has no place here: a fetch has
	// no log, and its own end is told.
	e, err := proc.Run(ctx, proc.Command{Path: path, Args: args, Env: append(g.env(), "GIT_TERMINAL_PROMPT=0"),
		Group: proc.OwnSession, Stdout: proc.Output{Keep: proc.All}, Stderr: proc.Output{Keep: proc.All},
		OutputWait: gitStopWait, Clock: g.clock()})
	if err == nil {
		err = cmp.Or(e.Err(), e.OutputErr) // held open, its output may not be whole
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("git did not finish within %d minutes", int(extform.FetchLimit.Minutes()))
		} else if ctx.Err() != nil {
			return "", errors.New("the fetch was stopped")
		}
		lines := strings.Split(strings.TrimSpace(string(e.Stderr)), "\n")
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
	return string(e.Stdout), nil
}

func (g Git) clock() clock.Clock {
	if g.Clock == nil {
		return clock.Real()
	}
	return g.Clock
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
func (g Git) Get(ctx context.Context, lay layout.Layout, address, version string, h manifest.Host) (*Fetched, manifest.Report) {
	ctx, cancel := clock.WithTimeout(ctx, g.clock(), extform.FetchLimit)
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
		why := strings.ReplaceAll(err.Error(), address, extform.Source{Kind: extform.FromGit, Address: address}.Shown())
		return nil, manifest.Report{Problems: []string{why}}
	}
	return &f, f.Check(h)
}
