package fakeclaude

import (
	"bufio"
	"encoding/json"
	"os"
)

// usageMode imitates `claude -p --input-format stream-json` answering one
// /usage message, the way nestbox reads the account's usage: it reads the
// first input line, then prints the stream and ends with its exit code. The
// default stream has the documented usage report shape with one weekly row
// and a result that spent nothing.
func usageMode(c Control, args []string) {
	in, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if n := len(in); n > 0 && in[n-1] == '\n' {
		in = in[:n-1]
	}
	begin(c, "usage", args, in)
	u := c.Usage
	switch {
	case u.Silent:
	case u.Stream != "":
		if b, err := os.ReadFile(u.Stream); err == nil {
			_, _ = os.Stdout.Write(b)
		}
	default:
		wd, _ := os.Getwd()
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]any{"type": "system", "subtype": "init", "cwd": wd, "session_id": "fake-session",
			"tools": []string{}, "mcp_servers": []any{}, "model": "claude-haiku", "permissionMode": "default",
			"claude_code_version": c.Version})
		_ = enc.Encode(map[string]any{"type": "assistant", "session_id": "fake-session",
			"message": map[string]any{"role": "assistant", "model": "<synthetic>",
				"content": []any{map[string]any{"type": "text", "text": "Current week (all models)\n12% used"}}},
			"usage_report": map[string]any{
				"rate_limits": map[string]any{"limits": []any{map[string]any{"kind": "weekly_all", "percent": 12,
					"resets_at": "2026-12-01T11:59:59Z", "scope": nil, "severity": "normal"}}}}})
		_ = enc.Encode(map[string]any{"type": "result", "subtype": "success", "is_error": false,
			"num_turns": 0, "result": "", "session_id": "fake-session", "total_cost_usd": 0})
	}
	os.Exit(u.ExitCode)
}
