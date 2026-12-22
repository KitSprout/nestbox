package textfmt

import (
	"testing"
	"time"
)

func TestAnErrorIsOneLowerCaseLineOfWhatHappenedAndWhatToDoWithNoFinalPeriod(t *testing.T) {
	for in, want := range map[string]string{
		`No folder named "lantsk"; run 'nestbox status' to list folders.`: `no folder named "lantsk"; run 'nestbox status' to list folders`,
		"The warden is not running. Start it with nestbox install.":       "the warden is not running; start it with nestbox install",
		"Claude Code is older than 2.1.321. Services were not started.":   "Claude Code is older than 2.1.321; services were not started",
		"JSON output and -q cannot be combined.":                          "JSON output and -q cannot be combined",
		"folder web is disabled; enable it to start its service":          "folder web is disabled; enable it to start its service",
		"Version 2.1.3 is refused.":                                       "version 2.1.3 is refused",
		"The value \"x\" is not one of a, b. Give one of them.":           "the value \"x\" is not one of a, b; give one of them",
	} {
		if got := DiagnosticText(in); got != want {
			t.Errorf("%q:\n got %q\nwant %q", in, got, want)
		}
	}
}

// A measured span reads as a person reads one: its largest unit up to days
// and the next one when that is not zero, whole units, the rest left out.
func TestAMeasuredSpanIsItsTwoLargestUnits(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                                "0s",
		41 * time.Second:                 "41s",
		61 * time.Second:                 "1m 1s",
		36571 * time.Second:              "10h 9m",
		time.Hour:                        "1h",
		26201 * time.Second:              "7h 16m",
		51*time.Hour + 5*time.Minute:     "2d 3h",
		48*time.Hour + 5*time.Minute:     "2d",
		1500 * time.Millisecond:          "1s",
		90*24*time.Hour + 30*time.Second: "90d",
	} {
		if got := Measured(d); got != want {
			t.Errorf("Measured(%s) = %q, want %q", d, got, want)
		}
	}
}

func TestATimeAnOperationTookIsInMilliseconds(t *testing.T) {
	for _, c := range []struct {
		ms   float64
		want string
	}{{0, "0.00ms"}, {0.412, "0.41ms"}, {9.5, "9.50ms"}, {10, "10ms"}, {1198.6, "1199ms"}} {
		if got := Millis(c.ms); got != c.want {
			t.Errorf("Millis(%v) = %q, want %q", c.ms, got, c.want)
		}
	}
}
