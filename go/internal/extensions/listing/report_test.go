package listing

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

func TestAReportThatWasNotTakenIsAProblemOfItsOwnUntilItIsOrIsTurnedOff(t *testing.T) {
	home := t.TempDir()
	lay, dir := layout.Layout{Home: home, Data: filepath.Join(home, "data")}, filepath.Join(home, "ship")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(extdir.Head("ship", "1.0.0", "b")+`, "report": {"every": "1h", "run": ["sh"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	row := extform.Row{Record: extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir}, Report: &manifest.ReportChoice{On: true, Every: time.Hour}}}
	h := manifest.ThisHost("0.4.0")
	var note extform.ReportNote
	state := func() (string, string, *extform.LastRun) {
		x := disk.Look(lay, h, "ship", row)
		x.Stand.Report = note
		l := ListAll([]*extform.Installed{x}, h).Rows
		if len(l) != 1 {
			t.Fatalf("%d listed", len(l))
		}
		return l[0].State, l[0].Reason, l[0].Report
	}
	if s, why, r := state(); s != "ok" || why != "" || r == nil || r.LastAt != nil || r.NextAt != nil {
		t.Fatalf("before any: %s %q %+v", s, why, r)
	}
	taken, next := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 10, 5, 0, 0, time.UTC)
	note = extform.ReportNote{TakenAt: &taken, NextAt: &next, Reason: "no route"}
	s, why, r := state()
	if s != "problem" || !strings.Contains(why, "its report was not taken: no route; tried again at 2026-12-01") || !r.LastAt.Equal(taken) || !r.NextAt.Equal(next) {
		t.Fatalf("not taken: %s %q %+v", s, why, r)
	}
	// An item that was handed over does not clear it, nor it an item's.
	row.Failure = "no token"
	if _, why, _ := state(); !strings.Contains(why, "no token") || strings.Contains(why, "no route") {
		t.Fatalf("of both the first is told: %q", why)
	}
	row.Failure = ""
	if _, why, _ := state(); !strings.Contains(why, "no route") {
		t.Fatalf("after an item was taken: %q", why)
	}
	note = extform.ReportNote{TakenAt: &next, NextAt: &next}
	if s, why, _ := state(); s != "ok" || why != "" {
		t.Fatalf("taken again: %s %q", s, why)
	}
	// Turned off, what the last try said no longer counts.
	note = extform.ReportNote{Reason: "no route"}
	row.Record.Report = &manifest.ReportChoice{Every: time.Hour}
	if s, why, r := state(); s != "ok" || why != "" || r.Reason != "" {
		t.Fatalf("turned off: %s %q %+v", s, why, r)
	}
}

func TestAnExtensionWhoseEnvironmentIsPreparedStandsWell(t *testing.T) {
	home := t.TempDir()
	lay, h := layout.Layout{Home: home, Data: filepath.Join(home, "data")}, manifest.ThisHost("0.3.0")
	rec := extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: extdir.Dir(t, manifest.File, `[{"name": "here", "path": ["bin"]}]`)}, Environment: "here"}
	if state, why := State(disk.Look(lay, h, "demo", extform.Row{Record: rec}), h); state != "ok" {
		t.Errorf("%s: %s", state, why)
	}
}
