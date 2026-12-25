package claudecli

import (
	"context"
	"encoding/json"
	"fmt"
)

// What a running session does, in Claude Code's words, besides SessionIdle.
// Busy counts background work too.
const (
	SessionBusy    = "busy"
	SessionWaiting = "waiting" // for the user's answer
)

// Sessions runs `claude agents --json`, the official way to read what the
// sessions on this computer do from outside, and gives each one's status by the
// id of its process, as printed: a later version may have words not known here.
// A session with no process is left out.
func (c *CLI) Sessions(ctx context.Context) (map[int]string, error) {
	res, err := c.run(ctx, runSpec{args: []string{"agents", "--json"}, timeout: commandTimeout})
	if err != nil {
		return nil, err
	}
	if res.code != 0 {
		return nil, fmt.Errorf("agents --json exited %d: %s", res.code, firstLine(res.stderr))
	}
	var rows []struct {
		PID    int    `json:"pid"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(res.stdout, &rows); err != nil {
		return nil, fmt.Errorf("agents --json: %w", err)
	}
	out := map[int]string{}
	for _, r := range rows {
		if r.PID > 0 {
			out[r.PID] = r.Status
		}
	}
	return out, nil
}
