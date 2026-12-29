package folders

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// What else a change affects stands in a row each, below its sentence.
func TestWhatAChangeAffectsStandsInRows(t *testing.T) {
	if got := alsoLines([]string{"1 session ends (studio/docs/1)", "2 messages wait."}); !slices.Equal(got, []string{"Also: 1 session ends (studio/docs/1)", "Also: 2 messages wait"}) {
		t.Errorf("%q", got)
	}
}

// A time that cannot be read is answered with the forms every printed time
// and the --expires option use: no ISO time with T.
func TestATimeThatCannotBeReadIsAnsweredWithThePrintedForm(t *testing.T) {
	_, err := parseWhen("soon", time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC))
	if err == nil || strings.Contains(err.Error(), "T09") || !strings.Contains(err.Error(), "2026-12-20 09:00") {
		t.Errorf("the answer: %v", err)
	}
}
