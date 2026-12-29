package handover

import (
	"testing"
	"time"

	"nestbox/internal/extension"
)

var start = time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)

func TestAnItemIsTriedAgainAfterLongerWaitsAndGivenUpAtItsSecondFault(t *testing.T) {
	var p Progress
	for i, want := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, time.Hour} {
		var gone bool
		if p, gone = after(p, extension.Outcome{End: extension.Later, Reason: "offline"}, start); gone || p.Next.Sub(start) != want {
			t.Fatalf("try %d: %s, given up %v", i+1, p.Next.Sub(start), gone)
		}
	}
	p, gone := after(p, extension.Outcome{End: extension.Fault, Reason: "broken"}, start)
	if gone || p.Next.Sub(start) != time.Minute {
		t.Fatalf("the first fault: %+v %v", p, gone)
	}
	if p, gone = after(p, extension.Outcome{End: extension.Fault, Reason: "broken"}, start); !gone || p.Tries != 7 || p.Result != "broken" {
		t.Fatalf("the second fault: %+v %v", p, gone)
	}
}
