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
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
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

// oldVersion is the first one whose keeper carries out a switch to a version
// that all services stop for.
const (
	oldVersion = "0.4.1"
	newVersion = "0.5.0"
)

// The release before the first that carries out such a switch, and its own
// program, built from its tag in this clone; noTagged says why there is none.
const taggedVersion = "0.4.0"

var tagged, noTagged string

func TestMain(m *testing.M) {
	if runsAsTarget() { // the newer version of the switch scenarios
		os.Exit(target())
	}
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
	exe := filepath.Join(dir, "nestbox")
	// The tests' own build: the link-time switch on, as the release never has it.
	build := exec.Command("go", "build", "-o", exe, "-ldflags", "-X nestbox/internal/app.testBuild=1", "nestbox")
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "building nestbox: %v\n", err)
		os.RemoveAll(dir)
		os.Exit(2)
	}
	fakeClaude = filepath.Join(dir, "fakeclaude")
	build = exec.Command("go", "build", "-o", fakeClaude, "nestbox/cmd/fakeclaude")
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "building fakeclaude: %v\n", err)
		os.RemoveAll(dir)
		os.Exit(2)
	}
	// Two numbered versions of the tests' own build, for the self-update
	// scenarios: the one installed and the one released.
	for _, v := range []string{oldVersion, newVersion} {
		out := filepath.Join(dir, "nestbox-"+v)
		build = exec.Command("go", "build", "-o", out, "-ldflags",
			"-X nestbox/internal/app.testBuild=1 -X nestbox/internal/app.version="+v, "nestbox")
		build.Stdout, build.Stderr = os.Stderr, os.Stderr
		if err := build.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "building nestbox %s: %v\n", v, err)
			os.RemoveAll(dir)
			os.Exit(2)
		}
		versioned[v] = out
	}
	if err := buildTagged(dir); err != nil {
		noTagged = err.Error()
	}
	under = program{exe: exe}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// buildTagged builds the program of the tag of taggedVersion as the tests'
// own build, in dir.
func buildTagged(dir string) error {
	run := func(in, name string, args ...string) error {
		cmd := exec.Command(name, args...)
		cmd.Dir = in
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s %s: %w\n%s", name, args[0], err, out)
		}
		return nil
	}
	src, tar := filepath.Join(dir, "tagged"), filepath.Join(dir, "tagged.tar")
	if err := os.Mkdir(src, 0o700); err != nil {
		return err
	}
	if err := run("", "git", "rev-parse", "-q", "--verify", "refs/tags/v"+taggedVersion+"^{commit}"); err != nil {
		return fmt.Errorf("the tag v%s is not in this clone (git fetch --tags): %w", taggedVersion, err)
	}
	// From the top of the repository: elsewhere git archives the part below.
	if err := run("../../../..", "git", "archive", "-o", tar, "v"+taggedVersion, "go"); err != nil {
		return err
	}
	if err := run("", "tar", "-xf", tar, "-C", src); err != nil {
		return err
	}
	out := filepath.Join(dir, "nestbox-"+taggedVersion)
	if err := run(filepath.Join(src, "go"), "go", "build", "-o", out, "-ldflags",
		"-X nestbox/internal/app.testBuild=1 -X nestbox/internal/app.version="+taggedVersion, "nestbox"); err != nil {
		return err
	}
	tagged = out
	return nil
}

// needTagged skips a scenario that needs the program of taggedVersion where the
// clone has no such tag; in GitHub Actions it has to be there.
func needTagged(t *testing.T) {
	t.Helper()
	switch {
	case tagged != "":
	case os.Getenv("CI") != "":
		t.Fatal(noTagged)
	default:
		t.Skip(noTagged)
	}
}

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
