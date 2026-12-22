package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// testResults is what a run of every test leaves for tools/report, in
// build/gate/tests.json (ignored by git).
type testResults struct {
	Schema     int         `json:"schema"`
	MeasuredAt string      `json:"measured_at"`
	OS         string      `json:"os"`
	Commit     string      `json:"commit"`
	Changed    bool        `json:"changed"` // the program's module, go/, differed from the commit
	Runs       []runResult `json:"runs"`
}

// runResult is one run of the tests: plain, race or integration.
type runResult struct {
	Kind    string  `json:"kind"`
	Passed  int     `json:"passed"`
	Failed  int     `json:"failed"`
	Skipped int     `json:"skipped"`
	Seconds float64 `json:"seconds"`            // the tests' own time
	Budget  float64 `json:"budget_s,omitempty"` // for all of it together; 0: none
	// Packages are absent for the integration layer, which is one package.
	Packages []packageTime `json:"packages,omitempty"`
}

type packageTime struct {
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
	Budget  float64 `json:"budget_s"`
}

func resultOf(kind string, run *testRun, classes map[string]string) runResult {
	hundredths := func(s float64) float64 { return math.Round(s*100) / 100 }
	res := runResult{Kind: kind, Seconds: hundredths(testsTime(run)),
		Budget: map[string]float64{"plain": totalBudget, "integration": integrationBudget}[kind]}
	for _, path := range sortedPkgs(run) {
		p := run.pkgs[path]
		failed := 0
		for _, t := range p.tests {
			switch {
			case t.failed, !t.ended: // one that never ended went down with its package
				failed++
			case t.skipped:
				res.Skipped++
			default:
				res.Passed++
			}
		}
		if p.failed && failed == 0 {
			failed = 1 // it failed outside any test, as when it does not compile
		}
		res.Failed += failed
		if kind != "integration" {
			res.Packages = append(res.Packages, packageTime{path, hundredths(p.elapsed), packageBudget(classes[path], kind == "race")})
		}
	}
	return res
}

// keepRuns writes the runs of a whole tests step. A run inside the Linux
// container, whose times are not judged, leaves the host's results alone.
func keepRuns(e *env, r *report, runs []runResult) {
	if !e.budgets {
		return
	}
	res := testResults{Schema: 1, MeasuredAt: time.Now().UTC().Format(time.RFC3339), OS: runtime.GOOS, Runs: runs}
	if out, err := e.command(e.root, nil, "git", "rev-parse", "--short", "HEAD"); err == nil {
		res.Commit = strings.TrimSpace(out)
	}
	if out, err := e.command(e.root, nil, "git", "status", "--porcelain", "--", "go"); err == nil {
		res.Changed = strings.TrimSpace(out) != ""
	}
	if err := e.keepResults(res); err != nil {
		r.warn("the results for tools/report were not kept: %v", err)
	}
}

func (e *env) keepResults(res testResults) error {
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Join(e.root, "build", "gate")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "tests.json"), append(b, '\n'), 0o644)
}
