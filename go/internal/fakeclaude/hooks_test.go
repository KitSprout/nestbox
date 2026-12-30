package fakeclaude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAMatcherTakesTheNamesOrTheExpressionItHolds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		event, matcher, value string
		want                  bool
	}{
		{"PostToolUse", "AskUserQuestion", "AskUserQuestion", true},
		{"PostToolUse", "AskUserQuestion", "Bash", false},
		{"PostToolUse", "Ask", "AskUserQuestion", false},
		{"PreToolUse", "*", "Bash", true},
		{"PreToolUse", "", "Bash", true},
		{"PreToolUse", "Read, Bash", "Bash", true},
		{"PreToolUse", "mcp__.*", "mcp__nestbox__status", true},
		{"PreToolUse", "a.", "Bash", true}, // anywhere in it
		{"PreToolUse", "^a", "Bash", false},
		{"PermissionRequest", "Bash", "Bash", true},
		{"Notification", "permission_prompt|elicitation_dialog", "permission_prompt", true},
		{"Notification", "elicitation_complete|elicitation_response", "permission_prompt", false},
		{"SessionStart", "resume", "startup", false},
		{"StopFailure", "rate_limit", "rate_limit", true},
		{"Stop", "anything", "", true}, // it has nothing to hold it against
	} {
		in := map[string]any{matched[c.event]: c.value}
		if got := (HookOn{Event: c.event, Matcher: c.matcher}).takes(c.event, in); got != c.want {
			t.Errorf("%s with the matcher %q takes %q: %v", c.event, c.matcher, c.value, got)
		}
	}
	if (HookOn{Event: "Stop"}).takes("StopFailure", map[string]any{"error": "x"}) {
		t.Error("a hook of Stop takes StopFailure")
	}
}

// A session runs the hooks that its settings file and its plugins register, with
// their matchers, and no others; what a test names counts only where neither names
// one.
func TestASessionRunsOnlyTheHooksThatAreRegistered(t *testing.T) {
	t.Parallel()
	plugin := t.TempDir()
	settings := filepath.Join(t.TempDir(), "settings.json")
	if err := os.Mkdir(filepath.Join(plugin, "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{
		settings: `{"hooks":{"MessageDisplay":[{"hooks":[]}]}}`,
		filepath.Join(plugin, "hooks", "hooks.json"): `{"hooks":{"SessionStart":[{"hooks":[]}],"UserPromptSubmit":[{"hooks":[]}],
			"PostToolUse":[{"matcher":"AskUserQuestion","hooks":[]}],"Stop":[{"hooks":[]}]}}`,
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	turn := func(t *testing.T, s *lineSession, want ...string) {
		t.Helper()
		waitFor(t, filepath.Join(s.dir, "tool.1.started"))
		s.touch("tool.1.release", "")
		s.waitEvents(want...)
	}
	script := "tool Bash\ntext said\n"
	t.Run("a session of claude --bg", func(t *testing.T) {
		t.Parallel()
		s, _ := backgroundPrepared(t, Session{Script: script}, func(s *lineSession) { s.env = append(s.env, envPlugins+"="+plugin) },
			"--settings", settings, "hello")
		turn(t, s, "UserPromptSubmit hello", "MessageDisplay", "Stop")
	})
	t.Run("a session of a service", func(t *testing.T) {
		t.Parallel()
		s := serviceLinesIn(t, Session{Script: script}, []string{envPlugins + "=" + plugin}, "--settings", settings)
		s.waitStatus("idle")
		s.send("hello")
		turn(t, s, "UserPromptSubmit hello", "MessageDisplay", "Stop")
	})
}

// A settings file that turns all hooks off leaves none, and what a test names
// counts only where no file names one.
func TestWhatIsRegisteredWithoutAFileThatNamesAHook(t *testing.T) {
	t.Parallel()
	if got := readHooks(`{"disableAllHooks":true,"hooks":{"Stop":[{}]}}`, "", everyHook); len(got) != 0 {
		t.Errorf("all off: %v", got)
	}
	if got := readHooks(`{"disableAllHooks":false}`, "", everyHook); len(got) != len(everyHook) {
		t.Errorf("none named: %v", got)
	}
	if got := readHooks(`{"hooks":{"Stop":[{"matcher":"x"}]}}`, "", everyHook); len(got) != 1 || got[0] != (HookOn{Event: "Stop", Matcher: "x"}) {
		t.Errorf("one named: %v", got)
	}
	got := readHooks(`{"hooks":{"Stop":[{"hooks":[{"command":"/bin/sh","args":["-c","x","Wait"],"asyncRewake":true,"timeout":60}]}]}}`, "", everyHook)
	if len(got) != 1 || got[0].Word != "Wait" || got[0].Rewake == nil || strings.Join(got[0].Rewake.Run, " ") != "/bin/sh -c x Wait" || got[0].Rewake.Seconds != 60 {
		t.Errorf("one that wakes: %+v", got)
	}
}
