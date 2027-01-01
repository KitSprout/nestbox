package sessions

import (
	"nestbox/internal/sessions/activity"
	"testing"
	"time"

	"nestbox/internal/core/question"
	"nestbox/internal/coretest"
)

func TestTheNewestPromptOfASessionAnEarlierVersionRecordedStillCounts(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	old := activity.Track{Activity: activity.Idle, PromptAt: at}
	if got := old.Prompted(); !got.Equal(at) {
		t.Fatalf("as recorded: %v", got)
	}
	for i := 1; i < 3; i++ { // nestbox's line, twice
		now := at.Add(time.Duration(i) * time.Hour)
		old = activity.Apply(old, activity.HookSignal{Event: "UserPromptSubmit", At: now, Prompt: question.Line(1, "k")}, now)
		if got := old.Prompted(); !got.Equal(at) {
			t.Fatalf("after nestbox's line: %v", got)
		}
	}
}

func TestNestboxsDeliveryLineIsNoPromptOfTheUsers(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	for _, line := range []string{question.DeliveryLine(2, "k"), coretest.Woken(question.DeliveryLine(2, "k"))} {
		s := activity.Apply(activity.Track{Activity: activity.Idle}, activity.HookSignal{Event: "UserPromptSubmit", At: at, Prompt: "hello"}, at)
		later := at.Add(time.Hour)
		s = activity.Apply(s, activity.HookSignal{Event: "UserPromptSubmit", At: later, Prompt: line}, later)
		if got := s.Prompted(); !got.Equal(at) {
			t.Fatalf("after the delivery line: %v", got)
		}
		if s.Box != "" {
			t.Fatalf("the delivery line set the box: %q", s.Box)
		}
	}
}
