package claudecli

import "testing"

func TestParseVersionAcceptsPlainNumbers(t *testing.T) {
	for _, s := range []string{"2.1.321", "0.0.0", "10.20.30"} {
		v, err := ParseVersion(s)
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		if v.String() != s {
			t.Errorf("%q gives back %q", s, v.String())
		}
	}
}

func TestParseVersionRefusesOtherShapes(t *testing.T) {
	for _, s := range []string{"", "2.1", "2.1.3.4", "v2.1.3", "2.01.3", "2.1.x", "2..3", "2.1.-3", "2.1.3 ", "../x", "1234567890.0.0"} {
		if _, err := ParseVersion(s); err == nil {
			t.Errorf("%q was accepted", s)
		}
	}
}

func TestVersionOrder(t *testing.T) {
	order := []string{"1.9.999", "2.0.0", "2.1.9", "2.1.10", "2.1.321", "3.0.0"}
	for i := range order {
		for j := range order {
			a, b := mustVersion(t, order[i]), mustVersion(t, order[j])
			if got, want := a.Less(b), i < j; got != want {
				t.Errorf("%s < %s = %v, want %v", a, b, got, want)
			}
		}
	}
}

func TestVersionFromOutputReadsTheFirstWord(t *testing.T) {
	v, err := versionFromOutput("2.1.327 (Claude Code)\n")
	if err != nil || v.String() != "2.1.327" {
		t.Fatalf("got %v, %v", v, err)
	}
	for _, out := range []string{"", "\n", "Claude Code 2.1.327"} {
		if _, err := versionFromOutput(out); err == nil {
			t.Errorf("%q was read as a version", out)
		}
	}
}

func mustVersion(t *testing.T, s string) Version {
	t.Helper()
	v, err := ParseVersion(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// The number stands here so that a change of the minimum, below which no
// service starts, is made on purpose.
func TestTheLowestVersionThatRunsServices(t *testing.T) {
	if got := MinVersion.String(); got != "2.1.339" {
		t.Fatalf("the minimum is %s", got)
	}
}
