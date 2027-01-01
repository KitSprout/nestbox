package extask

import (
	"strings"
	"testing"

	"nestbox/internal/extform"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

func alarm(t *testing.T, codes string) *manifest.Manifest {
	t.Helper()
	m, err := manifest.Parse([]byte(`{"interface": 2, "name": "alarm", "version": "1.0.0", "brief": "ring", "messages": {"subscribe": [
		{"kind": "event", "code": [`+codes+`], "run": ["sh"]}, {"kind": "event", "code": "folder_down", "state": "closed", "run": ["sh"]}]}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// Each code of the manifest is there once and on, and is turned off in the row's own list.
func TestTheEventsAreChosenInTheMenu(t *testing.T) {
	m := alarm(t, `"folder_down", "disk_low"`)
	a, ok, last, _ := show(t, m, nil, enter)
	if !ok || !strings.Contains(last, "Gets these events  folder_down, disk_low\n") || a.Sending.EventsShown(m.Messages.Subscribe) != "folder_down, disk_low" {
		t.Errorf("added with the defaults: %v %+v\n%s", ok, a.Sending, last)
	}
	a, ok, _, all := show(t, m, nil, up+enter+" "+enter+down+enter)
	if on := a.Sending.EventsFor(m.Messages.Subscribe); !ok || on["folder_down"] || !on["disk_low"] {
		t.Errorf("one turned off: %v %v", ok, on)
	}
	for _, want := range []string{"Which events of nestbox is notes given?", "[x] folder_down\n", "[ ] folder_down\n", "Gets these events  disk_low\n"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	a, ok, last, _ = show(t, m, nil, up+enter+" "+down+" "+enter+down+enter)
	if !ok || !strings.Contains(last, "Gets these events  none\n") || a.Sending.EventsShown(m.Messages.Subscribe) != "none" {
		t.Errorf("all turned off: %v\n%s", ok, last)
	}
	// Set begins with what was chosen.
	x := &extform.Installed{Name: "alarm", Manifest: m, Record: extform.Record{Messages: &extform.Sending{Handling: extform.HandlingData, Events: map[string]bool{"disk_low": false}}}}
	if _, _, last, _ = show(t, m, x, down+enter); !strings.Contains(last, "Gets these events  folder_down\n") {
		t.Errorf("set shows:\n%s", last)
	}
}

// An update has the row where the version brings a code, with what was turned off as it was.
func TestAnUpdateAsksAboutNewEvents(t *testing.T) {
	old := alarm(t, `"folder_down", "disk_low"`)
	s := extform.Sending{Handling: extform.HandlingData, Events: map[string]bool{"disk_low": false}}.Agreed(old)
	x := &extform.Installed{Name: "alarm", Manifest: old, Record: extform.Record{Messages: &s}}
	if g := extform.Gain(x, old, alarm(t, `"folder_down", "disk_low"`)); len(g.Labels)+len(g.Permissions) != 0 {
		t.Errorf("the same codes: %+v", g)
	}
	m := alarm(t, `"folder_down", "disk_low", "memory_low"`)
	g := extform.Gain(x, old, m)
	if strings.Join(g.Labels, "|") != "Gets these events" || g.Record.Messages.EventsShown(m.Messages.Subscribe) != "folder_down, memory_low" {
		t.Fatalf("a new code: %+v %+v", g.Labels, g.Record.Messages)
	}
	var drawn strings.Builder
	k := Asker{Home: "/home/u", Keys: strings.NewReader(enter), Screen: textfmt.NewScreen(&drawn, 80), Gains: true, New: g.Labels, Done: "Update alarm"}
	if _, ok := k.Menu("alarm", m, x.With(m, g.Record)); !ok || !strings.Contains(drawn.String(), "Gets these events") {
		t.Errorf("%v\n%s", ok, drawn.String())
	}
	// A code that goes is asked about anew where it comes back.
	less := extform.Gain(x, old, alarm(t, `"folder_down"`)).Record
	if g = extform.Gain(x.With(alarm(t, `"folder_down"`), less), alarm(t, `"folder_down"`), old); g.Record.Messages.EventsShown(old.Messages.Subscribe) != "folder_down, disk_low" || len(g.Labels) != 1 {
		t.Errorf("a code that came back: %+v %+v", g.Labels, g.Record.Messages)
	}
}
