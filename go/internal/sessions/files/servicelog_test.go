package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudetext"
)

// The lines below are as a real service (2.1.345) and a resumed session
// wrote them when the backend refused to resume a session of the
// service's earlier run.
func TestAnExitTheServiceNamesCarriesItsSessionAndWhatItsOwnDebugLogSays(t *testing.T) {
	dir := t.TempDir()
	service := filepath.Join(dir, "debug.log")
	write := func(path string, lines ...string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		f.WriteString(strings.Join(lines, "\n") + "\n")
	}
	write(filepath.Join(dir, "debug-cse_old.log"),
		"2026-12-16T08:41:30.000Z [ERROR] an error of the day before",
		"2026-12-17T02:07:59.383Z [DEBUG] MDM settings load completed in 0ms",
		"2026-12-17T02:08:01.396Z [ERROR] CCRClient: Epoch mismatch (409, reason=session_not_active), shutting down")
	write(filepath.Join(dir, "debug-cse_new.log"),
		"2026-12-16T08:41:30.000Z [ERROR] Error: an error of the day before",
		"2026-12-17T02:09:00.100Z [ERROR] Error: Workspace not trusted.",
		`2026-12-17T02:09:00.110Z [ERROR] "Hook SessionStart:resume (SessionStart) error: status code 2\nstderr:\nnestbox: a line"`, // of a hook that woke it
		"2026-12-17T02:09:00.120Z [ERROR] Hook UserPromptSubmit (UserPromptSubmit) error: status code 137")
	write(service,
		"2026-12-17T02:08:01.412Z [DEBUG] [bridge:session] sessionId=[REDACTED] failed exit_code=1 pid=17506",
		"2026-12-17T02:08:01.413Z [DEBUG] [bridge:session] sessionId=[REDACTED] workId=cse_old exited status=failed duration=2s",
		"2026-12-17T02:08:01.422Z [ERROR] Bridge session failed: Process exited with error",
		"2026-12-17T02:09:00.200Z [DEBUG] [bridge:session] sessionId=[REDACTED] workId=cse_new exited status=failed duration=1s",
		"2026-12-17T02:09:00.210Z [ERROR] Bridge session failed: Process exited with error",
		"2026-12-17T02:09:30.000Z [DEBUG] [bridge:session] sessionId=[REDACTED] workId=cse_gone exited status=failed duration=1s",
		"2026-12-17T02:09:35.000Z [ERROR] Bridge session failed: Process exited with error")
	lg := &ServiceLog{Path: service, Since: time.Date(2026, 12, 17, 2, 7, 0, 0, time.UTC)}
	lines, err := lg.Update()
	if err != nil || len(lines) != 3 {
		t.Fatalf("lines %+v, %v: want three exits", lines, err)
	}
	if l := lines[0]; l.Session != "cse_old" || !l.Refused || l.DebugLog != filepath.Join(dir, "debug-cse_old.log") {
		t.Errorf("the refused resume: %+v", l)
	}
	if l := lines[1]; l.Session != "cse_new" || l.Refused || l.Cause != "Workspace not trusted." {
		t.Errorf("the failed new session: %+v", l)
	}
	// A failure line too long after the line naming the process is not
	// taken for that process's.
	if l := lines[2]; l.Session != "" || l.DebugLog != service {
		t.Errorf("an exit with no session named: %+v", l)
	}
}

// A real service writes a duration of more than a minute with spaces between
// its parts ("1m 27s", "6h 28m 37s"); the whole duration is read, so the
// process's start is placed where it was.
func TestAnExitLineWithADurationOfSeveralPartsPlacesTheProcessStartByTheWholeDuration(t *testing.T) {
	const at = "2026-12-17T08:36:37.655Z"
	end, _ := time.Parse(time.RFC3339Nano, at)
	for text, d := range map[string]time.Duration{
		"2s":         2 * time.Second,
		"1m 27s":     time.Minute + 27*time.Second,
		"6h 28m 37s": 6*time.Hour + 28*time.Minute + 37*time.Second,
	} {
		l, ok := claudetext.ParseDebugLine(at + " [DEBUG] [bridge:session] sessionId=[REDACTED] workId=cse_1 exited status=interrupted duration=" + text)
		if !ok {
			t.Fatal("the line does not parse")
		}
		v, ok := l.OfProcesses().(claudetext.ProcessEnded)
		e := exitOf(l.At, v)
		if !ok || e.session != "cse_1" {
			t.Fatalf("%s: %+v %v", text, e, ok)
		}
		if want := end.Add(-d - exitPair); !e.start.Equal(want) {
			t.Errorf("duration=%s: the start is %s, want %s", text, e.start, want)
		}
	}
}
