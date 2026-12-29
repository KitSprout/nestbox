package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func jsonLines(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

func TestParseTestEvents(t *testing.T) {
	out := jsonLines(
		`{"Action":"start","Package":"nestbox/internal/a"}`,
		`{"Action":"run","Package":"nestbox/internal/a","Test":"TestOne"}`,
		`{"Action":"output","Package":"nestbox/internal/a","Test":"TestOne","Output":"    a_test.go:9: boom\n"}`,
		`{"Action":"fail","Package":"nestbox/internal/a","Test":"TestOne","Elapsed":0.5}`,
		`{"Action":"run","Package":"nestbox/internal/a","Test":"TestTwo/sub"}`,
		`{"Action":"pass","Package":"nestbox/internal/a","Test":"TestTwo/sub","Elapsed":1.5}`,
		`{"Action":"pass","Package":"nestbox/internal/a","Test":"TestTwo","Elapsed":1.6}`,
		`{"Action":"fail","Package":"nestbox/internal/a","Elapsed":2.25}`,
		`{"Action":"output","Package":"nestbox/internal/b","Output":"?   \tnestbox/internal/b\t[no test files]\n"}`,
		`{"Action":"skip","Package":"nestbox/internal/b","Elapsed":0}`,
		`not json: a build error line`,
	)
	run := parseTestEvents(strings.NewReader(out))
	a := run.pkgs["nestbox/internal/a"]
	if a == nil || !a.failed || a.elapsed != 2.25 {
		t.Fatalf("package a = %+v", a)
	}
	if one := a.tests["TestOne"]; one == nil || !one.failed || !strings.Contains(strings.Join(one.output, ""), "boom") {
		t.Errorf("TestOne = %+v", one)
	}
	if two := a.tests["TestTwo"]; two == nil || two.failed || two.elapsed != 1.6 {
		t.Errorf("TestTwo = %+v", two)
	}
	if _, ok := a.tests["TestTwo/sub"]; ok {
		t.Error("a subtest is recorded as a top-level test")
	}
	if b := run.pkgs["nestbox/internal/b"]; b == nil || b.failed {
		t.Errorf("package b = %+v", b)
	}
	if len(run.stray) != 1 {
		t.Errorf("stray lines %q, want the one non-JSON line", run.stray)
	}
}

func TestBudgets(t *testing.T) {
	// Times in milliseconds.
	mk := func(pkgMillis int, tests map[string]int) *pkgResult {
		p := &pkgResult{elapsed: float64(pkgMillis) / 1000, tests: map[string]*testResult{}}
		for n, ms := range tests {
			p.tests[n] = &testResult{elapsed: float64(ms) / 1000}
		}
		return p
	}
	run := &testRun{pkgs: map[string]*pkgResult{
		"u/fast":   mk(1900, map[string]int{"TestA": 900}),
		"u/slow":   mk(2100, nil),
		"c/ok":     mk(9500, map[string]int{"TestMarked": 3000, "TestQuick": 200}),
		"c/over":   mk(10500, map[string]int{"TestLong": 1200}),
		"u/racing": mk(5900, nil),
	}}
	classes := map[string]string{"u/fast": "unit", "u/slow": "unit", "c/ok": "component", "c/over": "component", "u/racing": "unit"}
	slow := map[string]map[string]string{"c/ok": {"TestMarked": "waits for a real process to start"}}

	got := strings.Join(budgetProblems(run, classes, slow, false), "\n")
	for _, want := range []string{"u/slow took 2.1s; the unit budget is 2s", "c/over took 10.5s; the component budget is 10s",
		"c/over TestLong took 1.2s", "u/racing took 5.9s"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, not := range []string{"u/fast", "c/ok"} {
		if strings.Contains(got, not+" ") {
			t.Errorf("%s reported:\n%s", not, got)
		}
	}

	race := strings.Join(budgetProblems(run, classes, slow, true), "\n")
	if race != "" {
		t.Errorf("race budgets: got\n%s\nwant nothing (unit 6s, component 40s, no per-test limit)", race)
	}
}

// The total budget is the packages' own times added up, not the wall time
// around go test, which includes compiling and starting the binaries.
func TestTotalBudgetCountsOnlyTheTestsTime(t *testing.T) {
	run := &testRun{pkgs: map[string]*pkgResult{}}
	classes := map[string]string{}
	for i := range 13 {
		path := fmt.Sprintf("c/p%d", i)
		run.pkgs[path] = &pkgResult{elapsed: 9.5, tests: map[string]*testResult{}}
		classes[path] = "component"
	}
	if got, want := strings.Join(budgetProblems(run, classes, nil, false), "\n"), "the tests took 123.5s together; the budget is 120s"; got != want {
		t.Errorf("problems %q, want %q", got, want)
	}
	if got := budgetProblems(run, classes, nil, true); len(got) != 0 {
		t.Errorf("with race: %q, want nothing (the total is without race)", got)
	}
	delete(run.pkgs, "c/p0")
	if got := budgetProblems(run, classes, nil, false); len(got) != 0 {
		t.Errorf("85.5s together: %q, want nothing", got)
	}
}

func TestRaceRunSkipsTheExitSleep(t *testing.T) {
	if got := raceEnv(""); len(got) != 1 || got[0] != "GORACE=atexit_sleep_ms=0" {
		t.Errorf("raceEnv(\"\") = %q", got)
	}
	if got := raceEnv("halt_on_error=1"); got[0] != "GORACE=atexit_sleep_ms=0 halt_on_error=1" {
		t.Errorf("raceEnv kept the caller's setting wrongly: %q", got)
	}
}

func TestSlowMarksComeFromTheTestsDocComment(t *testing.T) {
	src := `package a

import "testing"

// TestMarked starts a real process.
//
//gate:slow waits for a real process to start
func TestMarked(t *testing.T) {}

//gate:slow
func TestNoReason(t *testing.T) {}

// gate:slow with a space is a plain comment
func TestPlain(t *testing.T) {}
`
	marks, problems, err := slowMarksInFile("a_test.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if marks["TestMarked"] != "waits for a real process to start" || len(marks) != 1 {
		t.Errorf("marks %q", marks)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "TestNoReason") {
		t.Errorf("problems %q, want one for the mark without a reason", problems)
	}
}

func TestPackageClass(t *testing.T) {
	const m = "nestbox"
	for path, want := range map[string]string{
		m + "/internal/clock":    "unit",
		m + "/internal/cli":      "unit",
		m + "/internal/core":     "component",
		m + "/internal/folders":  "component",
		m + "/internal/app":      "program",
		m + "/internal/settings": "unit",
		m + "/internal/keeper":   "component",
	} {
		if got := packageClass(m, &listedPackage{ImportPath: path}); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
	p := &listedPackage{ImportPath: m + "/internal/sysinfo", XTestImports: []string{m + "/internal/coretest"}}
	if got := packageClass(m, p); got != "component" {
		t.Errorf("a package whose tests use the core harness: %s, want component", got)
	}
	// Tests that start the stand-in Claude Code as a process take time that
	// follows the machine's load, so they have the component budget.
	p = &listedPackage{ImportPath: m + "/internal/claudecli", TestImports: []string{m + "/internal/fakeclaude"}}
	if got := packageClass(m, p); got != "component" {
		t.Errorf("a package whose tests start the stand-in Claude Code: %s, want component", got)
	}
	// The stand-in's own tests start it as processes too.
	if got := packageClass(m, &listedPackage{ImportPath: m + "/internal/fakeclaude"}); got != "component" {
		t.Errorf("the stand-in's own package: %s, want component", got)
	}
	p = &listedPackage{ImportPath: m + "/internal/download", TestImports: []string{m + "/internal/fakerelease"}}
	if got := packageClass(m, p); got != "unit" {
		t.Errorf("a package whose tests use other test support: %s, want unit", got)
	}
}

// The step on a planted module: a failing test, a slow test and a clean
// package, with the budgets enforced; then the same run with budgets only
// reported.
func TestTestsStepOnAPlantedModule(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"go/go.mod":                   fixtureGoMod,
		"go/internal/clock/c.go":      "package clock\n",
		"go/internal/clock/c_test.go": "package clock\n\nimport \"testing\"\n\nfunc TestFine(t *testing.T) {}\n",
		"go/internal/layout/l.go":     "package layout\n",
		"go/internal/layout/l_test.go": "package layout\n\nimport \"testing\"\n\n" +
			"func TestBroken(t *testing.T) { t.Fatal(\"planted failure\") }\n",
		"go/internal/logx/x.go": "package logx\n",
		// A test over the one-second limit for a single test.
		"go/internal/logx/x_test.go": "package logx\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\n" +
			"func TestSlow(t *testing.T) { time.Sleep(1200 * time.Millisecond) }\n",
	}
	e := fixture(t, files)
	var r report
	stepTests(e, &r, nil)
	wantFailure(t, &r, "nestbox/internal/layout", "TestBroken", "planted failure")
	wantFailure(t, &r, "nestbox/internal/logx TestSlow took")
	for _, f := range r.failures {
		// A loaded machine may push a package over its budget; only a
		// test failure of the clean package is wrong here.
		if strings.Contains(f, "internal/clock") && strings.Contains(f, " failed ") {
			t.Errorf("clean package reported: %s", f)
		}
	}

	e.budgets = false
	r = report{}
	stepTests(e, &r, &selection{plain: []string{"./..."}, why: "without race only"})
	for _, f := range r.failures {
		if strings.Contains(f, "TestSlow") {
			t.Errorf("budget enforced although only reported: %s", f)
		}
	}
	found := false
	for _, w := range r.warnings {
		found = found || strings.Contains(w, "TestSlow")
	}
	if !found {
		t.Errorf("warnings %q, want the slow test reported", r.warnings)
	}
}

func TestPackageTimeLeavesOutTheBinarysStart(t *testing.T) {
	out := jsonLines(
		`{"Time":"2026-12-12T10:00:00Z","Action":"start","Package":"nestbox/internal/a"}`,
		`{"Time":"2026-12-12T10:00:01.5Z","Action":"run","Package":"nestbox/internal/a","Test":"TestOne"}`,
		`{"Time":"2026-12-12T10:00:01.7Z","Action":"pass","Package":"nestbox/internal/a","Test":"TestOne","Elapsed":0.2}`,
		`{"Time":"2026-12-12T10:00:01.8Z","Action":"pass","Package":"nestbox/internal/a","Elapsed":1.8}`,
		`{"Action":"start","Package":"nestbox/internal/b"}`,
		`{"Action":"pass","Package":"nestbox/internal/b","Elapsed":1.25}`,
	)
	run := parseTestEvents(strings.NewReader(out))
	if a := run.pkgs["nestbox/internal/a"]; a == nil || a.elapsed < 0.29 || a.elapsed > 0.31 {
		t.Errorf("package a elapsed = %+v, want 0.3s: from its first test event to its result", a)
	}
	if b := run.pkgs["nestbox/internal/b"]; b == nil || b.elapsed != 1.25 {
		t.Errorf("package b elapsed = %+v, want go test's 1.25s when events carry no time", b)
	}
}

func TestTheIntegrationLayerRunsOnlyOnTheWholeTreeWithItsOwnBudget(t *testing.T) {
	t.Parallel()
	// The layer's test fails unless the gate turns it on; a plain run skips it.
	layer := "package integration\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n" +
		"func TestScenario(t *testing.T) {\n\tif os.Getenv(\"NESTBOX_INTEGRATION\") != \"1\" {\n\t\tt.Skip(\"off\")\n\t}\n" +
		"\tt.Fatal(\"planted scenario failure\")\n}\n"
	files := map[string]string{
		"go/go.mod":                             fixtureGoMod,
		"go/internal/clock/c.go":                "package clock\n",
		"go/internal/clock/c_test.go":           "package clock\n\nimport \"testing\"\n\nfunc TestFine(t *testing.T) {}\n",
		"go/internal/app/integration/i_test.go": layer,
	}
	e := fixture(t, files)
	var r report
	stepTests(e, &r, nil)
	wantFailure(t, &r, "nestbox/internal/app/integration", "TestScenario", "integration", "planted scenario failure")
	noted := false
	for _, n := range r.notes {
		noted = noted || strings.Contains(n, "integration:") && strings.Contains(n, "budget 300s")
	}
	if !noted {
		t.Errorf("notes %q, want the layer's time against its budget", r.notes)
	}

	// A selection (gate auto) never runs the layer.
	r = report{}
	stepTests(e, &r, &selection{plain: []string{"./..."}, why: "changed packages"})
	for _, f := range r.failures {
		if strings.Contains(f, "planted scenario failure") {
			t.Errorf("the integration layer ran on a selection: %s", f)
		}
	}
}

func TestTheIntegrationBudgetIsTheLayersOwnTime(t *testing.T) {
	run := &testRun{pkgs: map[string]*pkgResult{"nestbox/internal/app/integration": {elapsed: 301}}}
	if p := integrationBudgetProblem(run); !strings.Contains(p, "301.0s") || !strings.Contains(p, "300s") {
		t.Errorf("problem %q", p)
	}
	run.pkgs["nestbox/internal/app/integration"].elapsed = 299
	if p := integrationBudgetProblem(run); p != "" {
		t.Errorf("problem %q under the budget", p)
	}
}

// A test binary that goes down gives its panic to the test that wrote last, which
// never ends, and one that hung is not known from it.
func TestAPackageThatHungIsShownWithTheTestsThatRanThen(t *testing.T) {
	out := func(pkg, test, text string) string {
		return fmt.Sprintf(`{"Action":"output","Package":%q,"Test":%q,"Output":%q}`, pkg, test, text)
	}
	const hung, crashed = "nestbox/internal/hung", "nestbox/internal/crashed"
	run := parseTestEvents(strings.NewReader(jsonLines(
		`{"Action":"run","Package":"nestbox/internal/hung","Test":"TestWritesOfAPanic"}`,
		out(hung, "TestWritesOfAPanic", "panic: is only a word here\n"),
		`{"Action":"pass","Package":"nestbox/internal/hung","Test":"TestWritesOfAPanic","Elapsed":0.1}`,
		`{"Action":"run","Package":"nestbox/internal/hung","Test":"TestFails"}`,
		out(hung, "TestFails", "    a_test.go:9: boom\n"),
		`{"Action":"fail","Package":"nestbox/internal/hung","Test":"TestFails","Elapsed":0.1}`,
		`{"Action":"run","Package":"nestbox/internal/hung","Test":"TestHangs"}`,
		`{"Action":"run","Package":"nestbox/internal/hung","Test":"TestWroteLast"}`,
		out(hung, "TestWroteLast", "panic: test timed out after 10m0s\n"),
		out(hung, "TestWroteLast", "\trunning tests:\n"),
		out(hung, "TestWroteLast", "\t\tTestHangs (10m0s)\n"),
		out(hung, "TestWroteLast", strings.Repeat("goroutine 7 [running]:\n", 100)),
		out(hung, "TestWroteLast", "os.ReadFile(...)\n"),
		out(hung, "", "FAIL\tnestbox/internal/hung\t600.1s\n"),
		`{"Action":"fail","Package":"nestbox/internal/hung","Elapsed":600.1}`,
		`{"Action":"run","Package":"nestbox/internal/crashed","Test":"TestPanics"}`,
		out(crashed, "TestPanics", "panic: a nil map\n"),
		`{"Action":"fail","Package":"nestbox/internal/crashed","Test":"TestPanics","Elapsed":0.1}`,
		`{"Action":"fail","Package":"nestbox/internal/crashed","Elapsed":0.2}`,
	)))
	e, r := &env{root: t.TempDir()}, &report{}
	if !e.reportFailures(r, run, "without race") {
		t.Fatal("no failure reported")
	}
	if len(r.failures) != 3 {
		t.Fatalf("%d failures, want the crash, the failed test and the hang:\n%s", len(r.failures), strings.Join(r.failures, "\n"))
	}
	if got := r.failures[0]; !strings.Contains(got, "TestPanics failed without race") || !strings.Contains(got, "a nil map") {
		t.Errorf("a test that panicked: %s", got)
	}
	if got := r.failures[1]; !strings.Contains(got, "TestFails failed without race") {
		t.Errorf("the failed test: %s", got)
	}
	got := r.failures[2]
	for _, want := range []string{hung + " went down without race", "test timed out after 10m0s", "TestHangs (10m0s)"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in: %s", want, got)
		}
	}
	if strings.Contains(got, "only a word") || strings.Count(got, "\n") > 20 {
		t.Errorf("more than the beginning of the panic: %s", got)
	}
	kept, err := os.ReadFile(filepath.Join(e.root, "build", "gate", "nestbox-internal-hung-without-race.txt"))
	if err != nil || !strings.HasPrefix(string(kept), "panic: test timed out") || !strings.Contains(string(kept), "os.ReadFile") {
		t.Errorf("the whole of it: %q, %v", kept, err)
	}
}
