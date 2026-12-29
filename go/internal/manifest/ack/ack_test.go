package ack

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/manifest/envelope"
)

var start = time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)

func TestWhatIsTakenLaterComesAgainAfterTheWaitsAsOftenAsItTakes(t *testing.T) {
	for name, go1 := range map[string]func(Tries, Said) (Tries, bool){
		"an item":  func(t Tries, s Said) (Tries, bool) { return t.Item(s, start) },
		"a report": func(t Tries, s Said) (Tries, bool) { return t.Report(s, start), false },
	} {
		var tries Tries
		for i, want := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, time.Hour, time.Hour} {
			var over bool
			tries, over = go1(tries, Said{envelope.OutcomeLater, "offline"})
			if over || tries.Next.Sub(start) != want || tries.Count != i+1 || tries.Reason != "offline" {
				t.Errorf("%s, try %d: %+v, over %v, want it again after %s", name, i+1, tries, over, want)
			}
		}
	}
}

func TestAnItemThatFailsIsTriedOnceMoreAndAReportUntilItIsTaken(t *testing.T) {
	failed := Said{envelope.OutcomeFailed, "no such page"}
	var tries Tries
	for range 4 { // the waits of later do not count for it
		tries, _ = tries.Item(Said{Outcome: envelope.OutcomeLater}, start)
	}
	tries, over := tries.Item(failed, start)
	if over || tries.Next.Sub(start) != time.Minute {
		t.Errorf("the first time: %+v, over %v", tries, over)
	}
	if tries, over = tries.Item(failed, start); !over || tries.Reason != "no such page" {
		t.Errorf("the second time: %+v, over %v", tries, over)
	}
	tries = Tries{}
	for i, want := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute} {
		if tries = tries.Report(failed, start); tries.Next.Sub(start) != want {
			t.Errorf("a report that failed %d times comes again after %s, want %s", i+1, tries.Next.Sub(start), want)
		}
	}
}

func TestAReasonIsOneLineOf300CharactersAtMostItsMarkAmongThem(t *testing.T) {
	long := strings.Repeat("é", 300)
	for text, want := range map[string]string{
		" no route\nmore": "no route", "": "", long: long, long + "é": strings.Repeat("é", 297) + "..."} {
		if got := Reason(text); got != want {
			t.Errorf("%q becomes %q, want %q", text, got, want)
		}
	}
}
