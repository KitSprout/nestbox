package folders

import (
	"strings"
	"testing"
	"time"
)

// What else a change affects joins its question's sentence, which then is a
// statement the question follows; with nothing affected it stays the
// question.
func TestWhatAChangeAffectsJoinsItsSentence(t *testing.T) {
	if got := withAffected("Disable docs now, even in the middle of a turn?", []string{"1 session ends (studio/docs/1)"}); got !=
		"Disable docs now, even in the middle of a turn; 1 session ends (studio/docs/1)." {
		t.Errorf("with one affected: %q", got)
	}
	if got := withAffected("Disable docs (its service stops when it is idle)?", nil); got != "Disable docs (its service stops when it is idle)?" {
		t.Errorf("with none: %q", got)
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
