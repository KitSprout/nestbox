package socket

import "testing"

func TestTheIDsOfHookSignalsAreRememberedUpToABound(t *testing.T) {
	seen := NewSignalIDs(3)
	for _, id := range []string{"a", "b", "c"} {
		if !seen.Take(id) {
			t.Fatalf("%s refused the first time", id)
		}
	}
	if seen.Take("a") {
		t.Fatal("a taken twice")
	}
	if !seen.Take("d") { // a, the oldest, is forgotten
		t.Fatal("d refused")
	}
	if !seen.Take("a") {
		t.Fatal("a still remembered beyond the bound")
	}
	if seen.Take("d") || seen.Take("c") {
		t.Fatal("a recent id taken twice")
	}
	if !seen.Take("") || !seen.Take("") {
		t.Fatal("an empty id is refused")
	}
}
