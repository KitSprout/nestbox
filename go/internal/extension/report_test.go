package extension

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

var reportHead = extdir.Head("ship", "1.0.0", "b")

func TestAManifestMayHaveOnlyTheReport(t *testing.T) {
	m, err := manifest.Parse([]byte(reportHead+`, "report": {"every": "1h", "run": ["./send.sh", "all"]}}`), "0.4.0")
	if err != nil {
		t.Fatal(err)
	}
	if want := (&manifest.Reporting{Every: time.Hour, Run: []string{"./send.sh", "all"}}); !reflect.DeepEqual(m.Report, want) || m.Report.Limit() != manifest.ItemTimeout {
		t.Fatalf("read %+v", m.Report)
	}
	if got := m.Programs(); len(got) != 1 || got[0] != "send.sh" {
		t.Errorf("its programs: %v", got)
	}
	m, err = manifest.Parse([]byte(reportHead+`, "report": {"every": "5m", "run": ["sh"], "timeout": "10m"}}`), "0.4.0")
	if err != nil || m.Report.Limit() != 10*time.Minute {
		t.Fatalf("with a time of its own: %+v %v", m, err)
	}
}

func TestAReportCanComeWithEachReadingOfTheUsage(t *testing.T) {
	m, err := manifest.Parse([]byte(reportHead+`, "report": {"every": "live", "run": ["sh"]}}`), "0.4.0")
	if err != nil || !m.Report.Live {
		t.Fatalf("%+v %v", m, err)
	}
	live, fixed := m.Report.Proposed(), manifest.Reporting{Every: 2 * time.Hour}.Proposed()
	if !live.On || !live.Live || live.Interval() != manifest.LiveAtLeast || live.EveryText() != "live" || live.Every < manifest.ReportFloor {
		t.Errorf("live: %+v", live)
	}
	if !fixed.On || fixed.Live || fixed.Interval() != 2*time.Hour || fixed.EveryText() != "2h" {
		t.Errorf("at an interval: %+v", fixed)
	}
}

func TestAReportThatCannotBeMadeOrRunIsRefused(t *testing.T) {
	for name, c := range map[string][2]string{
		"not an object":       {`"hourly"`, "report must be an object"},
		"no interval":         {`{"run": ["sh"]}`, "report has no every"},
		"no duration":         {`{"every": "daily", "run": ["sh"]}`, `every of report: "daily" is not a duration`},
		"too often":           {`{"every": "4m59s", "run": ["sh"]}`, "every of report: the shortest interval is 5m"},
		"nothing run":         {`{"every": "1h"}`, "report has no run"},
		"a file without a ./": {`{"every": "1h", "run": ["bin/send"]}`, "is written ./bin/send"},
		"a bad timeout":       {`{"every": "1h", "run": ["sh"], "timeout": "0s"}`, "the timeout of report must be a duration"},
		"a later field":       {`{"every": "1h", "run": ["sh"], "at": "09:00"}`, `the field "at" of report is not known`},
		"a later placeholder": {`{"every": "1h", "run": ["{bin}/send"]}`, "{bin} in run of report is not known"},
	} {
		if _, err := manifest.Parse([]byte(reportHead+`, "report": `+c[0]+`}`), "0.4.0"); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := manifest.Parse([]byte(reportHead+`}`), "0.4.0"); err == nil || !strings.Contains(err.Error(), "there is no command, no messages, no report and no service") {
		t.Errorf("nothing at all: %v", err)
	}
}

func TestTheProgramOfTheReportIsCheckedAsAnyOther(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(reportHead+`, "report": {"every": "1h", "run": ["./send.sh"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := manifest.Check(dir, manifest.ThisHost("0.4.0")); len(r.Problems) != 1 || r.Problems[0] != "send.sh is missing" {
		t.Fatalf("without its file: %+v", r)
	}
}

func TestWhatIsGivenBeginsAWeekBeforeEveryTurningOn(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	on, off := manifest.ReportChoice{On: true, Every: time.Hour}, manifest.ReportChoice{Every: time.Hour}
	first := on.After(nil, now)
	if !first.On || first.Every != time.Hour || !first.From.Equal(now.AddDate(0, 0, -7)) {
		t.Fatalf("turned on at the add: %+v", first)
	}
	faster := manifest.ReportChoice{On: true, Every: 5 * time.Minute}.After(&first, now.Add(time.Hour))
	if faster.Every != 5*time.Minute || !faster.From.Equal(first.From) {
		t.Fatalf("another interval: %+v", faster)
	}
	stopped := off.After(&faster, now.Add(2*time.Hour))
	if again := on.After(&stopped, now.Add(3*time.Hour)); stopped.On || !again.From.Equal(now.Add(3*time.Hour).AddDate(0, 0, -7)) {
		t.Fatalf("turned off %+v and on again %+v", stopped, again)
	}
}

func TestAVersionWithoutTheReportDropsWhatWasChosenForIt(t *testing.T) {
	rec := Record{Report: &manifest.ReportChoice{On: true, Every: time.Hour}}
	if got := Carry(rec, &manifest.Manifest{Report: &manifest.Reporting{Every: time.Minute}}); got.Report == nil || got.Report.Every != time.Hour {
		t.Errorf("a version with it: %+v", got.Report)
	}
	if got := Carry(rec, &manifest.Manifest{}); got.Report != nil {
		t.Errorf("a version without it: %+v", got.Report)
	}
}

// reporter installs an extension in place that asks for the report.
func reporter(t *testing.T, name string, c *manifest.ReportChoice) (layout.Layout, string) {
	t.Helper()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	dir := filepath.Join(home, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(reportHead+`, "report": {"every": "1h", "run": ["sh"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Save(lay, name, Record{Source: Source{Kind: FromFolder, Address: dir}, Report: c}); err != nil {
		t.Fatal(err)
	}
	return lay, dir
}

func TestTheExtensionsThatGetTheReportAreReadFromTheirRecords(t *testing.T) {
	on := manifest.ReportChoice{On: true, Every: time.Hour, From: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	lay, _ := reporter(t, "ship", &on)
	for name, r := range map[string]Record{"quiet": {Report: &manifest.ReportChoice{Every: time.Hour}}, "plain": {}} {
		if err := Save(lay, name, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(lay.Extension("torn"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lay.ExtensionRecord("torn"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, unread := Reporters(lay)
	if len(got) != 1 || !reflect.DeepEqual(got["ship"], on) || !slices.Equal(unread, []string{"torn"}) {
		t.Fatalf("%+v, not read %v", got, unread)
	}
}

func TestAReportThatWasNotTakenIsAProblemOfItsOwnUntilItIsOrIsTurnedOff(t *testing.T) {
	lay, dir := reporter(t, "ship", &manifest.ReportChoice{On: true, Every: time.Hour})
	h := manifest.ThisHost("0.4.0")
	state := func() (string, string, *ListedReport) {
		l := ListAll(lay, h).Extensions
		if len(l) != 1 {
			t.Fatalf("%d listed", len(l))
		}
		return l[0].State, l[0].Reason, l[0].Report
	}
	if s, why, r := state(); s != "ok" || why != "" || r == nil || !r.On || r.Every != "1h" || r.TakenAt != nil || r.NextAt != nil {
		t.Fatalf("before any: %s %q %+v", s, why, r)
	}
	taken, next := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 10, 5, 0, 0, time.UTC)
	if err := NoteReport(lay, "ship", ReportNote{TakenAt: &taken, NextAt: &next, Reason: "no route"}); err != nil {
		t.Fatal(err)
	}
	s, why, r := state()
	if s != "problem" || !strings.Contains(why, "its report was not taken: no route; tried again at 2026-12-01") || !r.TakenAt.Equal(taken) || !r.NextAt.Equal(next) {
		t.Fatalf("not taken: %s %q %+v", s, why, r)
	}
	// An item that was handed over does not clear it, nor it an item's.
	if err := NoteFailure(lay, "ship", "no token"); err != nil {
		t.Fatal(err)
	}
	if _, why, _ := state(); !strings.Contains(why, "no token") || !strings.Contains(why, "no route") {
		t.Fatalf("both: %q", why)
	}
	if err := NoteFailure(lay, "ship", ""); err != nil {
		t.Fatal(err)
	}
	if _, why, _ := state(); !strings.Contains(why, "no route") {
		t.Fatalf("after an item was taken: %q", why)
	}
	if err := NoteReport(lay, "ship", ReportNote{TakenAt: &next, NextAt: &next}); err != nil {
		t.Fatal(err)
	}
	if s, why, _ := state(); s != "ok" || why != "" {
		t.Fatalf("taken again: %s %q", s, why)
	}
	// Turned off, what the last try said no longer counts.
	if err := NoteReport(lay, "ship", ReportNote{Reason: "no route"}); err != nil {
		t.Fatal(err)
	}
	if err := Save(lay, "ship", Record{Source: Source{Kind: FromFolder, Address: dir}, Report: &manifest.ReportChoice{Every: time.Hour}}); err != nil {
		t.Fatal(err)
	}
	if s, why, r := state(); s != "ok" || why != "" || r.On || r.Every != "1h" {
		t.Fatalf("turned off: %s %q %+v", s, why, r)
	}
	if err := Remove(lay, "ship"); err != nil {
		t.Fatal(err)
	}
	if err := NoteReport(lay, "ship", ReportNote{Reason: "late"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lay.ExtensionReport("ship")); !os.IsNotExist(err) {
		t.Fatalf("a removed extension was noted: %v", err)
	}
}
