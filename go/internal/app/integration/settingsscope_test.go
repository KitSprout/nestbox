package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A Claude Code setting written through nestbox is in Claude Code's own file;
// stopping nestbox leaves it there, and nothing of nestbox is left running
// that the file depends on.
func TestASettingWrittenThroughNestboxStaysAfterNestboxIsStopped(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	m.startSystemService()
	m.waitStatus()
	out := m.confirmAtTerminal("settings", "set", "--claude", "user", "model", `"opus"`)
	file := filepath.Join(m.home, ".claude", "settings.json")
	holds := func() bool {
		var doc map[string]any
		b, _ := os.ReadFile(file)
		return json.Unmarshal(b, &doc) == nil && doc["model"] == "opus"
	}
	if !within(patience, holds) {
		t.Fatalf("not written:\n%s", out)
	}
	m.stopSystemService()
	if !eventually(func() bool { return len(m.group()) == 0 }) {
		t.Fatalf("still running after the stop: %v", pids(m.group()))
	}
	if !holds() {
		b, _ := os.ReadFile(file)
		t.Fatalf("the setting is gone after the stop: %s", b)
	}
}

// A tool use of one of Claude Code's cross-session tools is a tool use
// like any other for nestbox: the hook program leaves the same kind of line in
// its trace log.
func TestAUseOfACrossSessionToolIsTracedLikeAnyOtherToolUse(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	for _, tool := range []string{"Bash", "SendMessage"} {
		in := `{"session_id":"s-1","hook_event_name":"PreToolUse","tool_name":"` + tool + `"}`
		if r := m.run(in, nil, "hook", "PreToolUse"); r.code != 0 || r.stdout != "" {
			t.Fatalf("the hook for %s:\n%s", tool, r)
		}
	}
	files, _ := filepath.Glob(m.data("logs", "hooks", "hooks-*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("trace files %v", files)
	}
	b, _ := os.ReadFile(files[0])
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("trace lines %q", lines)
	}
	var a, c map[string]any
	if json.Unmarshal([]byte(lines[0]), &a) != nil || json.Unmarshal([]byte(lines[1]), &c) != nil {
		t.Fatalf("trace lines are not JSON: %q", lines)
	}
	if a["event"] != "PreToolUse" || c["event"] != "PreToolUse" || a["outcome"] != c["outcome"] || a["session"] != c["session"] {
		t.Fatalf("the two uses are not traced alike:\n%v\n%v", a, c)
	}
}
