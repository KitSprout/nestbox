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
  gate <any>  --strict-time  every time problem fails: no second run, no allowance for a
                       loaded machine (also NESTBOX_GATE_STRICT_TIME=1)

The text step also checks the messages of the commits since the merge base
with <base> (with all and a single step: main, else origin/main).

Exit code: 0 every step passed, 1 a step failed, 2 usage or setup error.`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	var words []string
	linux, budgets := false, true
	strict := strictTimeFromEnv(os.Getenv(strictTimeEnv))
	for _, a := range args {
		switch a {
		case "--linux":
			linux = true
		case "--no-budgets":
			// Used inside the Linux container: the budgets are set for the
			// development Mac, so elsewhere they are reported, not enforced.
			budgets = false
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

	e, err := newEnv(stdout)
	if err != nil {
		fmt.Fprintf(stderr, "gate: %v\n", err)
		return 2
	}
	e.budgets, e.strict = budgets, strict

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
	if runSteps(e, steps) {
		return 0
	}
	return 1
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
	root    string // repository root
	goDir   string // the program's Go module
	gateDir string // this tool's module
	budgets bool   // enforce the time budgets (else report them)
	strict  bool   // every time problem fails: no second run, no allowance for a loaded machine
	partial bool   // the tree holds only some of the program's packages, as those of tests do: a row without one is no fault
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
}

func (r *report) fail(format string, a ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, a...))
}
func (r *report) warn(format string, a ...any) {
	r.warnings = append(r.warnings, fmt.Sprintf(format, a...))
}
func (r *report) note(format string, a ...any) { r.notes = append(r.notes, fmt.Sprintf(format, a...)) }

// runSteps runs every step to the end, prints each one's result and returns
// whether all passed.
func runSteps(e *env, steps []step) bool {
	start := time.Now()
	var failed []string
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
		}
		fmt.Fprintf(e.out, "gate: %-8s %s (%.1fs)\n", s.name, verdict, time.Since(t0).Seconds())
	}
	took := time.Since(start).Seconds()
	if len(failed) > 0 {
		fmt.Fprintf(e.out, "gate: FAILED: %s (%.1fs)\n", strings.Join(failed, ", "), took)
		return false
	}
	fmt.Fprintf(e.out, "gate: all steps passed (%.1fs)\n", took)
	return true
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
