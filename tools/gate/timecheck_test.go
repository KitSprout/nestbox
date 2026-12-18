package main

import (
	"strings"
	"testing"
)

func TestRealTimeCallsAreFound(t *testing.T) {
	src := `package x

import (
	"context"
	tm "time"
)

var now = tm.Now // a function value counts too

func f(ctx context.Context) {
	tm.Sleep(tm.Second)
	_ = tm.Since(tm.Time{})
	_, cancel := context.WithTimeout(ctx, tm.Second)
	cancel()
	var d tm.Duration = 3
	_ = d
	_ = tm.Unix(0, 0) // not a real-time call
}
`
	got, err := realTimeCalls("x.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(got, "\n")
	for _, want := range []string{"x.go:8:11: time.Now", "x.go:11:2: time.Sleep", "x.go:12:6: time.Since", "x.go:13:15: context.WithTimeout"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
	if len(got) != 4 {
		t.Errorf("got %d findings, want 4:\n%s", len(got), joined)
	}
}

func TestDotImportOfTimeIsRefused(t *testing.T) {
	got, err := realTimeCalls("y.go", []byte("package y\n\nimport . \"time\"\n\nvar _ = Second\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !strings.Contains(got[0], "dot import") {
		t.Errorf("got %q, want one dot-import finding", got)
	}
}

func TestFileWithoutTimeImportsIsClean(t *testing.T) {
	got, err := realTimeCalls("z.go", []byte("package z\n\ntype time struct{}\n\nfunc (time) Now() {}\n\nvar t time\n\nfunc f() { t.Now() }\n"))
	if err != nil || len(got) != 0 {
		t.Errorf("got %q, %v; want nothing", got, err)
	}
}

// The step on a planted module: calls in production and test files are found;
// the clock package itself and testdata are not read.
func TestTimeStepFindsPlantedViolations(t *testing.T) {
	call := "package %s\n\nimport \"time\"\n\nvar _ = time.Now()\n"
	e := fixture(t, map[string]string{
		"go/go.mod":                         fixtureGoMod,
		"go/internal/clock/clock.go":        strings.Replace(call, "%s", "clock", 1),
		"go/internal/clocktest/fake.go":     strings.Replace(call, "%s", "clocktest", 1),
		"go/internal/folders/f_test.go":     strings.Replace(call, "%s", "folders", 1),
		"go/internal/folders/testdata/x.go": strings.Replace(call, "%s", "x", 1),
	})
	var r report
	stepTime(e, &r)
	wantFailure(t, &r, "clocktest/fake.go", "time.Now")
	wantFailure(t, &r, "folders/f_test.go", "time.Now")
	if len(r.failures) != 2 {
		t.Errorf("got %d failures, want 2: %q", len(r.failures), r.failures)
	}
}
