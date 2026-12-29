package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// plenty is a host with enough of everything.
func plenty() hostFree { return hostFree{disk: 100 << 30, memory: 8 << 30} }

func clockPackage(body string) map[string]string {
	return map[string]string{
		"go/go.mod":                   fixtureGoMod,
		"go/internal/clock/c.go":      "package clock\n",
		"go/internal/clock/c_test.go": "package clock\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nvar _ = time.Now\n\n" + body,
	}
}

func TestWithoutRaceTheLastLineSaysWhatWasLeftOut(t *testing.T) {
	t.Parallel()
	e := fixture(t, clockPackage("func TestFine(t *testing.T) {}\n"))
	e.noRace, e.free = true, plenty
	code := runSteps(e, []step{{"tests", func(e *env, r *report) { stepTests(e, r, nil) }}})
	out := e.out.(*bytes.Buffer).String()
	if code != exitPassed || strings.Contains(out, "with race: ") {
		t.Errorf("exit code %d; the tests with race ran:\n%s", code, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "gate: all steps passed; left out: the tests with race (") {
		t.Errorf("last line %q", last)
	}
	if got := strings.Join(linuxCommand("/repo", "", "--no-race"), " "); !strings.HasSuffix(got, "go run . all --no-budgets --no-race") {
		t.Errorf("the container's run: %q", got)
	}
}

func TestAPackageThatHangsIsEndedAtTheLimitAndNamed(t *testing.T) {
	t.Parallel()
	e := fixture(t, clockPackage("func TestHangs(t *testing.T) { select {} }\n"))
	e.limit, e.free = 1, plenty
	e.noRace = true
	var r report
	stepTests(e, &r, nil)
	wantFailure(t, &r, "nestbox/internal/clock went down without race", "test timed out after 1s", "TestHangs")
	if r.times != 0 {
		t.Errorf("%d failures count as time alone: a hang is none", r.times)
	}
}

// A slow case beside quick ones: go test reports next to nothing for the test
// they belong to.
func TestATestsTimeTakesInItsCasesSideBySide(t *testing.T) {
	t.Parallel()
	const slow = testBudget + 0.3 // seconds
	e := fixture(t, clockPackage(fmt.Sprintf(`func TestCases(t *testing.T) {
	t.Cleanup(func() { time.Sleep(300 * time.Millisecond) })
	for name, takes := range map[string]time.Duration{"quick": 0, "a/slow one": %d * time.Millisecond, "quick too": 0} {
		t.Run(name, func(t *testing.T) { t.Parallel(); time.Sleep(takes) })
	}
}
`, int(slow*1000))))
	e.noRace, e.strict, e.free = true, true, plenty
	var r report
	stepTests(e, &r, nil)
	wantFailure(t, &r, "nestbox/internal/clock TestCases took ", "a single test may take")
	run, _ := goTest(e, &report{}, []string{"./..."}, false)
	if p := run.pkgs["nestbox/internal/clock"]; p.tests["TestCases"].elapsed < slow+0.25 || p.tests["TestCases"].elapsed > p.elapsed+0.1 {
		t.Errorf("the test took %.2fs of the package's %.2fs, want %.1fs: its slow case and its clean-up, once", p.tests["TestCases"].elapsed, p.elapsed, slow+0.3)
	}
	if r.times != len(r.failures) {
		t.Errorf("%d of the failures %q are time", r.times, r.failures)
	}
}

func TestATimeOfCasesIsAddedOnce(t *testing.T) {
	const at = `{"Time":"2026-12-12T10:00:0`
	run := parseTestEvents(strings.NewReader(jsonLines(
		at+`0Z","Action":"run","Package":"p","Test":"TestA"}`,
		// One case after the other: within the test's own time.
		at+`0Z","Action":"run","Package":"p","Test":"TestA/first"}`,
		at+`1Z","Action":"pass","Package":"p","Test":"TestA/first","Elapsed":1}`,
		at+`1Z","Action":"pass","Package":"p","Test":"TestA","Elapsed":1}`,
		// Two beside each other, one with a "/" in its name, the other with cases
		// of its own. Their results come after the clean-up of a second.
		at+`1Z","Action":"run","Package":"p","Test":"TestB"}`,
		at+`1Z","Action":"run","Package":"p","Test":"TestB/one/a"}`,
		at+`1Z","Action":"pause","Package":"p","Test":"TestB/one/a"}`,
		at+`1Z","Action":"run","Package":"p","Test":"TestB/two"}`,
		at+`1Z","Action":"pause","Package":"p","Test":"TestB/two"}`,
		at+`2Z","Action":"cont","Package":"p","Test":"TestB/one/a"}`,
		at+`3Z","Action":"cont","Package":"p","Test":"TestB/two"}`,
		at+`3Z","Action":"run","Package":"p","Test":"TestB/two/inner"}`,
		at+`3Z","Action":"pause","Package":"p","Test":"TestB/two/inner"}`,
		at+`4Z","Action":"cont","Package":"p","Test":"TestB/two/inner"}`,
		at+`7Z","Action":"pass","Package":"p","Test":"TestB/one/a","Elapsed":3}`,
		at+`7Z","Action":"pass","Package":"p","Test":"TestB/two/inner","Elapsed":2}`,
		at+`7Z","Action":"pass","Package":"p","Test":"TestB/two","Elapsed":1}`,
		at+`7Z","Action":"pass","Package":"p","Test":"TestB","Elapsed":1}`,
	)))
	for name, want := range map[string]float64{"TestA": 1, "TestB": 5} {
		if got := run.pkgs["p"].tests[name].elapsed; got != want {
			t.Errorf("%s took %v, want %v", name, got, want)
		}
	}
}

func TestAMarkThatIsNotNeededIsNamed(t *testing.T) {
	t.Parallel()
	e := fixture(t, clockPackage(fmt.Sprintf(`//gate:slow once waited for a disk
func TestQuickNow(t *testing.T) {}

//gate:slow waits for a process
func TestStillSlow(t *testing.T) { time.Sleep(%d * time.Millisecond) }

//gate:slow not on this system
func TestElsewhere(t *testing.T) { t.Skip() }
`, int(needsMark*testBudget*1000)+100)))
	e.noRace, e.free = true, plenty
	var r report
	stepTests(e, &r, nil)
	wantNoFailures(t, &r)
	got := strings.Join(r.warnings, "\n")
	if !strings.Contains(got, "1 tests are marked") || !strings.Contains(got, "nestbox/internal/clock TestQuickNow 0.0") {
		t.Errorf("warnings %q, want the needless mark", got)
	}
}

func TestTheExitCodeSaysWhatAFailureIs(t *testing.T) {
	broken := func(r *report) { r.fail("a test failed") }
	slow := func(r *report) { r.failTime("over the budget") }
	short := func(r *report) { r.failTest("a test failed"); r.short = "free disk" }
	fine := func(r *report) { r.short = "free disk" }
	for name, c := range map[string]struct {
		steps []func(*report)
		want  int
		last  string
	}{
		"a failure":                        {[]func(*report){broken}, exitFailed, "gate: FAILED: s ("},
		"time alone":                       {[]func(*report){slow}, exitTime, "gate: FAILED: s, for time budgets alone ("},
		"time and a failure":               {[]func(*report){func(r *report) { slow(r); broken(r) }}, exitFailed, "gate: FAILED: s ("},
		"time and a failed step":           {[]func(*report){broken, slow}, exitFailed, "gate: FAILED: s, s ("},
		"a host that was short":            {[]func(*report){short}, exitHost, "gate: FAILED: s, but the host was short of free disk: run it again with more free ("},
		"short, and time elsewhere":        {[]func(*report){short, slow}, exitHost, "but the host was short"},
		"short, and a failed step":         {[]func(*report){broken, short}, exitFailed, "gate: FAILED: s, s ("},
		"short, and a mark without reason": {[]func(*report){func(r *report) { short(r); broken(r) }}, exitFailed, "gate: FAILED: s ("},
		"short, and every test passed":     {[]func(*report){fine}, exitPassed, "gate: all steps passed ("},
	} {
		var out bytes.Buffer
		var steps []step
		for _, f := range c.steps {
			steps = append(steps, step{"s", func(_ *env, r *report) { f(r) }})
		}
		if code := runSteps(&env{out: &out}, steps); code != c.want || !strings.Contains(out.String(), c.last) {
			t.Errorf("%s: exit code %d, want %d with %q:\n%s", name, code, c.want, c.last, out.String())
		}
	}
}

func TestAHostShortWhileTheTestsRanIsTold(t *testing.T) {
	t.Parallel()
	e := fixture(t, clockPackage("func TestBroken(t *testing.T) { t.Fatal(\"no space left on device\") }\n"))
	e.noRace = true
	e.free = func() hostFree { return hostFree{disk: 1 << 29, memory: 8 << 30} }
	code := runSteps(e, []step{{"tests", func(e *env, r *report) { stepTests(e, r, nil) }}})
	out := e.out.(*bytes.Buffer).String()
	if code != exitHost || !strings.Contains(out, "TestBroken") || !strings.Contains(out, "short of free disk (0.5 GB at the least, 2 GB needed)") {
		t.Errorf("exit code %d:\n%s", code, out)
	}
}

// The least that was seen counts: a full disk is free again at the end.
func TestTheHostWatchKeepsTheLeastItSaw(t *testing.T) {
	seen := []hostFree{{9 << 30, 8 << 30}, {1 << 30, 8 << 30}, {9 << 30, 1 << 29}, enough, {9 << 30, 8 << 30}}
	w := &hostWatch{end: make(chan struct{}), least: enough, free: func() hostFree {
		now := seen[0]
		seen = seen[1:]
		return now
	}}
	for range 4 {
		w.look()
	}
	if got, want := w.stop(), "free disk (1.0 GB at the least, 2 GB needed) and free memory (0.5 GB at the least, 1 GB needed)"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	unread := &hostWatch{end: make(chan struct{}), least: enough, free: func() hostFree { return enough }}
	if got := unread.stop(); got != "" {
		t.Errorf("a host that cannot be read is short of %q", got)
	}
}

func TestFreeMemoryBySystem(t *testing.T) {
	sysctl := func(out string) func(string, ...string) (string, error) {
		return func(string, ...string) (string, error) { return out, nil }
	}
	file := func(out string) func(string) (string, error) {
		return func(string) (string, error) { return out, nil }
	}
	if got, err := freeMemory("darwin", sysctl("50\n17179869184\n"), nil); err != nil || got>>30 != 7 && got>>30 != 8 {
		t.Errorf("darwin: %d, %v; want half of 16 GB", got, err)
	}
	if got, err := freeMemory("linux", nil, file("MemTotal: 16000000 kB\nMemAvailable:    2097152 kB\n")); err != nil || got != 2<<30 {
		t.Errorf("linux: %d, %v; want 2 GB", got, err)
	}
	for _, bad := range []string{"", "50\n", "x y\n", "101 5\n"} {
		if _, err := freeMemory("darwin", sysctl(bad), nil); err == nil {
			t.Errorf("darwin: %q gave no error", bad)
		}
	}
	if _, err := freeMemory("linux", nil, file("MemTotal: 1 kB\n")); err == nil {
		t.Error("linux: a file without the line gave no error")
	}
	if _, err := freeMemory("windows", nil, nil); err == nil {
		t.Error("an unknown system gave no error")
	}
}

func TestThisHostCanBeRead(t *testing.T) {
	now := program(t).systemFree()()
	if now.disk == 0 || now.memory == 0 || now.disk == enough.disk || now.memory == enough.memory {
		t.Errorf("%+v", now)
	}
}
