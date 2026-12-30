// Package integration holds nestbox's integration layer: black-box scenarios
// over the built executable, run as the system service manager runs it (the keeper,
// which starts the warden) in a temporary home, and driven only through the
// terminal commands, the hook program, the tool process and status --json.
// The scenarios run only when NESTBOX_INTEGRATION=1 (gate all sets it);
// otherwise every test skips, so a plain go test of the tree passes over them.
// They never write outside their temporary homes, register nothing with
// launchd or systemd, and end every process they started.
package integration

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/layout"
)

// switchEnv turns the scenarios on.
const switchEnv = "NESTBOX_INTEGRATION"

// under is the program the scenarios run against, set by TestMain.
var under program

// buildDir holds the executables TestMain built, "" when it built none.
var buildDir string

// fakeClaude is the stand-in Claude Code executable, built by TestMain.
var fakeClaude string

// The numbered versions TestMain builds for the self-update scenarios, by
// version.
var versioned = map[string]string{}

// The two are the last release of form 1 of the stored data and the first of
// form 2, by which a switch between them tells the files of each apart. Both are
// this program: only what the scenarios plant makes the first the earlier one.
const (
	oldVersion = "0.4.1"
	newVersion = "0.5.0"
)

func TestMain(m *testing.M) {
	if os.Getenv(switchEnv) != "1" {
		os.Exit(m.Run())
	}
	flag.Parse() // the time limit is read below, before m.Run would parse it
	go endOnSignal()
	go endBeforeTimeLimit()
	dir, err := os.MkdirTemp("/tmp", "nbi-build")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	buildDir = dir
	build := func(out string, args ...string) {
		cmd := exec.Command("go", append([]string{"build", "-o", out}, args...)...)
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		if err := errors.Join(cmd.Run(), writableByOwnerAlone(out)); err != nil {
			fmt.Fprintf(os.Stderr, "building %s: %v\n", filepath.Base(out), err)
			os.RemoveAll(dir)
			os.Exit(2)
		}
	}
	exe := filepath.Join(dir, "nestbox")
	// The tests' own build: the link-time switch on, as the release never has it.
	build(exe, "-ldflags", "-X nestbox/internal/app.testBuild=1", "nestbox")
	fakeClaude = filepath.Join(dir, "fakeclaude")
	build(fakeClaude, "nestbox/cmd/fakeclaude")
	// Two numbered versions of the tests' own build, for the self-update
	// scenarios: the one installed and the one released.
	for _, v := range []string{oldVersion, newVersion} {
		out := filepath.Join(dir, "nestbox-"+v)
		build(out, "-ldflags", "-X nestbox/internal/app.testBuild=1 -X nestbox/internal/app.version="+v, "nestbox")
		versioned[v] = out
	}
	under = program{exe: exe}
	if err := askForGit(dir); err != nil {
		fmt.Fprintf(os.Stderr, "git, as the scenarios find it: %v\n", err)
		os.RemoveAll(dir)
		os.Exit(2)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// askForGit runs git once as the scenarios' programs find it, before any of them waits
// for it. On a Mac /usr/bin/git is a program of Apple's that asks Xcode for the real one
// and keeps the answer: on a busy host with a full Xcode the first answer takes longer
// than a command may, and those after it no time.
func askForGit(home string) error {
	cmd := exec.Command("/usr/bin/git", "--version")
	cmd.Env = under.env(home)
	out, err := cmd.CombinedOutput()
	if errors.Is(err, fs.ErrNotExist) {
		return nil // the scenarios that need it say so
	}
	if err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	return nil
}

// writableByOwnerAlone gives a program that go build wrote the mode the keeper
// asks of any it starts, whatever the umask: under 002 its group could write it.
// A hard link to it has the same mode.
func writableByOwnerAlone(exe string) error { return os.Chmod(exe, 0o755) }

// releaseProgram is the program of the release before, oldVersion, as the tests'
// own build of its tag, made when the first scenario asks for it; "" where the
// layer is switched off. A scenario asks before it goes on beside the others.
func releaseProgram(t *testing.T) string {
	t.Helper()
	if under.exe == "" {
		return ""
	}
	exe, err := buildRelease()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// builtAs is the tests' own build as version v, made for the scenario that asks for it.
func builtAs(t *testing.T, v string) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "nestbox-"+v)
	out, err := exec.Command("go", "build", "-o", exe, "-ldflags", "-X nestbox/internal/app.testBuild=1 -X nestbox/internal/app.version="+v, "nestbox").CombinedOutput()
	if err := errors.Join(err, writableByOwnerAlone(exe)); err != nil {
		t.Fatalf("building %s: %v\n%s", v, err, out)
	}
	return exe
}

var buildRelease = sync.OnceValues(func() (string, error) {
	const tag = "v" + oldVersion
	run := func(in, name string, args ...string) error {
		cmd := exec.Command(name, args...)
		cmd.Dir = in
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("the program of %s: %s %s: %w\n%s", tag, name, args[0], err, out)
		}
		return nil
	}
	if out, err := exec.Command("git", "rev-parse", "-q", "--verify", "refs/tags/"+tag+"^{commit}").CombinedOutput(); err != nil {
		return "", fmt.Errorf("this scenario runs the program of the release before, and this clone has no tag %s; get it with 'git fetch --tags' (%w) %s", tag, err, out)
	}
	src, tar := filepath.Join(buildDir, "release"), filepath.Join(buildDir, "release.tar")
	if err := os.Mkdir(src, 0o700); err != nil {
		return "", err
	}
	// From the top of the repository: elsewhere git archives the part below.
	if err := run("../../../..", "git", "archive", "-o", tar, tag, "go"); err != nil {
		return "", err
	}
	if err := run("", "tar", "-xf", tar, "-C", src); err != nil {
		return "", err
	}
	exe := filepath.Join(buildDir, "nestbox-release-"+oldVersion)
	// Without the folder in it, which is another one each time, what was compiled is found again.
	if err := run(filepath.Join(src, "go"), "go", "build", "-trimpath", "-o", exe, "-ldflags",
		"-X nestbox/internal/app.testBuild=1 -X nestbox/internal/app.version="+oldVersion, "nestbox"); err != nil {
		return "", err
	}
	return exe, writableByOwnerAlone(exe)
})

// scenario marks a test as one of the integration layer: it skips unless
// the layer is switched on, and runs beside the other scenarios.
func scenario(t *testing.T) {
	t.Helper()
	if under.exe == "" {
		t.Skip("the integration layer runs only with " + switchEnv + "=1")
	}
	t.Parallel()
}

// platform is the plain installation of the platform the tests run on.
func platform() layout.Env {
	e, err := layout.ForGOOS(runtime.GOOS)
	if err != nil {
		panic(err)
	}
	return e
}

// endOnSignal ends what the live hosts started when the run is told to
// stop or its terminal closes, then exits as a run ended by that signal does.
func endOnSignal() {
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGINT, syscall.SIGTERM)
	if !signal.Ignored(syscall.SIGHUP) { // started with nohup, the run goes on
		signal.Notify(c, syscall.SIGHUP)
	}
	sig := <-c
	live.killAll()
	fmt.Fprintf(os.Stderr, "the integration layer was ended by %v\n", sig)
	os.Exit(2)
}

// timeLimitMargin is how long before the test binary's own time limit the
// live hosts' processes are ended: at the limit the binary is ended at
// once and no clean-up runs.
const timeLimitMargin = 5 * time.Second

func endBeforeTimeLimit() {
	f := flag.Lookup("test.timeout")
	if f == nil {
		return
	}
	limit, err := time.ParseDuration(f.Value.String())
	if err != nil || limit <= timeLimitMargin {
		return
	}
	<-realClock.NewTimer(limit - timeLimitMargin).C()
	live.killAll()
}
