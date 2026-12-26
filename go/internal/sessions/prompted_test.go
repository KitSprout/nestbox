package sessions

import (
	"testing"
	"time"

	"nestbox/internal/core/question"
)

func TestTheNewestPromptOfASessionAnEarlierVersionRecordedStillCounts(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	old := track{Activity: Idle, PromptAt: at}
	if got := old.prompted(); !got.Equal(at) {
		t.Fatalf("as recorded: %v", got)
	}
	for i := 1; i < 3; i++ { // nestbox's line, twice
		now := at.Add(time.Duration(i) * time.Hour)
		old = apply(old, hookSignal{Event: "UserPromptSubmit", At: now, Prompt: question.Line(1, "k")}, now)
		if got := old.prompted(); !got.Equal(at) {
			t.Fatalf("after nestbox's line: %v", got)
		}
	}
}

func TestNestboxsDeliveryLineIsNoPromptOfTheUsers(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	s := apply(track{Activity: Idle}, hookSignal{Event: "UserPromptSubmit", At: at, Prompt: "hello"}, at)
	later := at.Add(time.Hour)
	s = apply(s, hookSignal{Event: "UserPromptSubmit", At: later, Prompt: question.DeliveryLine(2, "k")}, later)
	if got := s.prompted(); !got.Equal(at) {
		t.Fatalf("after the delivery line: %v", got)
	}
	if s.Box != "" {
		t.Fatalf("the delivery line set the box: %q", s.Box)
	}
}
