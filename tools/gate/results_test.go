package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const someEvents = `
{"Action":"run","Package":"m/a","Test":"TestOne","Time":"2026-12-22T10:00:00Z"}
{"Action":"pass","Package":"m/a","Test":"TestOne/sub","Elapsed":0.1}
{"Action":"pass","Package":"m/a","Test":"TestOne","Elapsed":0.1}
{"Action":"skip","Package":"m/a","Test":"TestTwo","Elapsed":0}
{"Action":"pass","Package":"m/a","Elapsed":1.2,"Time":"2026-12-22T10:00:01.5Z"}
{"Action":"run","Package":"m/b","Test":"TestThree","Time":"2026-12-22T10:00:00Z"}
{"Action":"fail","Package":"m/b","Test":"TestThree","Elapsed":0.3}
{"Action":"fail","Package":"m/b","Elapsed":0.4,"Time":"2026-12-22T10:00:00.4Z"}
`

func TestARunsResultCountsItsTestsAndNamesEachPackagesBudget(t *testing.T) {
	run := parseTestEvents(strings.NewReader(someEvents))
	classes := map[string]string{"m/a": "component"}
	got := resultOf("plain", run, classes)
	want := runResult{Kind: "plain", Passed: 1, Failed: 1, Skipped: 1, Seconds: 1.6, Budget: totalBudget,
		Packages: []packageTime{{"m/a", 1.2, componentBudget}, {"m/b", 0.4, unitBudget}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if got := resultOf("race", run, classes); got.Budget != 0 || got.Packages[0].Budget != componentRaceBudget || got.Packages[1].Budget != unitRaceBudget {
		t.Errorf("with race: %+v", got)
	}
	if plain, race := packageBudget("program", false), packageBudget("program", true); plain != componentBudget || race != programRaceBudget {
		t.Errorf("the whole program: %g and %g", plain, race)
	}
	if got := resultOf("integration", run, classes); got.Budget != integrationBudget || got.Packages != nil {
		t.Errorf("the integration layer: %+v", got)
	}
}

func TestTheResultsOfAWholeRunAreKeptInOneFile(t *testing.T) {
	root := t.TempDir()
	e := &env{root: root, budgets: true}
	if err := e.keepResults(testResults{Schema: 1, Commit: "abc", Runs: []runResult{{Kind: "plain", Passed: 3}}}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "build", "gate", "tests.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got testResults
	if err := json.Unmarshal(b, &got); err != nil || got.Commit != "abc" || len(got.Runs) != 1 || got.Runs[0].Passed != 3 {
		t.Errorf("%v: %s", err, b)
	}
	if left, _ := filepath.Glob(filepath.Join(root, "build", "gate", "*")); len(left) != 1 {
		t.Errorf("left beside it: %q", left)
	}
}

func TestAPackageThatFailsOutsideATestAndATestWithoutAnEndCountAsFailed(t *testing.T) {
	run := parseTestEvents(strings.NewReader(`
{"Action":"output","Package":"m/a","Output":"a.go:1: undefined: x\n"}
{"Action":"fail","Package":"m/a","Elapsed":0}
{"Action":"run","Package":"m/b","Test":"TestOne"}
{"Action":"pass","Package":"m/b","Test":"TestOne","Elapsed":0.1}
{"Action":"run","Package":"m/b","Test":"TestTwo"}
{"Action":"output","Package":"m/b","Test":"TestTwo","Output":"panic: gone\n"}
{"Action":"fail","Package":"m/b","Elapsed":0.2}
`))
	if got := resultOf("plain", run, nil); got.Passed != 1 || got.Failed != 2 || got.Skipped != 0 {
		t.Errorf("%+v", got)
	}
}
