package fakeclaude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Setup writes c as a control file in a temporary folder of t and returns
// the executable to run as the stand-in, this test binary, and the
// environment that makes it act as one. The test binary's TestMain must call
// RunIfAsked first. Without a RecordDir the runs are recorded in a temporary
// folder; either way the test fails at its end when a run recorded something
// the real Claude Code would refuse or drop (CheckViolations).
func Setup(t testing.TB, c Control) (exe string, env []string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if c.RecordDir == "" {
		c.RecordDir = t.TempDir()
	}
	CheckViolations(t, c.RecordDir)
	ctl := filepath.Join(t.TempDir(), "control.json")
	Write(t, ctl, c)
	// GORACE: a test binary built with the race detector otherwise waits a
	// second before it exits.
	return exe, []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "GORACE=atexit_sleep_ms=0", EnvRun + "=1", EnvControl + "=" + ctl}
}

// Write writes c to the control file at path; a running stand-in reads it at
// its next start.
func Write(t testing.TB, path string, c Control) {
	t.Helper()
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		t.Fatal(err)
	}
}

// Steer puts the file name with text into the folder of a session, where it
// steers its turns (turn.go), in one step: written beside it under another name and
// renamed, so the session never reads half of it. A script, the file "turn", gets
// the end of its last line where text has none.
func Steer(t testing.TB, dir, name, text string) {
	t.Helper()
	if name == "turn" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p+".steer", []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p+".steer", p); err != nil {
		t.Fatal(err)
	}
}

// Records reads every record the stand-in wrote into dir, the oldest run
// first: by the time each record was written, not by file name (the names
// carry process ids, whose order as text is not their order in time).
func Records(t testing.TB, dir string) []Record {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	type written struct {
		rec  Record
		at   int64
		name string
	}
	var all []written
	for _, p := range m {
		if strings.HasSuffix(p, ".tmp") {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		var r Record
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatal(err)
		}
		all = append(all, written{rec: r, at: st.ModTime().UnixNano(), name: p})
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].at != all[j].at {
			return all[i].at < all[j].at
		}
		return all[i].name < all[j].name
	})
	out := make([]Record, 0, len(all))
	for _, w := range all {
		out = append(out, w.rec)
	}
	return out
}

// CheckViolations makes t fail at its end when the stand-in's runs recorded
// in dir something the real Claude Code would refuse or drop, or the race
// detector reported a race in a session of claude --bg, whose output nobody reads.
func CheckViolations(t testing.TB, dir string) {
	t.Helper()
	t.Cleanup(func() {
		if v := Violations(t, dir); len(v) > 0 {
			t.Errorf("the real Claude Code would refuse or drop what the stand-in received:\n%s", strings.Join(v, "\n"))
		}
		for _, r := range raceReports(t, dir) {
			t.Errorf("a race in a session of claude --bg or in one of its hooks:\n%s", r)
		}
	})
}

// raceLog is the start of the files in RecordDir that hold the race detector's
// reports; it adds a point and the process id.
const raceLog = "race"

func raceReports(t testing.TB, dir string) (out []string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, raceLog+".*"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) > 0 {
			out = append(out, string(b))
		}
	}
	return out
}
