package plugin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOnlyAFailedHookOfTheNestboxPluginCountsInADebugLog(t *testing.T) {
	t.Parallel()
	const at = "2026-11-19T19:29:39.274Z"
	cases := []struct {
		name, line string
		failure    bool
	}{
		{"status 1", at + " [DEBUG] Hooks: SessionStart:startup [command hook] (plugin nestbox@inline) finished with status 1 (27ms)", true},
		{"status 0", at + " [DEBUG] Hooks: SessionStart:startup [command hook] (plugin nestbox@inline) finished with status 0 (17ms)", false},
		{"timed out", at + " [DEBUG] Hooks: UserPromptSubmit [command hook] (plugin nestbox@inline) timed out after 5000ms (5035ms)", true},
		{"failed to start", at + " [DEBUG] Hooks: Stop [command hook] (plugin nestbox@inline) failed to start", true},
		{"moved to the background", at + " [DEBUG] Hooks: PreToolUse:AskUserQuestion [command hook] (plugin nestbox@inline) moved to the background (14ms)", false},
		{"cancelled", at + " [DEBUG] Hooks: Stop [command hook] (plugin nestbox@inline) cancelled", false},
		{"another plugin", at + " [DEBUG] Hooks: SessionStart:startup [command hook] (plugin other@inline) finished with status 1 (1ms)", false},
		{"not a hook of the plugin's events", at + " [DEBUG] Hooks: Elsewhere [command hook] (plugin nestbox@inline) finished with status 1 (1ms)", false},
		{"an echo of a hook's output", at + ` [DEBUG] Hook SessionStart:startup (SessionStart) success: Hooks: Stop [command hook] (plugin nestbox@inline) finished with status 1`, false},
		{"a quoted line", at + ` [DEBUG] "Hooks: Stop [command hook] (plugin nestbox@inline) finished with status 1 (1ms)"`, false},
		{"no time", `Hooks: Stop [command hook] (plugin nestbox@inline) finished with status 1 (1ms)`, false},
		{"no level", at + ` Hooks: Stop [command hook] (plugin nestbox@inline) finished with status 1 (1ms)`, false},
		{"status that is no number", at + " [DEBUG] Hooks: Stop [command hook] (plugin nestbox@inline) finished with status x (1ms)", false},
	}
	for _, c := range cases {
		f, ok := parseHooksLine(c.line)
		if ok != c.failure {
			t.Errorf("%s: %v", c.name, ok)
		}
		if ok && (f.At != time.Date(2026, 11, 19, 19, 29, 39, 274e6, time.UTC) || f.Hook == "" || f.Ending == "") {
			t.Errorf("%s: %+v", c.name, f)
		}
	}
	f, _ := parseHooksLine(cases[0].line)
	if f.Hook != "SessionStart:startup" || f.Ending != "finished with status 1 (27ms)" {
		t.Fatalf("%+v", f)
	}
}

func TestAScanReadsOnlyWhatIsNewAndOnlyWholeLines(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "debug-cse_1.log")
	bad := func(sec int) string {
		return fmt.Sprintf("2026-11-19T19:30:%02d.000Z [DEBUG] Hooks: Stop [command hook] (plugin nestbox@inline) finished with status 1 (1ms)\n", sec)
	}
	write := func(s string) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		f.WriteString(s)
	}
	since := time.Date(2026, 11, 19, 19, 30, 5, 0, time.UTC)
	write(bad(1) + bad(10) + "2026-11-19T19:30:11.000Z [DEBUG] Hooks: Stop [command") // the last line is not finished
	got, next := scanLog(path, 0, since)
	if len(got) != 1 || got[0].At.Second() != 10 {
		t.Fatalf("first scan %+v", got)
	}
	write(" hook] (plugin nestbox@inline) finished with status 1 (1ms)\n" + bad(20))
	got, next2 := scanLog(path, next, since)
	if len(got) != 2 || got[0].At.Second() != 11 || got[1].At.Second() != 20 || next2 <= next {
		t.Fatalf("second scan %+v", got)
	}
	if got, again := scanLog(path, next2, since); len(got) != 0 || again != next2 {
		t.Fatalf("a scan with nothing new: %+v at %d", got, again)
	}
	// A file that was replaced by a shorter one is read from its start.
	if err := os.WriteFile(path, []byte(bad(30)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := scanLog(path, next2, since); len(got) != 1 || got[0].At.Second() != 30 {
		t.Fatalf("a new file: %+v", got)
	}
	if got, at := scanLog(filepath.Join(t.TempDir(), "none.log"), 7, since); len(got) != 0 || at != 7 {
		t.Fatalf("a missing file: %+v at %d", got, at)
	}
}

// Claude Code 2.1.345 writes the end of some hooks in a second form, without
// "Hooks: " and without the plugin's name: "SessionEnd:other [command hook 1]
// completed with status 0", "ConfigChange:skills [command hook] completed
// with status 0". nestbox's plugin, loaded through CLAUDE_CODE_PLUGIN_DIRS,
// runs as the first hook of an event (its SessionStart line names it as
// command hook 1, and its SessionEnd ran as hook 1 by the hook log's times),
// so a failure of hook 1, or of the only hook, counts as one of nestbox's.
func TestAFailedHookInTheSecondLineFormCountsWhenItIsTheFirstHook(t *testing.T) {
	t.Parallel()
	const at = "2026-12-17T02:08:52.261Z"
	cases := []struct {
		name, line string
		failure    bool
	}{
		{"hook 1 status 1", at + " [DEBUG] SessionEnd:other [command hook 1] completed with status 1", true},
		{"only hook status 2", at + " [DEBUG] ConfigChange:skills [command hook] completed with status 2", true},
		{"hook 1 status 0", at + " [DEBUG] SessionEnd:other [command hook 1] completed with status 0", false},
		{"only hook status 0", at + " [DEBUG] ConfigChange:skills [command hook] completed with status 0", false},
		{"another hook", at + " [DEBUG] SessionEnd:other [command hook 2] completed with status 1", false},
		{"not an event of the plugin", at + " [DEBUG] Elsewhere:x [command hook 1] completed with status 1", false},
		{"an echo of a hook's output", at + " [DEBUG] Hook output: SessionEnd:other [command hook 1] completed with status 1", false},
		{"status that is no number", at + " [DEBUG] SessionEnd:other [command hook 1] completed with status x", false},
	}
	for _, c := range cases {
		f, ok := parseHooksLine(c.line)
		if ok != c.failure {
			t.Errorf("%s: %v", c.name, ok)
		}
		if ok && (f.Hook == "" || f.Ending == "") {
			t.Errorf("%s: %+v", c.name, f)
		}
	}
	if f, _ := parseHooksLine(cases[0].line); f.Hook != "SessionEnd:other" || f.Ending != "completed with status 1" {
		t.Fatalf("%+v", f)
	}
}

// The debug logs are read at each place they may lie, also in a folder whose name
// means something in a pattern.
func TestTheDebugLogsAreReadInAFolderOfAnyName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Disk [1]")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "debug-cse_1.log")
	for _, p := range []string{log, filepath.Join(dir, "service.log")} {
		if err := os.WriteFile(p, []byte("a line\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	older := filepath.Join(t.TempDir(), "debug-cse_2.log")
	if err := os.WriteFile(older, []byte("a line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := scanDir(context.Background(), scanIn{dirs: []string{dir, filepath.Join(dir, "absent"), filepath.Dir(older)}})
	if err != nil || len(out.pos) != 2 || out.pos[log] == 0 || out.pos[older] == 0 {
		t.Errorf("read %v, %v", out.pos, err)
	}
}

// The end of the hook that waits, by which it wakes its session, by the end of the session
// or at Claude Code's limit, stands in the log in a form of its own, which names no plugin.
// It is no failure, whatever its status.
func TestTheEndOfTheHookThatWaitsIsNoFailure(t *testing.T) {
	t.Parallel()
	for _, line := range []string{
		`[DEBUG] Hooks: SessionStart:startup [command hook 2] (plugin nestbox@inline) moved to the background (3ms)`,
		`[DEBUG] Hooks: Config-based async hook, backgrounding process async_hook_4711`,
		`[ERROR] "Hook SessionStart:startup (SessionStart) error: status code 2\nstderr:\nnestbox: 1 message for this session; delivery k3x."`,
		`[ERROR] "Hook UserPromptSubmit (UserPromptSubmit) error: status code 2\nstderr:\nnestbox: a line"`,
		`[ERROR] Hook UserPromptSubmit (UserPromptSubmit) error: status code 137`,
		`[ERROR] Hook SessionStart:startup (SessionStart) error: status code 143`,
	} {
		if f, is := parseHooksLine("2026-12-30T02:08:52.261Z " + line); is {
			t.Errorf("%s: counts as failed: %+v", line, f)
		}
	}
}
