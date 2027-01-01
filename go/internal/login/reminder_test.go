package login

import (
	"testing"
	"time"
)

func TestTheReminderStageIsTheFewestDaysWhoseMomentHasPassed(t *testing.T) {
	end := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	days := []int{1, 7, 3}
	cases := []struct {
		now   time.Time
		stage int
		next  time.Time
	}{
		{end.Add(-8 * day), -1, end.Add(-7 * day)},
		{end.Add(-7 * day), 7, end.Add(-3 * day)},
		{end.Add(-2 * day), 3, end.Add(-day)},
		{end.Add(-time.Hour), 1, time.Time{}},
		{end.Add(time.Hour), 1, time.Time{}},
	}
	for _, c := range cases {
		stage, next := dueReminder(&end, c.now, days)
		if stage != c.stage || !next.Equal(c.next) {
			t.Errorf("at %s: stage %d next %s, want %d %s", c.now, stage, next, c.stage, c.next)
		}
	}
	if stage, next := dueReminder(nil, end, days); stage != -1 || !next.IsZero() {
		t.Errorf("an unknown end gives stage %d next %s", stage, next)
	}
	if stage, _ := dueReminder(&end, end, nil); stage != -1 {
		t.Errorf("no remind days give stage %d", stage)
	}
}

func TestACodeOfTheWrongFormIsRefusedWithoutQuotingIt(t *testing.T) {
	for _, code := range []string{"", "a b", "a\nb", string(make([]byte, maxCodeLen+1))} {
		if p := codeProblem(code); p == "" || (code != "" && len(code) < 10 && containsText(p, code)) {
			t.Errorf("code %q: problem %q", code, p)
		}
	}
	if p := codeProblem("abc-DEF_123#x"); p != "" {
		t.Errorf("a good code refused: %s", p)
	}
}

func containsText(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
