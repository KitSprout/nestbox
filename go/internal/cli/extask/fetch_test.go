package extask

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/extform"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

func TestTheMenuChoosesWhenItLooksForMessages(t *testing.T) {
	m, err := manifest.Parse([]byte(`{"interface": 2, "name": "feeds", "version": "1.0.0", "brief": "b", "messages": {"send": "articles"},
		"fetch": {"timing": {"every": "30m"}, "run": ["sh"]}, "report": {"every": "1h", "run": ["sh"]}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	half := manifest.FetchChoice{On: true, Every: 30 * time.Minute}
	if a, _ := (Asker{}).Defaults(m); a.Fetch == nil || *a.Fetch != half {
		t.Errorf("adding gives %+v", a.Fetch)
	}
	menuOf := func(now *manifest.FetchChoice, gains bool, keys string) (*manifest.FetchChoice, string) {
		t.Helper()
		var drawn strings.Builder
		k := Asker{Home: "/home/u", Keys: strings.NewReader(keys), Screen: textfmt.NewScreen(&drawn, 100), Gains: gains, New: []string{looksFor, getsReport}}
		a, ok := k.Menu("feeds", m, &extform.Installed{Name: "feeds", Manifest: m, Record: extform.Record{Fetch: now,
			Messages: &extform.Sending{Folders: []string{"web"}}, Report: &manifest.ReportChoice{On: true, Every: time.Hour}}})
		if !ok {
			t.Fatalf("cancelled:\n%s", drawn.String())
		}
		if a.Report == nil || !a.Report.On || a.Report.Every != time.Hour {
			t.Errorf("the report is changed: %+v", a.Report)
		}
		return a.Fetch, drawn.String()
	}
	const save = down + down + enter // from the row of the runs over that of the report
	if c, drawn := menuOf(&half, false, save); *c != half || !strings.Contains(drawn, "Looks for messages") || !strings.Contains(drawn, "every 30m") {
		t.Errorf("left alone: %+v\n%s", c, drawn)
	}
	if c, _ := menuOf(&half, false, enter+down+down+enter+save); c.On || c.Every != half.Every {
		t.Errorf("turned off: %+v", c)
	}
	off := manifest.FetchChoice{Every: 2 * time.Hour}
	if c, drawn := menuOf(&off, false, enter+up+up+enter+save); !c.On || c.Every != 2*time.Hour || !strings.Contains(drawn, "Every 2h") {
		t.Errorf("turned on again: %+v\n%s", c, drawn)
	}
	const erase = "\x7f\x7f\x7f"
	if c, drawn := menuOf(&half, false, enter+down+enter+erase+"1m"+enter+erase+"6h"+enter+save); !c.On || c.Every != 6*time.Hour || !strings.Contains(drawn, "The shortest interval is 5m.") {
		t.Errorf("another interval: %+v\n%s", c, drawn)
	}
	if c, _ := menuOf(nil, false, save); c.On { // its folder gained it, and nobody was asked
		t.Errorf("not asked about: %+v", c)
	}
	if c, _ := menuOf(nil, true, save); *c != half { // an update brings it
		t.Errorf("gained: %+v", c)
	}
	if off.On || half != (manifest.FetchChoice{On: true, Every: 30 * time.Minute}) {
		t.Error("the menu changed what is kept")
	}
}
