package extask

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

var reporting = extdir.Head("notes", "1.0.0", "keep notes") + `, "report": {"every": "1h", "run": ["sh"]}`

func reporter(t *testing.T, more string) *manifest.Manifest {
	t.Helper()
	m, err := manifest.Parse([]byte(reporting+more+"}"), "")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAReportComesAtItsIntervalAnotherWithEachReadingOrNotAtAll(t *testing.T) {
	m := reporter(t, "")
	a, ok, last, _ := show(t, m, nil, enter)
	want := `  Gets a report of this host  every 1h

❯ Add notes
  Cancel

↑↓ move · Enter change or choose · Esc cancel
`
	if !ok || last != want {
		t.Errorf("%v\n%s\nwant\n%s", ok, last, want)
	}
	if a.Report == nil || !a.Report.On || a.Report.Live || a.Report.Every != time.Hour {
		t.Errorf("the default: %+v", a.Report)
	}
	row := up + enter // the row's choices: live, every 1h (chosen), another interval, no
	a, ok, _, _ = show(t, m, nil, row+up+enter+down+enter)
	if !ok || !a.Report.On || !a.Report.Live {
		t.Errorf("with each reading: %+v", a.Report)
	}
	a, ok, _, _ = show(t, m, nil, row+down+enter+"\x7f\x7f1d"+enter+down+enter)
	if !ok || !a.Report.On || a.Report.Live || a.Report.Every != 24*time.Hour {
		t.Errorf("another interval: %v %+v", ok, a.Report)
	}
	if _, _, last, _ = show(t, m, nil, row+down+enter+"\x7f\x7f4m"+enter); !strings.Contains(last, "The shortest interval is 5m.") {
		t.Errorf("too often:\n%s", last)
	}
	a, ok, last, _ = show(t, m, nil, row+down+down+enter+down+enter)
	if !ok || a.Report.On || !strings.Contains(last, "Gets a report of this host  no\n") {
		t.Errorf("not at all: %v %+v\n%s", ok, a.Report, last)
	}
}

func TestSetShowsWhatWasChosenForTheReportAndNoWhereNothingWas(t *testing.T) {
	m := reporter(t, "")
	x := &extension.Installed{Name: "notes", Manifest: m}
	if a, _, last, _ := show(t, m, x, esc); a.Report.On || !strings.Contains(last, "❯ Gets a report of this host  no\n") {
		t.Errorf("a manifest in place that gained it: %+v\n%s", a.Report, last)
	}
	x.Record.Report = &manifest.ReportChoice{On: true, Live: true, Every: 6 * time.Hour}
	if a, _, last, _ := show(t, m, x, esc); !a.Report.Live || !strings.Contains(last, "live, with each usage reading\n") {
		t.Errorf("chosen before: %+v\n%s", a.Report, last)
	}
	// The interval is kept while it is live or off, and shown again.
	x.Record.Report.On = false
	if a, ok, _, _ := show(t, m, x, enter+up+up+enter+down+enter); !ok || !a.Report.On || a.Report.Live || a.Report.Every != 6*time.Hour {
		t.Errorf("turned on again: %+v", a.Report)
	}
}

func TestAVersionThatGainsTheReportAsks(t *testing.T) {
	x := &extension.Installed{Name: "notes", Manifest: &manifest.Manifest{}}
	rec, _, now, missing, asks := Carry(x, reporter(t, ""))
	if !asks || missing != "" || now.Report == nil || !now.Report.On || now.Report.Every != time.Hour || rec.Report != nil {
		t.Errorf("gained: asks %v, missing %q, %+v, the record %+v", asks, missing, now.Report, rec.Report)
	}
	x.Record.Report = &manifest.ReportChoice{Every: time.Hour}
	if _, _, now, _, asks = Carry(x, reporter(t, "")); asks || now.Report == nil || now.Report.On {
		t.Errorf("chosen before: asks %v, %+v", asks, now.Report)
	}
}

func TestThePermissionsNameEverythingTheReportHolds(t *testing.T) {
	var b strings.Builder
	o := textfmt.New(&b, textfmt.Plain, 0)
	Describe(o, "notes", extension.Source{Kind: extension.FromFolder}, reporter(t, ""), nil, "~/notes", "", nil)
	got := strings.Join(strings.Fields(b.String()), " ")
	if strings.Contains(got, "none needed") {
		t.Errorf("described as needing nothing:\n%s", b.String())
	}
	for _, w := range []string{"every 1h", "where it likes", "this computer's name, system and time zone", "an id of this installation", "your user name", "e-mail address", "organisation",
		"plan", "end of the sign-in", "versions", "usage", "by hour and model", "estimate of their cost", "each folder's name", "restarts", "time offline or asleep", "Nothing of your conversations", "last seven days", "nestbox report"} {
		if !strings.Contains(got, w) {
			t.Errorf("it does not say %q:\n%s", w, b.String())
		}
	}
}
