package programs

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/manifest/envelope"
)

func TestAProgramThatTakesTooLongFailed(t *testing.T) {
	if got := outcome(extrun.Result{TimedOut: true, Code: 1}, nil, time.Minute, 2); got.End != extform.Fault || got.Reason != "it did not end within 1m0s" {
		t.Errorf("out of time: %+v", got)
	}
}

func TestAProgramsReasonIsKeptWholeUpTo300CharactersAndItsCutMarkIsWithinThem(t *testing.T) {
	whole := strings.Repeat("é", 300)
	if got := outcome(extrun.Result{Code: 1, Stderr: whole + "\nmore"}, nil, time.Minute, 2).Reason; got != whole {
		t.Errorf("300 characters: %d left, %q", len([]rune(got)), got)
	}
	want := strings.Repeat("é", 297) + "..."
	const odd = "10%\r90%\rno network"
	if a, b := outcome(extrun.Result{Code: 1, Stderr: odd}, nil, time.Minute, 1).Reason, outcome(extrun.Result{Code: 1, Stderr: odd}, nil, time.Minute, 2).Reason; a != odd || b != "10%" {
		t.Errorf("a text with controls: %q for interface 1, %q for 2", a, b)
	}
	if got := outcome(extrun.Result{Code: extrun.ExitLater, Stderr: whole + "é"}, nil, time.Minute, 2).Reason; got != want {
		t.Errorf("301 characters: %d left, %q", len([]rune(got)), got)
	}
}

// The exit codes mean what the contract with extensions says of them.
func TestTheExitCodesOfAProgramAreThoseOfTheContract(t *testing.T) {
	for code := range 256 {
		want := map[string]extform.End{envelope.OutcomeDone: extform.Done, envelope.OutcomeLater: extform.Later, envelope.OutcomeFailed: extform.Fault}[envelope.OutcomeOf(code)]
		if got := outcome(extrun.Result{Code: code}, nil, time.Minute, 2); got.End != want {
			t.Errorf("exit code %d ends as %v, and the contract says %s", code, got.End, envelope.OutcomeOf(code))
		}
	}
}
