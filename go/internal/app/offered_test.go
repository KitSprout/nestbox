package app

import (
	"slices"
	"testing"

	"nestbox/internal/decl"
)

func TestASessionOpenedByHandIsNotOfferedWhatNeedsAServicesSession(t *testing.T) {
	names := func(p decl.Place) (out []string) {
		for _, l := range decl.ToolsAt(programDecls(), p) {
			out = append(out, l.Name)
		}
		return out
	}
	service, hand := names(decl.Place{Listed: true, Entry: true}), names(decl.Place{Listed: true, Entry: true, Hand: true})
	var less []string
	for _, n := range service {
		if !slices.Contains(hand, n) {
			less = append(less, n)
		}
	}
	slices.Sort(less)
	if want := []string{"changes_confirm", "changes_propose", "changes_reject", "inbox_claim", "inbox_subscribe", "inbox_unsubscribe"}; !slices.Equal(less, want) {
		t.Errorf("not offered by hand: %v, want %v", less, want)
	}
}
