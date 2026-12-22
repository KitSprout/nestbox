package main

import (
	"bytes"
	"strings"
	"testing"
)

// series is n runs around ms, spread a little to both sides.
func series(ms float64, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = ms + float64(i%5-2)*0.01
	}
	return out
}

func TestACaseIsSlowerOnlyPastTenPercentOneMillisecondAndTheNoise(t *testing.T) {
	for _, c := range []struct {
		name           string
		old, new, same float64
		want           verdict
	}{
		{"past all three", 10, 12, 12.1, slower},
		{"the same", 10, 10, 10, noChange},
		{"past 1 ms but under 10%", 20, 21.5, 21.5, noChange},
		{"past 10% but under 1 ms", 4, 4.8, 4.8, noChange},
		{"past both, but the same version differs as much", 10, 12, 14.5, noChange},
		{"the same version differs as much the other way", 10, 12, 9.5, noChange},
		{"faster past all three", 12, 10, 10.1, faster},
		{"faster by less than 1 ms", 4, 3.2, 3.2, noChange},
	} {
		r := judge("x", sides{Old: series(c.old, 50), New: series(c.new, 50), Same: series(c.same, 50)})
		if r.Verdict != c.want {
			t.Errorf("%s: %q, want %q (%+v)", c.name, r.Verdict, c.want, r)
		}
	}
}

func TestACaseTheOldVersionDoesNotHaveIsMeasuredAndNotJudged(t *testing.T) {
	r := judge("x", sides{New: series(5, 50), Same: series(5.1, 50)})
	if r.Old != nil || r.ChangeMS != nil || r.Verdict != newCase || r.New.Median != 5 {
		t.Fatalf("%+v", r)
	}
}

func TestPercentilesAreTheNearestRank(t *testing.T) {
	v := []float64{5, 1, 4, 2, 3}
	if p := percentile(v, 50); p != 3 {
		t.Errorf("p50 %v, want 3", p)
	}
	if p := percentile(v, 95); p != 5 {
		t.Errorf("p95 %v, want 5", p)
	}
	if v[0] != 5 {
		t.Error("the runs were reordered")
	}
}

func TestTheTableShowsEveryDifferenceAndNamesTheSlowerCases(t *testing.T) {
	res := result{Old: build{Ref: "v1.0.0", Bytes: 20 << 20}, New: build{Ref: "working tree", Bytes: 21 << 20}, Cases: []caseResult{
		judge("hook Stop", sides{Old: series(4, 50), New: series(4.1, 50), Same: series(4.1, 50)}),
		judge("logs", sides{Old: series(20, 50), New: series(25, 50), Same: series(25.2, 50)}),
		judge("notes list", sides{New: series(6, 50), Same: series(6, 50)}),
	}}
	var b bytes.Buffer
	res.print(&b)
	out := b.String()
	for _, want := range []string{"hook Stop", "+0.10", "+2.5%", "+5.00", "+25.0%", "slower", "not in v1.0.0",
		"1 of 3 slower than v1.0.0: logs", "20.0 MB", "21.0 MB"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	res.Cases = res.Cases[:1]
	b.Reset()
	res.print(&b)
	if !strings.Contains(b.String(), "Nothing is slower than v1.0.0") {
		t.Errorf("no closing line in\n%s", b.String())
	}
}
