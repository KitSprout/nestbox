package integration

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The log commands read the files the warden and the keeper wrote, also once
// no warden answers; the debug switch goes through the warden and is written
// where the hook and tool processes read it; the bundle holds the logs, the
// status and the keeper's state.
func TestTheLogCommandsReadTheLogsWithAndWithoutTheWardenAndTheBundleHoldsThem(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	m.startSystemService()
	m.waitStatus()

	on := m.command("logs", "--debug", "online", "--for", "10m")
	if on.code != 0 || !strings.HasPrefix(on.stdout, "Debug logging for online is on until ") {
		t.Fatalf("logs --debug: %s", on)
	}
	var sw map[string]any
	if !eventually(func() bool {
		b, err := os.ReadFile(m.data("run", "logdebug.json"))
		return err == nil && json.Unmarshal(b, &sw) == nil
	}) {
		t.Fatal("the debug switch was not written for the other processes")
	}
	if bad := m.command("logs", "--debug", "Not Valid", "--for", "10m"); bad.code != 2 {
		t.Errorf("a bad selector: %s", bad)
	}

	// The sweep runs in a worker: what it records is looked at below.
	if !eventually(func() bool { return strings.Contains(m.command("logs", "--comp", "resources").stdout, "the sweep ran") }) {
		t.Fatal("no record of the sweep at the start")
	}
	m.stopSystemService()
	// No warden answers now; the logs are read from the files.
	if down := m.command("status"); down.code != 4 {
		t.Fatalf("status with no warden: %s", down)
	}
	logs := m.command("logs")
	if logs.code != 0 || !strings.Contains(logs.stdout, "warden") || !strings.Contains(logs.stdout, "keeper") {
		t.Fatalf("logs with no warden:\n%s", logs)
	}
	for _, line := range strings.Split(strings.TrimSpace(logs.stdout), "\n") {
		if !regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d{3} `).MatchString(line) {
			t.Errorf("not one readable record per line: %q", line)
		}
	}
	if only := m.command("logs", "--comp", "keeper", "--json"); only.code != 0 || only.stdout == "" ||
		strings.Contains(only.stdout, `"comp":"warden"`) {
		t.Errorf("logs --comp keeper --json: %s", only)
	}
	// The sweep at the start recorded what nestbox itself takes, the keeper's
	// memory included.
	sweep := m.command("logs", "--comp", "resources")
	for _, name := range []string{"warden_rss_bytes", "keeper_rss_bytes", "db_bytes", "logs_bytes"} {
		if !regexp.MustCompile(`the sweep ran .* ` + name + `=\d{4,}( |\n)`).MatchString(sweep.stdout) {
			t.Errorf("no %s in the sweep's record: %s", name, sweep)
		}
	}
	// The system service's own operations left timing records: a table, not "No
	// timing records".
	if perf := m.command("diag", "perf"); perf.code != 0 || !strings.Contains(perf.stdout, "OPERATION") ||
		!strings.Contains(perf.stdout, "  MAX") {
		t.Errorf("diag perf: %s", perf)
	}

	b := m.command("diag", "bundle")
	path := regexp.MustCompile(`^(\S+) is written \(`).FindStringSubmatch(b.stdout)
	if b.code != 0 || path == nil {
		t.Fatalf("diag bundle: %s", b)
	}
	got := bundleNames(t, strings.Replace(path[1], "~", m.home, 1))
	for _, want := range []string{"versions.json", "status.json", "keeper.json"} {
		if !got[want] {
			t.Errorf("the bundle lacks %s: %v", want, got)
		}
	}
	hasLog := false
	for n := range got {
		hasLog = hasLog || strings.HasPrefix(n, "logs/")
	}
	if !hasLog {
		t.Errorf("the bundle holds no log: %v", got)
	}
}

func bundleNames(t *testing.T, path string) map[string]bool {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			return names
		}
		names[h.Name] = true
	}
}

// Test binaries do not wait for the disk to flush what they write; a built
// program always does.
func TestABuiltProgramWaitsForTheDisk(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	m.startSystemService()
	m.waitStatus()
	if got := m.logLines("warden.test_flush"); !strings.Contains(got, `"files":true`) {
		t.Errorf("the built program says of its files: %s", got)
	}
	if got := m.logLines("store.open"); !strings.Contains(got, `"synchronous":2`) { // 2 is FULL
		t.Errorf("the built program says of its database: %s", got)
	}
	m.stopSystemService()
}
