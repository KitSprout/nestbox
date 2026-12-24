package handover

import (
	"testing"
	"time"

	"nestbox/internal/extension"
)

var start = time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)

func ids(items []Item) string {
	s := ""
	for _, it := range items {
		s += it.ID + " "
	}
	return s
}

func TestTheOldestItemOfEachExtensionIsHandedOverAndThoseBehindItWait(t *testing.T) {
	items := []Item{{"a1", "a"}, {"b1", "b"}, {"a2", "a"}, {"c1", "c"}, {"b2", "b"}}
	soon, later := start.Add(time.Minute), start.Add(time.Hour)
	progress := map[string]Progress{"b1": {Next: later}, "c1": {Next: soon}}
	got, look := plan(items, progress, nil, start)
	if ids(got) != "a1 " || !look.Equal(soon) {
		t.Fatalf("start %s, look %s", ids(got), look)
	}
	// One being handed over holds up its own extension only.
	got, look = plan(items, progress, map[string]string{"a": "a1"}, later)
	if ids(got) != "b1 c1 " || !look.IsZero() {
		t.Fatalf("start %s, look %s", ids(got), look)
	}
	for id, want := range map[string]string{"a1": extension.NextQueued, "a2": extension.NextQueued, "b1": extension.NextRetry,
		"b2": extension.NextQueued, "c1": extension.NextRetry} {
		if n := steps(items, progress, map[string]string{"a": "a1"}, start)[id]; n.What != want || (n.At != nil) != (want == extension.NextRetry) {
			t.Errorf("%s: %+v, want %s", id, n, want)
		}
	}
}

func TestAtMostAFewItemsAreHandedOverAtOnce(t *testing.T) {
	var items []Item
	for _, x := range []string{"a", "b", "c", "d", "e", "f"} {
		items = append(items, Item{ID: x + "1", Extension: x})
	}
	if got, _ := plan(items, nil, nil, start); len(got) != Parallel {
		t.Fatalf("%d at once", len(got))
	}
	if got, _ := plan(items, nil, map[string]string{"a": "a1", "b": "b1", "c": "c1"}, start); ids(got) != "d1 " {
		t.Fatalf("beside three: %s", ids(got))
	}
}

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
