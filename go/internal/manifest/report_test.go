package manifest_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest/extdir"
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
	if _, err := manifest.Parse([]byte(reportHead+`}`), "0.4.0"); err == nil || !strings.Contains(err.Error(), "there is no command, no service, no messages, no report and no fetch") {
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
