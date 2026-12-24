package fakeclaude

import (
	"encoding/json"
	"io"
	"os"
	"strings"
)

// usageMode imitates `claude -p --input-format stream-json` answering the
// control requests of a usage read: it reads its input to the end, then
// answers each request and ends with its exit code. The default answer has
// one weekly row and a session that spent nothing.
func usageMode(c Control, args []string) {
	b, _ := io.ReadAll(os.Stdin)
	in := strings.TrimSuffix(string(b), "\n")
	begin(c, "usage", args, in)
	u := c.Usage
	switch {
	case u.Silent:
	case u.Stream != "":
		if b, err := os.ReadFile(u.Stream); err == nil {
			_, _ = os.Stdout.Write(b)
		}
	default:
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		for _, line := range strings.Split(in, "\n") {
			var q struct {
				ID      string `json:"request_id"`
				Request struct {
					Subtype string `json:"subtype"`
				} `json:"request"`
			}
			if json.Unmarshal([]byte(line), &q) != nil {
				continue
			}
			answer := map[string]any{"subtype": "error", "request_id": q.ID, "error": "unknown request"}
			switch q.Request.Subtype {
			case "initialize":
				answer = map[string]any{"subtype": "success", "request_id": q.ID, "response": map[string]any{
					"account": map[string]any{"email": "dana@example.com", "subscriptionType": "Claude Max"}, "models": []any{}}}
			case "get_binary_version":
				answer = map[string]any{"subtype": "success", "request_id": q.ID, "response": map[string]any{"version": c.Version}}
			case "get_usage":
				answer = map[string]any{"subtype": "success", "request_id": q.ID, "response": map[string]any{
					"session":               map[string]any{"total_cost_usd": 0, "model_usage": map[string]any{}},
					"rate_limits_available": true,
					"rate_limits": map[string]any{"limits": []any{map[string]any{"kind": "weekly_all", "percent": 12,
						"resets_at": "2026-12-01T11:59:59Z", "scope": nil, "severity": "normal"}}},
					"behaviors": nil}}
			}
			_ = enc.Encode(map[string]any{"type": "control_response", "response": answer})
		}
	}
	os.Exit(u.ExitCode)
}
