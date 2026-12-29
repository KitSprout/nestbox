package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func pkgWith(elapsed float64, tests map[string]float64) *pkgResult {
	p := &pkgResult{elapsed: elapsed, tests: map[string]*testResult{}}
	for n, el := range tests {
		p.tests[n] = &testResult{elapsed: el}
	}
	return p
}

// judgeFixture is a run with one component package over its budget, and a
// judge whose rerun gives the package the times in again (one per call).
type judgeFixture struct {
	run     *testRun
	classes map[string]string
	reruns  []string
	budgets []string
	warns   []string
}

func (f *judgeFixture) judge(j *timeJudge, again ...*pkgResult) int {
	j.rerun = func(path string) (*pkgResult, bool) {
		f.reruns = append(f.reruns, path)
		if len(again) == 0 {
			return nil, false
		}
		res := again[0]
		again = again[1:]
		return res, true
	}
	return j.judge(f.run, f.classes, nil, false,
		func(m string) { f.budgets = append(f.budgets, m) },
		func(m string) { f.warns = append(f.warns, m) })
}

func newJudgeFixture(elapsed float64) *judgeFixture {
	return &judgeFixture{
		run:     &testRun{pkgs: map[string]*pkgResult{"c/keeper": pkgWith(elapsed, nil), "c/fine": pkgWith(1, nil)}},
		classes: map[string]string{"c/keeper": "component", "c/fine": "component"},
	}
}

func loadOf(v float64) func() (float64, error) { return func() (float64, error) { return v, nil } }

func TestOverBudgetPackageIsRunAgainAloneAndJudgedOnTheSecondRun(t *testing.T) {
	f := newJudgeFixture(14)
	j := &timeJudge{cpus: 10, load: loadOf(15)}
	if n := f.judge(j, pkgWith(8, nil)); n != 0 {
		t.Errorf("not judged = %d, want 0", n)
	}
	if strings.Join(f.reruns, ",") != "c/keeper" {
		t.Errorf("reruns %q, want only the over-budget package", f.reruns)
	}
	if len(f.budgets)+len(f.warns) != 0 || f.run.pkgs["c/keeper"].elapsed != 8 {
		t.Errorf("budgets %q warns %q elapsed %v: the second run should have been judged and passed", f.budgets, f.warns, f.run.pkgs["c/keeper"].elapsed)
	}
}

func TestNoRerunWhenNothingIsOverBudget(t *testing.T) {
	f := newJudgeFixture(8)
	f.judge(&timeJudge{cpus: 10, load: loadOf(15)})
	if len(f.reruns) != 0 || len(f.budgets)+len(f.warns) != 0 {
		t.Errorf("reruns %q budgets %q warns %q", f.reruns, f.budgets, f.warns)
	}
}

func TestStillOverBudgetOnALoadedMachineIsAWarning(t *testing.T) {
	f := newJudgeFixture(14)
	n := f.judge(&timeJudge{cpus: 10, load: loadOf(7)}, pkgWith(11, nil))
	want := "time not judged: the machine was loaded (load 7.0 on 10 CPUs); the package c/keeper took 11.0s alone against a budget of 10s"
	if n != 1 || len(f.budgets) != 0 || len(f.warns) != 1 || f.warns[0] != want {
		t.Errorf("n %d budgets %q warns %q, want warning %q", n, f.budgets, f.warns, want)
	}
}

func TestStillOverBudgetBelowTheThresholdFails(t *testing.T) {
	just := 7.0
	f := newJudgeFixture(14)
	n := f.judge(&timeJudge{cpus: 10, load: loadOf(just - 0.1)}, pkgWith(11, nil))
	if n != 0 || len(f.warns) != 0 || len(f.budgets) != 1 || !strings.Contains(f.budgets[0], "c/keeper took 11.0s; the component budget is 10s") {
		t.Errorf("n %d budgets %q warns %q", n, f.budgets, f.warns)
	}
}

func TestUnreadableLoadAndStrictTimeBehaveStrict(t *testing.T) {
	for name, j := range map[string]*timeJudge{
		"unreadable": {cpus: 10, load: func() (float64, error) { return 0, errors.New("no load") }},
		"strict":     {cpus: 10, load: loadOf(30), strict: true},
	} {
		f := newJudgeFixture(14)
		n := f.judge(j, pkgWith(11, nil))
		if n != 0 || len(f.warns) != 0 || len(f.budgets) != 1 {
			t.Errorf("%s: n %d budgets %q warns %q", name, n, f.budgets, f.warns)
		}
		if name == "strict" && len(f.reruns) != 0 {
			t.Errorf("strict time reran %q; every problem fails at once", f.reruns)
		}
	}
}

func TestSingleTestOverBudgetIsJudgedOnTheSecondRun(t *testing.T) {
	f := newJudgeFixture(8)
	f.run.pkgs["c/keeper"].tests = map[string]*testResult{"TestSlow": {elapsed: 1.9}}
	n := f.judge(&timeJudge{cpus: 10, load: loadOf(9)}, pkgWith(8, map[string]float64{"TestSlow": 1.7}))
	if n != 1 || len(f.warns) != 1 || !strings.Contains(f.warns[0], "the test c/keeper TestSlow took 1.7s alone against a budget of 1.5s") {
		t.Errorf("n %d budgets %q warns %q", n, f.budgets, f.warns)
	}
}

func TestFailedRerunLeavesTheTimeProblemFailing(t *testing.T) {
	f := newJudgeFixture(14)
	f.judge(&timeJudge{cpus: 10, load: loadOf(30)}) // the rerun gives no result
	if len(f.budgets) != 1 || len(f.warns) != 0 {
		t.Errorf("budgets %q warns %q", f.budgets, f.warns)
	}
}

func TestABudgetBrokenWithoutRaceStillLetsTheRacePackagesRunAgain(t *testing.T) {
	r := &report{}
	var alone []string
	s := &stepTimes{e: &env{budgets: true}, r: r, load: loadOf(0), classes: map[string]string{"c/cli": "component"},
		alone: func(path string, race bool) (*pkgResult, bool) {
			alone = append(alone, fmt.Sprint(path, " ", race))
			if race {
				return pkgWith(14, nil), true
			}
			return pkgWith(5, map[string]float64{"TestSlow": 1.7}), true
		}}
	s.judge(&testRun{pkgs: map[string]*pkgResult{"c/cli": pkgWith(5, map[string]float64{"TestSlow": 1.8})}}, false)
	if len(r.failures) != 1 {
		t.Fatalf("failures %q, want the slow test", r.failures)
	}
	s.judge(&testRun{pkgs: map[string]*pkgResult{"c/cli": pkgWith(48, nil)}}, true)
	if strings.Join(alone, ",") != "c/cli false,c/cli true" || len(r.failures) != 1 {
		t.Errorf("run alone %q, failures %q: the race run should have been judged on its own second run", alone, r.failures)
	}
	// A failed test ends the second runs.
	r.fail("a test failed")
	s.judge(&testRun{pkgs: map[string]*pkgResult{"c/cli": pkgWith(48, nil)}}, true)
	if len(alone) != 2 || len(r.failures) != 3 {
		t.Errorf("run alone %q, failures %q after a failed test", alone, r.failures)
	}
}

func TestLoadThresholdIsSeventyPercentOfTheCPUs(t *testing.T) {
	if got := (&timeJudge{cpus: 10}).threshold(); got != 7 {
		t.Errorf("threshold %v, want 7", got)
	}
}

func TestParseLoadAverage(t *testing.T) {
	for in, want := range map[string]float64{"{ 8.50 9.10 10.20 }\n": 8.5, "{ 17.0 3 4 }": 17} {
		if got, err := parseSysctlLoad(in); err != nil || got != want {
			t.Errorf("parseSysctlLoad(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if got, err := parseProcLoad("12.25 9.00 8.50 3/812 4567\n"); err != nil || got != 12.25 {
		t.Errorf("parseProcLoad = %v, %v", got, err)
	}
	for _, bad := range []string{"", "{ }", "x y z"} {
		if _, err := parseSysctlLoad(bad); err == nil {
			t.Errorf("parseSysctlLoad(%q) gave no error", bad)
		}
		if _, err := parseProcLoad(bad); err == nil {
			t.Errorf("parseProcLoad(%q) gave no error", bad)
		}
	}
}

func TestReadLoadByPlatform(t *testing.T) {
	sysctl := func() (string, error) { return "{ 3.5 1 1 }", nil }
	proc := func() (string, error) { return "4.5 1 1 1/1 1", nil }
	for goos, want := range map[string]float64{"darwin": 3.5, "linux": 4.5} {
		if got, err := readLoad(goos, sysctl, proc); err != nil || got != want {
			t.Errorf("%s: %v, %v; want %v", goos, got, err, want)
		}
	}
	if _, err := readLoad("windows", sysctl, proc); err == nil {
		t.Error("an unknown platform gave a load")
	}
	if _, err := readLoad("linux", sysctl, func() (string, error) { return "", fmt.Errorf("no /proc") }); err == nil {
		t.Error("an unreadable file gave a load")
	}
}

func TestStrictTimeFromTheEnvironment(t *testing.T) {
	for in, want := range map[string]bool{"": false, "0": false, "1": true, "yes": true} {
		if got := strictTimeFromEnv(in); got != want {
			t.Errorf("strictTimeFromEnv(%q) = %v, want %v", in, got, want)
		}
	}
}
