// Command gate runs nestbox's development checks: the build, the import rules
// and package size, the ban on real-time calls outside the clock package, the
// single definitions of declared names, the rules for log calls, the text
// rules, and the tests with their time budgets. It is the judge of a
// change: every step runs to the end, and the exit code is 0 only when every
// step passed.
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const usage = `usage:
  gate all [--linux]   every step on the whole tree; --linux then runs every step
                       again in a Linux container
  gate auto [<base>]   every step, with only the tests the change since the
                       merge base with <base> (default main, else origin/main)
                       selects
  gate <step>          one step on the whole tree: build, imports, time,
                       definitions, logging, text, tests
  gate fixed           prints the program's fixed values: name, value and place, one
                       a line, with tabs between them
  gate goargs <run>    prints the arguments of go test for a run: race, integration
  gate all --no-race   every step without the tests with race; its last line says so
  gate <any>  --strict-time  every time problem fails: no second run, no allowance for a
                       loaded machine (also NESTBOX_GATE_STRICT_TIME=1)

The text step also checks the messages of the commits since the merge base
with <base> (with all and a single step: main, else origin/main).

Exit code: 0 every step passed, 1 a step failed, 2 usage or setup error,
3 nothing failed but time budgets, 4 only the tests failed, and the host was short of
free disk or memory meanwhile.`

// The gate's exit codes.
const (
	exitPassed = 0
	exitFailed = 1
	exitUsage  = 2
	exitTime   = 3 // nothing failed but time budgets
	exitHost   = 4 // only the tests failed, on a host short of disk or memory
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	var words []string
	linux, budgets, noRace := false, true, false
	strict := strictTimeFromEnv(os.Getenv(strictTimeEnv))
	for _, a := range args {
		switch a {
		case "--linux":
			linux = true
		case "--no-budgets":
			// Used inside the Linux container: the budgets are set for the
			// development Mac, so elsewhere they are reported, not enforced.
			budgets = false
		case "--no-race":
			noRace = true
		case "--strict-time":
			strict = true
		case "-h", "--help", "help":
			fmt.Fprintln(stdout, usage)
			return 0
		default:
			if strings.HasPrefix(a, "-") {
				fmt.Fprintf(stderr, "gate: unknown flag %s\n%s\n", a, usage)
				return 2
			}
			words = append(words, a)
		}
	}
	if len(words) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	mode, rest := words[0], words[1:]
	if linux && mode != "all" {
		fmt.Fprintln(stderr, "gate: --linux goes with all only")
		return 2
	}

	if noRace && mode != "all" {
		fmt.Fprintln(stderr, "gate: --no-race goes with all only")
		return 2
	}

	e, err := newEnv(stdout)
	if err != nil {
		fmt.Fprintf(stderr, "gate: %v\n", err)
		return 2
	}
	e.budgets, e.strict, e.noRace = budgets, strict, noRace

	var steps []step
	base := defaultBase(e)
	switch mode {
	case "all":
		if len(rest) > 0 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		steps = allSteps(nil, base)
	case "auto":
		if len(rest) > 1 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		if len(rest) == 1 {
			base = rest[0]
		}
		sel, err := selectForChange(e, base)
		if err != nil {
			fmt.Fprintf(stderr, "gate: selection: %v\n", err)
			return 2
		}
		steps = allSteps(sel, base)
	case "fixed":
		if len(rest) > 0 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		if err := printFixed(e, stdout); err != nil {
			fmt.Fprintf(stderr, "gate: %v\n", err)
			return 2
		}
		return 0
	case "goargs":
		if len(rest) != 1 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		line, err := goArgs(rest[0])
		if err != nil {
			fmt.Fprintf(stderr, "gate: %v\n%s\n", err, usage)
			return 2
		}
		fmt.Fprintln(stdout, line)
		return 0
	default:
		if len(rest) > 0 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		for _, s := range allSteps(nil, base) {
			if s.name == mode {
				steps = []step{s}
			}
		}
		if steps == nil {
			fmt.Fprintf(stderr, "gate: unknown step %q\n%s\n", mode, usage)
			return 2
		}
	}
	if linux {
		steps = append(steps, step{"linux", stepLinux})
	}
	return runSteps(e, steps)
}

// allSteps lists the steps in the order they run. A nil selection means the
// whole tree; the commit messages checked are those since the merge base with
// base.
func allSteps(sel *selection, base string) []step {
	return []step{
		{"build", stepBuild},
		{"imports", stepImports},
		{"time", stepTime},
		{"definitions", stepDefinitions},
		{"logging", stepLogging},
		{"text", func(e *env, r *report) { stepText(e, r, base) }},
		{"tests", func(e *env, r *report) { stepTests(e, r, sel) }},
	}
}

// env is where the gate works: the repository root, the program's module and
// the gate's own module.
type env struct {
	root    string          // repository root
	goDir   string          // the program's Go module
	gateDir string          // this tool's module
	budgets bool            // enforce the time budgets (else report them)
	strict  bool            // every time problem fails: no second run, no allowance for a loaded machine
	noRace  bool            // leave the tests with race out
	limit   float64         // how long a test binary may run, in seconds; 0: packageLimit and packageRaceLimit
	free    func() hostFree // what the host has free; nil: read from the system
	partial bool            // the tree holds only some of the program's packages, as those of tests do: a row without one is no fault
	out     io.Writer

	// The program type-checked, loaded once for the definitions and
	// logging steps.
	typed    *typedModule
	typedErr error
}

func newEnv(out io.Writer) (*env, error) {
	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return nil, fmt.Errorf("not inside the repository (git rev-parse: %v)", err)
	}
	root := strings.TrimSpace(string(top))
	e := &env{root: root, goDir: filepath.Join(root, "go"), gateDir: filepath.Join(root, "tools", "gate"), budgets: true, out: out}
	if _, err := os.Stat(filepath.Join(e.goDir, "go.mod")); err != nil {
		return nil, fmt.Errorf("no program module: %v", err)
	}
	return e, nil
}

// command runs name with args in dir, with extra environment variables, and
// returns its combined output.
func (e *env) command(dir string, extraEnv []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

type step struct {
	name string
	run  func(*env, *report)
}

// report collects what one step found: failures fail the step, warnings and
// notes are shown.
type report struct {
	failures, warnings, notes []string

	times int    // how many of the failures are broken time budgets
	tests int    // how many are of tests that ran
	short string // what the host was short of while the tests ran, or ""
}

func (r *report) fail(format string, a ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, a...))
}

// failTest is fail for a test that ran.
func (r *report) failTest(format string, a ...any) {
	r.tests++
	r.fail(format, a...)
}

// failTime is fail for a broken time budget.
func (r *report) failTime(format string, a ...any) {
	r.times++
	r.fail(format, a...)
}

func (r *report) warn(format string, a ...any) {
	r.warnings = append(r.warnings, fmt.Sprintf(format, a...))
}
func (r *report) note(format string, a ...any) { r.notes = append(r.notes, fmt.Sprintf(format, a...)) }

// runSteps runs every step to the end, prints each one's result and returns
// the exit code. The last line says what was left out, and why a run that
// failed did so where no step and no test is at fault.
func runSteps(e *env, steps []step) int {
	start := time.Now()
	var failed []string
	code, short := exitPassed, ""
	for _, s := range steps {
		t0 := time.Now()
		var r report
		s.run(e, &r)
		for _, n := range r.notes {
			fmt.Fprintf(e.out, "  %s: %s\n", s.name, n)
		}
		for _, w := range r.warnings {
			fmt.Fprintf(e.out, "  %s: warning: %s\n", s.name, w)
		}
		for _, f := range r.failures {
			fmt.Fprintf(e.out, "  %s: FAIL: %s\n", s.name, f)
		}
		verdict := "ok"
		if len(r.failures) > 0 {
			verdict = "FAILED"
			failed = append(failed, s.name)
			because := exitFailed
			switch {
			case r.times == len(r.failures):
				because = exitTime
			case r.short != "" && r.times+r.tests == len(r.failures):
				because, short = exitHost, r.short
			}
			code = worse(code, because)
		}
		fmt.Fprintf(e.out, "gate: %-8s %s (%.1fs)\n", s.name, verdict, time.Since(t0).Seconds())
	}
	last := "all steps passed"
	if len(failed) > 0 {
		last = "FAILED: " + strings.Join(failed, ", ")
	}
	switch code {
	case exitTime:
		last += ", for time budgets alone"
	case exitHost:
		last += ", but the host was short of " + short + ": run it again with more free"
	}
	if e.noRace {
		last += "; left out: the tests with race"
	}
	fmt.Fprintf(e.out, "gate: %s (%.1fs)\n", last, time.Since(start).Seconds())
	return code
}

// worse is the exit code of a run whose steps gave a and b: a failed step
// outweighs a host that was short, and that outweighs a broken budget.
func worse(a, b int) int {
	for _, code := range []int{exitFailed, exitHost, exitTime} {
		if a == code || b == code {
			return code
		}
	}
	return exitPassed
}

// lastLines returns at most n trailing non-empty lines of s, indented, for a
// failure message.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = append([]string{"..."}, lines[len(lines)-n:]...)
	}
	return "\n      " + strings.Join(lines, "\n      ")
}

// firstLines is lastLines for the beginning of s.
func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = append(lines[:n:n], "...")
	}
	return "\n      " + strings.Join(lines, "\n      ")
}

// ends returns at most n lines from the start and n from the end of s, indented:
// a test says what went wrong first, and the logs it adds can be long.
func ends(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > 2*n {
		lines = slices.Concat(lines[:n], []string{"..."}, lines[len(lines)-n:])
	}
	return "\n      " + strings.Join(lines, "\n      ")
}
