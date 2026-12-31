package extask

import (
	"slices"
	"strings"
	"testing"

	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extform"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// What adding says and asks comes from the declarations of the capabilities, and
// the defaults that the declarations tell of are the ones that adding gives.
func TestAddingSaysAndAsksWhatTheCapabilitiesDeclare(t *testing.T) {
	m, err := manifest.Parse([]byte(extdir.Head("chat", "1.0.0", "b")+`,
		"messages": {"send": "what others write", "subscribe": [{"kind": "message", "run": ["sh"]}, {"kind": "reply", "run": ["sh"]}]},
		"inbox": {"kinds": ["person"], "sender": ["title", "device"]}, "report": {"every": "1h", "run": ["sh"]}, "service": {"run": ["sh"]}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Sends messages into the inbox, for the folders you choose below: what others write",
		"Gets from the inbox, by running its program: the messages sessions send to it and the replies to its own messages",
		"Carries messages between this host and people elsewhere; Claude can write to them where its row allows.",
		"Says of each sender: title, device",
		"Gets a report every 1h and sends it where it likes: ",
		"A background service runs all the time and starts with nestbox.",
	}
	if got := extform.Permissions(m); !slices.EqualFunc(got, want, strings.HasPrefix) {
		t.Errorf("permissions:\n%s", strings.Join(got, "\n"))
	}
	k := Asker{Home: "/home/u", Dir: "/home/u"}
	a, _ := k.Defaults(m)
	on := false
	a.ServiceOff = &on
	a.Delivery, _ = coretest.Delivery(extform.DeliveryShown{DeliveryWay: extform.DeliveryWay{Way: "scheduled", Timing: map[string]any{"every": "30m"}}}, nil)
	labels := map[string]string{}
	for _, r := range k.Rows(m, a) {
		labels[r[0]] = r[1]
	}
	for _, c := range manifest.Capabilities {
		for _, r := range c.Rows {
			_, there := labels[r.Label]
			if later := slices.Contains([]string{"messages.events", "fetch", "health.every"}, r.Writes); there == later {
				t.Errorf("the row %q of %s is there: %v", r.Label, c.Name, there)
			}
			delete(labels, r.Label)
		}
	}
	if len(labels) > 0 {
		t.Errorf("rows that no capability declares: %v", labels)
	}
	if a, _ = k.Defaults(m); a.Delivery.Shown.Way != "" || len(a.Sending.Folders) > 0 || a.Sending.Handling != extform.HandlingData || !a.Sending.From.All ||
		!a.Report.On || a.Report.EveryText() != "1h" {
		t.Errorf("the defaults are %+v %+v %+v", a, a.Sending, a.Report)
	}
}

func TestAddingNamesTheCapabilitiesItPassesOver(t *testing.T) {
	m, err := manifest.Parse([]byte(`{"interface": 2, "name": "feeds", "version": "1.0.0", "brief": "b", "optional": ["fetch", "messages"],
		"commands": [{"name": "list", "kind": "query", "brief": "b", "run": ["sh"]}],
		"messages": {"send": "each new article"}, "fetch": {"timing": {"every": "6h"}, "run": ["sh"]}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	Describe(textfmt.New(&out, textfmt.Plain, 100), "feeds", extform.Source{Kind: extform.FromFolder}, m, nil, "~/feeds", "",
		func(c manifest.Command) string { return c.Name })
	if !strings.Contains(out.String(), "\nPassed over: messages and fetch, which this version of nestbox does not run\nPermissions: none needed\n") {
		t.Errorf("add shows:\n%s", out.String())
	}
}

// The lines of interface 2, which are shown once its capabilities are run.
func TestThePermissionsOfInterface2(t *testing.T) {
	m := &manifest.Manifest{Interface: 2, Messages: &manifest.Messages{Subscribe: []manifest.Take{{Kind: manifest.TakesState}, {Kind: manifest.TakesEvent}}},
		Inbox: &manifest.Inbox{Schemes: []manifest.Scheme{{Scheme: "person", Names: []string{"person", "people"}}, {Scheme: "team", Names: []string{"team", "teams"}}}},
		Fetch: &manifest.Fetch{}}
	m.Fetch.Timing.Every = manifest.ReportFloor
	want := []string{"Gets from the inbox: how its own messages stand and events of nestbox",
		"Carries messages between the sessions here and people and teams; Claude can write to them where its row allows.",
		"Runs by itself every 5m to look for messages."}
	if got := extform.Permissions(m); !slices.Equal(got, want) {
		t.Errorf("permissions:\n%s", strings.Join(got, "\n"))
	}
	m.Messages.Subscribe[1].Run = []string{"sh"}
	if got := extform.Permissions(m)[0]; got != "Gets from the inbox, by running its program: how its own messages stand and events of nestbox" {
		t.Errorf("with a run: %s", got)
	}
}
