package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// strictTimeEnv is the environment variable that, like the --strict-time
// flag, turns the allowance for a loaded machine off.
const strictTimeEnv = "NESTBOX_GATE_STRICT_TIME"

// loadFactor times the number of CPUs is the 1-minute load average at or
// above which the machine counts as loaded.
const loadFactor = 0.7

// timeJudge decides what happens to the time problems of a test run. The
// budgets stay as they are, but when the only problems are times, each
// over-budget package is run once more by itself and judged on that run; if it
// is still over, a loaded machine (see threshold) excuses it with a warning
// that is counted, and any other machine fails it. The rerun and the load
// reading are fields so tests can replace them.
type timeJudge struct {
	strict bool                                 // every time problem fails, at once
	cpus   int                                  // the machine's CPUs
	load   func() (float64, error)              // the 1-minute load average
	rerun  func(path string) (*pkgResult, bool) // the package run alone; false when it gave no result
}

// threshold is the load at or above which the machine counts as loaded.
func (j *timeJudge) threshold() float64 { return float64(j.cpus) * loadFactor }

// judge reports every time problem of run through budget (a failure) or warn
// (not judged: the machine was loaded), and returns how many it did not
// judge. A package that was run again has its second result put in run.
func (j *timeJudge) judge(run *testRun, classes map[string]string, slow map[string]map[string]string, race bool, budget, warn func(string)) int {
	found := budgetFindings(run, classes, slow, race)
	if len(found) == 0 {
		return 0
	}
	ran := map[string]bool{} // the packages with a second run to judge
	if !j.strict && j.rerun != nil {
		for _, f := range found {
			if f.pkg == "" || ran[f.pkg] {
				continue
			}
			if res, ok := j.rerun(f.pkg); ok && !res.failed {
				run.pkgs[f.pkg] = res
				ran[f.pkg] = true
			}
		}
		found = budgetFindings(run, classes, slow, race)
	}
	notJudged := 0
	for _, f := range found {
		if !j.strict && j.load != nil && (f.pkg == "" || ran[f.pkg]) {
			if load, err := j.load(); err == nil && load >= j.threshold() {
				warn(fmt.Sprintf("time not judged: the machine was loaded (load %.1f on %d CPUs); %s took %.1fs%s against a budget of %gs",
					load, j.cpus, f.subject, f.took, f.how, f.budget))
				notJudged++
				continue
			}
		}
		budget(f.msg)
	}
	return notJudged
}

// readLoad is the machine's 1-minute load average on goos, from sysctl (the
// text of `sysctl -n vm.loadavg`, macOS) or the text of /proc/loadavg
// (Linux); any other platform, or an unreadable source, is an error.
func readLoad(goos string, sysctl, proc func() (string, error)) (float64, error) {
	switch goos {
	case "darwin":
		s, err := sysctl()
		if err != nil {
			return 0, err
		}
		return parseSysctlLoad(s)
	case "linux":
		s, err := proc()
		if err != nil {
			return 0, err
		}
		return parseProcLoad(s)
	}
	return 0, fmt.Errorf("no load reading on %s", goos)
}

// parseSysctlLoad reads "{ 1.5 2.0 3.0 }", the output of sysctl vm.loadavg.
func parseSysctlLoad(s string) (float64, error) {
	f := strings.Fields(strings.Trim(strings.TrimSpace(s), "{}"))
	if len(f) == 0 {
		return 0, fmt.Errorf("no load average in %q", s)
	}
	return strconv.ParseFloat(f[0], 64)
}

// parseProcLoad reads the first number of /proc/loadavg.
func parseProcLoad(s string) (float64, error) {
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0, fmt.Errorf("no load average in %q", s)
	}
	return strconv.ParseFloat(f[0], 64)
}

// systemLoad reads the load of the machine the gate runs on.
func systemLoad() (float64, error) {
	return readLoad(runtime.GOOS,
		func() (string, error) {
			out, err := exec.Command("sysctl", "-n", "vm.loadavg").Output()
			return string(out), err
		},
		func() (string, error) {
			b, err := os.ReadFile("/proc/loadavg")
			return string(b), err
		})
}

// strictTimeFromEnv says whether the value of strictTimeEnv turns the
// allowance off: anything but empty or 0.
func strictTimeFromEnv(v string) bool { return v != "" && v != "0" }

// timeJudge is the judge of this run: second runs only when allowed (no
// failure but times so far), strict when asked for, reading the machine's load.
func (e *env) timeJudge(allowRerun bool, rerun func(string) (*pkgResult, bool)) *timeJudge {
	j := &timeJudge{strict: e.strict, cpus: runtime.NumCPU(), load: systemLoad}
	if allowRerun {
		j.rerun = rerun
	}
	return j
}
