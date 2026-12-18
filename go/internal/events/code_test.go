package events_test

import (
	"slices"
	"strings"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/events"
)

func TestADefinedCodeSatisfiesTheDeclarationInterface(t *testing.T) {
	c := events.Define("folder_down", events.Action, events.Doc("A folder has been down for long."), events.Shared())
	var d decl.Code = c
	if d.Name() != "folder_down" || d.Kind() != decl.ActionEvent || d.Doc() != "A folder has been down for long." ||
		!d.Shared() {
		t.Errorf("got %q %v %q shared=%v", d.Name(), d.Kind(), d.Doc(), d.Shared())
	}
}

func TestDefineRefusesAMalformedNameOrKind(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind decl.EventKind
	}{
		{"Folder_down", events.Action},
		{"folder-down", events.Action},
		{"", events.Record},
		{"folder_down", decl.EventKind(0)},
		{"folder_down", decl.EventKind(9)},
	} {
		func() {
			defer func() {
				r := recover()
				if r == nil || !strings.Contains(r.(string), "event code") {
					t.Errorf("Define(%q, %v): got panic %v, want a panic naming the event code", tc.name, tc.kind, r)
				}
			}()
			events.Define(tc.name, tc.kind)
		}()
	}
}

func TestTheSharedCodesAreDeclaredOnceWithTheEventsPackage(t *testing.T) {
	d := decl.New(events.Module)
	events.Declare(d)
	var names []string
	for _, c := range d.Codes() {
		if c.Shared() {
			names = append(names, c.Name())
		}
	}
	for _, want := range []string{"change_refused", "folder_needs_action", "unconfirmed_change_detected"} {
		if !slices.Contains(names, want) {
			t.Errorf("%s is not among the shared codes %v", want, names)
		}
	}
}
