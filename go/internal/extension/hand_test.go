package extension

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/manifest/envelope"
)

func TestAProgramThatTakesTooLongFailed(t *testing.T) {
	if got := outcome(Result{TimedOut: true, Code: 1}, nil, time.Minute); got.End != Fault || got.Reason != "it did not end within 1m0s" {
		t.Errorf("out of time: %+v", got)
	}
}

func TestAProgramsReasonIsKeptWholeUpTo300CharactersAndItsCutMarkIsWithinThem(t *testing.T) {
	whole := strings.Repeat("é", 300)
	if got := outcome(Result{Code: 1, Stderr: whole + "\nmore"}, nil, time.Minute).Reason; got != whole {
		t.Errorf("300 characters: %d left, %q", len([]rune(got)), got)
	}
	want := strings.Repeat("é", 297) + "..."
	if got := outcome(Result{Code: ExitLater, Stderr: whole + "é"}, nil, time.Minute).Reason; got != want {
		t.Errorf("301 characters: %d left, %q", len([]rune(got)), got)
	}
}

// The exit codes mean what the contract with extensions says of them.
func TestTheExitCodesOfAProgramAreThoseOfTheContract(t *testing.T) {
	for code := range 256 {
		want := map[string]End{envelope.OutcomeDone: Done, envelope.OutcomeLater: Later, envelope.OutcomeFailed: Fault}[envelope.OutcomeOf(code)]
		if got := outcome(Result{Code: code}, nil, time.Minute); got.End != want {
			t.Errorf("exit code %d ends as %v, and the contract says %s", code, got.End, envelope.OutcomeOf(code))
		}
	}
}
