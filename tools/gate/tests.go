package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// Time budgets, in seconds, on the development Mac.
const (
	unitBudget          = 2.0   // one unit package's tests
	unitRaceBudget      = 6.0   // the same with race
	componentBudget     = 10.0  // one component package's tests
	componentRaceBudget = 40.0  // the same with race
	programBudget       = 20.0  // the package of the whole program: it converts a release's data many times
	programRaceBudget   = 120.0 // the same with race
	testBudget          = 1.5   // one top-level test without race, unless marked slow
	totalBudget         = 120.0 // every selected unit and component test, without race
	integrationBudget   = 300.0 // the integration layer, run by gate all only
)

// How long one package's test binary may run, in seconds, before go test ends
// it and shows every goroutine: go test takes one limit for all packages. It
// is for a test that hangs and no budget, so it is far above each of them.
const (
	packageLimit     = 180.0
	packageRaceLimit = 600.0
)

// needsMark is the part of testBudget below which a test marked slow does not
// need its mark.
const needsMark = 1.0 / 3

// The integration layer: one package of black-box scenarios over the built
// executables. Its tests skip unless integrationSwitch is set, so a plain go
// test of the tree, and the gate's unit and component runs, pass over it;
// gate all runs it once more with the switch, after the other tests.
const (
	integrationPkg    = "./internal/app/integration"
	integrationSwitch = "NESTBOX_INTEGRATION=1"
)

// slowMark is the directive, in a test's doc comment, that lets the test run
// longer than testBudget; the reason follows it on the same line.
const slowMark = "//gate:slow"

type testResult struct {
	elapsed float64
	failed  bool
	skipped bool
	ended   bool // it passed, failed or was skipped: its last event came
	output  []string
}

// testNode is a test or one of its cases, for its time. What go test reports
// for one leaves out its cases that ran side by side, so the time from the
// begin of the first of them to the end of the last is added.
type testNode struct {
	run, paused, cont time.Time // it began, waited for its turn beside others, and went on
	elapsed           float64
	ended             bool // it passed, failed or was skipped
	cases             []*testNode
}

func (n *testNode) time() float64 {
	var from, to time.Time
	for _, c := range n.cases {
		if c.cont.IsZero() || c.paused.IsZero() {
			continue // not beside others: within the reported time
		}
		// The event of its end can come late, after the clean-up of the test it
		// belongs to; what it did before it waited is in that test's time.
		end := c.cont.Add(time.Duration(c.time()*float64(time.Second)) - c.paused.Sub(c.run))
		if from.IsZero() || c.cont.Before(from) {
			from = c.cont
		}
		if end.After(to) {
			to = end
		}
	}
	if !to.After(from) {
		return n.elapsed
	}
	return n.elapsed + to.Sub(from).Seconds()
}

// node takes in one event of a test or case for the times. A case belongs to
// the test or case with the longest name before a "/" of its own that ran: a
// name can hold a "/" itself.
func (p *pkgResult) node(ev testEvent) *testNode {
	n := p.nodes[ev.Test]
	if n == nil {
		n = &testNode{}
		p.nodes[ev.Test] = n
		for at := strings.LastIndex(ev.Test, "/"); at > 0; at = strings.LastIndex(ev.Test[:at], "/") {
			if of := p.nodes[ev.Test[:at]]; of != nil {
				of.cases = append(of.cases, n)
				break
			}
		}
	}
	switch ev.Action {
	case "run":
		n.run = ev.Time
	case "pause":
		n.paused = ev.Time
	case "cont":
		n.cont = ev.Time
	case "pass", "fail", "skip":
		n.elapsed, n.ended = ev.Elapsed, true
	}
	return n
}

type pkgResult struct {
	elapsed float64 // the tests' own time: see parseTestEvents
	failed  bool
	first   time.Time // the first event the test binary produced
	output  []string  // output outside any test
	down    []string  // what the test binary wrote from the panic on that ended it
	tests   map[string]*testResult
	nodes   map[string]*testNode // the tests and their cases by name
	result  bool                 // it passed, failed or was skipped, by an event of its own
	okIn    string               // the test or case that go test's word ok for the package was given to
}

type testRun struct {
	pkgs  map[string]*pkgResult
	build []string // build output
	stray []string // lines that are not test events
}

// testEvent is one line of go test -json.
type testEvent struct {
	Action     string
	Package    string
	ImportPath string
	Test       string
	Elapsed    float64
	Output     string
	Time       time.Time
}

// parseTestEvents reads go test -json output; only top-level tests are kept,
// since the budgets are per top-level test. A package's time is counted from
// the first event its test binary produced to its result, so the time the
// system takes to start a freshly built binary (on macOS a first-launch check
// that grows with the machine's load) is not charged to the package's tests;
// without timestamps it is the time go test reports.
func parseTestEvents(r io.Reader) *testRun {
	run := &testRun{pkgs: map[string]*pkgResult{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := sc.Text()
		var ev testEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil || ev.Action == "" {
			if strings.TrimSpace(line) != "" {
				run.stray = append(run.stray, line)
			}
			continue
		}
		if ev.Action == "build-output" {
			run.build = append(run.build, ev.Output)
			continue
		}
		if ev.Package == "" {
			continue
		}
		p := run.pkgs[ev.Package]
		if p == nil {
			p = &pkgResult{tests: map[string]*testResult{}, nodes: map[string]*testNode{}}
			run.pkgs[ev.Package] = p
		}
		if p.first.IsZero() && ev.Action != "start" && !ev.Time.IsZero() {
			p.first = ev.Time
		}
		switch ev.Action {
		case "output":
			if p.down != nil || goesDown(ev.Output) {
				p.down = append(p.down, ev.Output)
			}
		case "run", "cont", "pass":
			p.down = nil // it went on: only a test's own words
		}
		if ev.Test == "" {
			switch ev.Action {
			case "pass", "skip", "fail":
				p.result = true
			}
			switch ev.Action {
			case "output":
				p.output = append(p.output, ev.Output)
			case "pass", "skip":
				p.elapsed = ownTime(p, ev)
			case "fail":
				p.elapsed, p.failed = ownTime(p, ev), true
			}
			continue
		}
		if ev.Action == "output" && strings.HasPrefix(ev.Output, "ok  \t"+ev.Package+"\t") {
			p.okIn = ev.Test
		}
		n := p.node(ev)
		top, _, sub := strings.Cut(ev.Test, "/")
		t := p.tests[top]
		if t == nil {
			t = &testResult{}
			p.tests[top] = t
		}
		switch {
		case ev.Action == "output":
			t.output = append(t.output, ev.Output)
		case sub:
		case ev.Action == "pass" || ev.Action == "skip":
			t.elapsed, t.skipped, t.ended = n.time(), ev.Action == "skip", true
		case ev.Action == "fail":
			t.elapsed, t.failed, t.ended = n.time(), true, true
		}
	}
	return run
}

// goesDown reports whether an output line begins what a test binary writes when
// it goes down, as at go test's time limit.
func goesDown(line string) bool {
	return strings.HasPrefix(line, "panic: ") || strings.HasPrefix(line, "fatal error: ") || strings.HasPrefix(line, "SIGQUIT: ")
}

// timedOut begins the panic of a test binary at go test's time limit.
const timedOut = "panic: test timed out"

// ownTime is a package's time at its result event ev: from the first event
// of its test binary to ev, when both carry a time, else what go test
// reported.
func ownTime(p *pkgResult, ev testEvent) float64 {
	if p.first.IsZero() || ev.Time.IsZero() || ev.Time.Before(p.first) {
		return ev.Elapsed
	}
	return min(ev.Time.Sub(p.first).Seconds(), ev.Elapsed)
}

// packageClass says which budget a package's tests have: component for the
// core, the feature modules, app, the keeper (its tests run real services and
// wardens as processes), any package whose tests use the core harness, and any
// package whose tests start the stand-in Claude Code (they import fakeclaude),
// since starting a process takes time that follows the machine's load, and
// the stand-in's own package for the same reason; program for app, which puts
// all modules together; unit for the rest.
func packageClass(module string, p *listedPackage) string {
	if p.ImportPath == module+"/internal/app" {
		return "program"
	}
	switch classify(module, p.ImportPath).kind {
	case kindCore, kindFeature, kindApp, kindKeeper:
		return "component"
	}
	if p.ImportPath == module+"/internal/fakeclaude" {
		return "component" // its own tests start it as processes
	}
	for _, imp := range append(append([]string{}, p.TestImports...), p.XTestImports...) {
		if imp == module+"/internal/coretest" || imp == module+"/internal/fakeclaude" {
			return "component"
		}
	}
	return "unit"
}

// testsTime is the sum of the packages' own times (see parseTestEvents): the
// time the tests ran, without compiling, linking or starting the binaries.
func testsTime(run *testRun) float64 {
	total := 0.0
	for _, p := range run.pkgs {
		total += p.elapsed
	}
	return total
}

// budgetFinding is one budget a run broke: the text that fails the step, and
// the parts the allowance for a loaded machine words its warning from.
type budgetFinding struct {
	pkg     string // the package; empty for the total
	subject string // "the package P", "the test P T" or "the tests together"
	took    float64
	how     string // " alone" for a package run again by itself, " together" for the total
	budget  float64
	msg     string
}

// budgetProblems returns the text of every budget a run broke.
func budgetProblems(run *testRun, classes map[string]string, slow map[string]map[string]string, race bool) []string {
	var out []string
	for _, f := range budgetFindings(run, classes, slow, race) {
		out = append(out, f.msg)
	}
	return out
}

// budgetFindings returns every budget a run broke: each package's time by its
// class, and without race each top-level test over testBudget that is not
// marked slow and the packages' times together over totalBudget.
func budgetFindings(run *testRun, classes map[string]string, slow map[string]map[string]string, race bool) []budgetFinding {
	var out []budgetFinding
	if !race {
		if total := testsTime(run); total > totalBudget {
			out = append(out, budgetFinding{"", "the tests", total, " together", totalBudget,
				fmt.Sprintf("the tests took %.1fs together; the budget is %gs", total, totalBudget)})
		}
	}
	for _, path := range sortedPkgs(run) {
		p := run.pkgs[path]
		class := classes[path]
		budget := packageBudget(class, race)
		if class == "" {
			class = "unit"
		}
		if p.elapsed > budget {
			out = append(out, budgetFinding{path, "the package " + path, p.elapsed, " alone", budget,
				fmt.Sprintf("%s took %.1fs; the %s budget is %gs%s", path, p.elapsed, class, budget, raceWord(race))})
		}
		if race {
			continue
		}
		names := make([]string, 0, len(p.tests))
		for n := range p.tests {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			if el := p.tests[n].elapsed; el > testBudget && slow[path][n] == "" {
				out = append(out, budgetFinding{path, "the test " + path + " " + n, el, " alone", testBudget,
					fmt.Sprintf("%s %s took %.1fs; a single test may take %gs unless its doc comment has %q with the reason",
						path, n, el, testBudget, slowMark+" <reason>")})
			}
		}
	}
	return out
}

// packageBudget is the time one package's tests may take by its class.
func packageBudget(class string, race bool) float64 {
	switch {
	case class == "program" && race:
		return programRaceBudget
	case class == "program":
		return programBudget
	case class == "component" && race:
		return componentRaceBudget
	case class == "component":
		return componentBudget
	case race:
		return unitRaceBudget
	}
	return unitBudget
}

func raceWord(race bool) string {
	if race {
		return " with race"
	}
	return ""
}

func sortedPkgs(run *testRun) []string {
	out := make([]string, 0, len(run.pkgs))
	for p := range run.pkgs {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// slowMarksInFile returns the tests of one test file marked slow, with their
// reasons, and a problem for each mark that gives no reason.
func slowMarksInFile(name string, src []byte) (map[string]string, []string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, nil, err
	}
	marks := map[string]string{}
	var problems []string
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Recv != nil || fd.Doc == nil || !strings.HasPrefix(fd.Name.Name, "Test") {
			continue
		}
		for _, c := range fd.Doc.List {
			reason, ok := strings.CutPrefix(c.Text, slowMark)
			if !ok || (reason != "" && reason[0] != ' ') {
				continue
			}
			if reason = strings.TrimSpace(reason); reason == "" {
				problems = append(problems, fmt.Sprintf("%s: %s is marked slow without a reason", name, fd.Name.Name))
				continue
			}
			marks[fd.Name.Name] = reason
		}
	}
	return marks, problems, nil
}

// slowMarks reads the slow marks of every test file of the packages.
func slowMarks(e *env, pkgs map[string]*listedPackage) (map[string]map[string]string, []string) {
	all := map[string]map[string]string{}
	var problems []string
	for path, p := range pkgs {
		files, _ := filepath.Glob(filepath.Join(p.Dir, "*_test.go"))
		for _, f := range files {
			src, err := os.ReadFile(f)
			if err != nil {
				problems = append(problems, err.Error())
				continue
			}
			marks, probs, err := slowMarksInFile(rel(e, f), src)
			if err != nil {
				problems = append(problems, err.Error())
				continue
			}
			problems = append(problems, probs...)
			for n, reason := range marks {
				if all[path] == nil {
					all[path] = map[string]string{}
				}
				all[path][n] = reason
			}
		}
	}
	sort.Strings(problems)
	return all, problems
}

// needlessMarks names the tests marked slow that needed less than needsMark of
// the time every test may take, each with its time.
func needlessMarks(run *testRun, slow map[string]map[string]string) []string {
	var out []string
	for _, path := range sortedPkgs(run) {
		for _, n := range slices.Sorted(maps.Keys(run.pkgs[path].tests)) {
			t := run.pkgs[path].tests[n]
			if slow[path][n] != "" && t.ended && !t.skipped && !t.failed && t.elapsed < needsMark*testBudget {
				out = append(out, fmt.Sprintf("%s %s %.2fs", path, n, t.elapsed))
			}
		}
	}
	return out
}

// stepTimes reports the time problems of the step's runs. over counts those
// already reported as failures, so that a budget broken without race does not
// pass for a failed test when the race run is judged.
type stepTimes struct {
	e       *env
	r       *report
	classes map[string]string
	slow    map[string]map[string]string
	load    func() (float64, error)
	alone   func(path string, race bool) (*pkgResult, bool)
	over    int
}

// budget reports a broken budget: a failure, or only a warning where the
// budgets are not enforced.
func (s *stepTimes) budget(msg string) {
	if s.e.budgets {
		s.over++
		s.r.failTime("%s", msg)
	} else {
		s.r.warn("%s (reported only)", msg)
	}
}

// judge reports the time problems of a run; only when nothing but times has
// failed so far are the over-budget packages run again.
func (s *stepTimes) judge(run *testRun, race bool) int {
	if !s.e.budgets {
		for _, msg := range budgetProblems(run, s.classes, s.slow, race) {
			s.budget(msg)
		}
		return 0
	}
	j := s.e.timeJudge(len(s.r.failures) == s.over, func(path string) (*pkgResult, bool) { return s.alone(path, race) })
	j.load = s.load
	return j.judge(run, s.classes, s.slow, race, s.budget, func(m string) { s.r.warn("%s", m) })
}

// stepTests runs the selected unit and component tests without race (with
// the per-package, per-test and total budgets), then with race on the race
// selection (with the race budgets), then the gate's own tests when selected.
// A nil selection is every package.
func stepTests(e *env, r *report, sel *selection) {
	module, pkgs, err := loadPackages(e)
	if err != nil {
		r.fail("%v", err)
		return
	}
	classes := map[string]string{}
	for path, p := range pkgs {
		classes[path] = packageClass(module, p)
	}
	host := e.watchHost()
	defer func() { r.short = host.stop() }()
	slow, problems := slowMarks(e, pkgs)
	for _, p := range problems {
		r.fail("%s", p)
	}
	plain, race, gateSelf := []string{"./..."}, []string{"./..."}, true
	if sel != nil {
		plain, race, gateSelf = sel.plain, sel.race, sel.gate
		r.note("selected: %s", sel.why)
	}
	if e.noRace {
		race = nil
	}
	times := &stepTimes{e: e, r: r, classes: classes, slow: slow, load: systemLoad,
		alone: func(path string, race bool) (*pkgResult, bool) {
			again, ok := goTestAlone(e, r, path, race)
			return again.pkgs[path], ok && again.pkgs[path] != nil
		}}

	var kept []runResult
	if len(plain) > 0 {
		t0 := time.Now()
		run, ok := goTest(e, r, plain, false)
		kept = append(kept, resultOf("plain", run, classes))
		wall := time.Since(t0).Seconds()
		if ok {
			notJudged := times.judge(run, false)
			r.note("without race: %s; the tests' own time %.1fs (budget %gs), %.1fs with building; time problems not judged: %d",
				summarize(run), testsTime(run), totalBudget, wall, notJudged)
			if marks := needlessMarks(run, slow); len(marks) > 0 && e.budgets {
				r.warn("%d tests are marked %q and took less than %.2fs, so they need no mark here: %s",
					len(marks), slowMark, needsMark*testBudget, strings.Join(marks, ", "))
			}
		}
	}
	if len(race) > 0 {
		t0 := time.Now()
		run, ok := goTest(e, r, race, true)
		kept = append(kept, resultOf("race", run, classes))
		if ok {
			notJudged := times.judge(run, true)
			r.note("with race: %s; the tests' own time %.1fs, %.1fs with building; time problems not judged: %d",
				summarize(run), testsTime(run), time.Since(t0).Seconds(), notJudged)
		}
	}
	if len(plain) == 0 && len(race) == 0 {
		r.note("no program test selected")
	}
	if sel == nil {
		if run := stepIntegration(e, r, times.budget); run != nil {
			kept = append(kept, resultOf("integration", run, classes))
		}
		keepRuns(e, r, kept)
	}
	if gateSelf {
		if _, err := os.Stat(filepath.Join(e.gateDir, "go.mod")); err == nil {
			t0 := time.Now()
			if out, err := e.command(e.gateDir, nil, "go", "test", "-count=1", "./..."); err != nil {
				r.failTest("the gate's own tests:%s", lastLines(out, 40))
			} else {
				r.note("the gate's own tests passed in %.1fs", time.Since(t0).Seconds())
			}
		}
	}
}

// stepIntegration runs the integration layer, when the program has one,
// with its own budget: the layer's own time, from the first event of its test
// binary (so the executables it builds before its first scenario do not
// count, like the compiling of every other package). It returns the run, nil
// when there is no such layer.
func stepIntegration(e *env, r *report, budget func(string)) *testRun {
	if _, err := os.Stat(filepath.Join(e.goDir, integrationPkg)); err != nil {
		r.note("integration: no integration layer")
		return nil
	}
	t0 := time.Now()
	args := append([]string{"test", "-count=1", "-json", fmt.Sprintf("-timeout=%gs", 2*integrationBudget)}, integrationArgs()...)
	run, ok := goTestWith(e, r, append(args, integrationPkg), []string{integrationSwitch}, "in the integration layer")
	if !ok {
		return run
	}
	if msg := integrationBudgetProblem(run); msg != "" {
		budget(msg)
	}
	r.note("integration: %s; the layer's own time %.1fs (budget %gs), %.1fs with building", summarize(run),
		testsTime(run), integrationBudget, time.Since(t0).Seconds())
	return run
}

// integrationBudgetProblem says how the integration layer broke its budget,
// or "".
func integrationBudgetProblem(run *testRun) string {
	if total := testsTime(run); total > integrationBudget {
		return fmt.Sprintf("the integration layer took %.1fs; its budget is %gs", total, integrationBudget)
	}
	return ""
}

// goTest runs go test -json on the packages and reports every failure. It
// returns the parsed run and whether the run produced results to judge.
func goTest(e *env, r *report, pkgs []string, race bool) (*testRun, bool) {
	limit := packageLimit
	if race {
		limit = packageRaceLimit
	}
	if e.limit > 0 {
		limit = e.limit
	}
	args := []string{"test", "-count=1", "-json", fmt.Sprintf("-timeout=%gs", limit)}
	var extraEnv []string
	label := "without race"
	if race {
		args = append(args, raceArgs()...)
		extraEnv = raceEnv(os.Getenv("GORACE"))
		label = "with race"
	}
	return goTestWith(e, r, append(args, pkgs...), extraEnv, label)
}

// goTestAlone runs one package's tests again, by itself, as goTest does.
func goTestAlone(e *env, r *report, pkg string, race bool) (*testRun, bool) {
	return goTest(e, r, []string{pkg}, race)
}

// goTestWith runs go with args (a go test -json command) and extra
// environment variables, and reports every failure under label.
func goTestWith(e *env, r *report, args, extraEnv []string, label string) (*testRun, bool) {
	out, err := e.command(e.goDir, extraEnv, "go", args...)
	run := parseTestEvents(strings.NewReader(out))
	failed := e.reportFailures(r, run, label)
	if err != nil && !failed {
		r.failTest("go test %s: %v:%s", label, err, lastLines(strings.Join(append(run.build, run.stray...), "\n"), 20))
		return run, false
	}
	return run, len(run.pkgs) > 0
}

// reportFailures reports every failure of a run under label, and whether there
// was one.
func (e *env) reportFailures(r *report, run *testRun, label string) bool {
	failed := false
	for _, path := range sortedPkgs(run) {
		p := run.pkgs[path]
		if !p.failed {
			if msg := p.vanished(); msg != "" {
				failed = true
				r.failTest("%s passed %s, but %s", path, label, msg)
			}
			continue
		}
		failed = true
		names := make([]string, 0)
		for n, t := range p.tests {
			if t.failed {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		for _, n := range names {
			r.failTest("%s %s failed %s:%s", path, n, label, ends(strings.Join(p.tests[n].output, ""), 15))
		}
		// The events give a panic to the test that wrote last, which has no
		// result then: at the time limit none of the tests failed.
		if len(p.down) > 0 && (len(names) == 0 || strings.HasPrefix(p.down[0], timedOut)) {
			r.failTest("%s went down %s%s:%s", path, label, e.keepDown(r, path, label, p.down), firstLines(strings.Join(p.down, ""), 15))
			continue
		}
		if len(names) == 0 {
			r.failTest("%s failed %s outside any test:%s", path, label,
				lastLines(strings.Join(append(append([]string{}, run.build...), p.output...), ""), 20))
		}
	}
	return failed
}

// vanished says which tests and cases of a package that passed began and have no end, ""
// when there is none. A test that replaces its own process by a program that ends well, or
// ends it with 0 past the testing package, leaves such a package: go test says ok for it,
// whatever had not run by then. The events give that ok, and the package's result, to the
// test that ran last, so its end is none, and the package has no result of its own. Those
// that ran are named first, one of them did it; the others waited for their turn.
func (p *pkgResult) vanished() string {
	if !p.result && p.okIn == "" {
		return "" // go test itself came to no end, which is told as its error
	}
	var ran, waited []string
	for name, n := range p.nodes {
		switch {
		case n.ended && (p.result || name != p.okIn):
		case !n.paused.IsZero() && n.cont.IsZero():
			waited = append(waited, name)
		default:
			ran = append(ran, name)
		}
	}
	if len(ran)+len(waited) == 0 {
		return ""
	}
	some := func(names []string) string {
		sort.Strings(names)
		if more := len(names) - 10; more > 0 {
			return strings.Join(names[:10], ", ") + fmt.Sprintf(" and %d more", more)
		}
		return strings.Join(names, ", ")
	}
	msg := fmt.Sprintf("%d of the %d tests and cases that began have no end, so its process did not end by itself.", len(ran)+len(waited), len(p.nodes))
	if len(ran) > 0 {
		msg += " Under way: " + some(ran) + "."
	}
	if len(waited) > 0 {
		msg += " Waiting: " + some(waited) + "."
	}
	return msg
}

// keepDown writes all that a test binary wrote when it went down, every
// goroutine among it, to a file of build/gate (ignored by git), and says where.
func (e *env) keepDown(r *report, path, label string, down []string) string {
	name := filepath.Join("build", "gate", strings.NewReplacer("/", "-", " ", "-").Replace(path+" "+label)+".txt")
	err := os.MkdirAll(filepath.Join(e.root, "build", "gate"), 0o755)
	if err == nil {
		err = os.WriteFile(filepath.Join(e.root, name), []byte(strings.Join(down, "")), 0o644)
	}
	if err != nil {
		r.warn("what %s wrote when it went down was not kept: %v", path, err)
		return ""
	}
	return " (the whole of it is in " + name + ")"
}

// raceEnv is the environment of the race run: the race runtime's sleep of a
// second before a test binary exits is turned off, so it is not charged to
// each package (a race found during a test fails that test before then); a
// GORACE setting of the caller's comes after it and wins.
func raceEnv(gorace string) []string {
	return []string{"GORACE=" + strings.TrimSpace("atexit_sleep_ms=0 "+gorace)}
}

func summarize(run *testRun) string {
	tests := 0
	slowest, slowestEl := "", 0.0
	for path, p := range run.pkgs {
		tests += len(p.tests)
		if p.elapsed > slowestEl {
			slowest, slowestEl = path, p.elapsed
		}
	}
	s := fmt.Sprintf("%d packages, %d tests", len(run.pkgs), tests)
	if slowest != "" {
		s += fmt.Sprintf(", slowest %s %.1fs", slowest, slowestEl)
	}
	return s
}
