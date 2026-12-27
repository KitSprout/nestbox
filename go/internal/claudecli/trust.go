package claudecli

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// trustTimeout bounds the question where a folder's trust is recorded: the
// caller has a way of its own to work it out.
//
//nestbox:fixed trust_query_timeout
const trustTimeout = 5 * time.Second

// Trust is what Claude Code says of its trust in a folder.
type Trust struct {
	Trusted bool
	// Root is the folder under which the trust is recorded: the git
	// repository's root, or the folder itself.
	Root string
}

// WorkspaceTrust asks Claude Code for its trust in dir. The command is not
// documented and older versions do not have it: an error is no fault, the
// caller then goes by the documented rule.
func (c *CLI) WorkspaceTrust(ctx context.Context, dir string) (Trust, error) {
	res, err := c.run(ctx, runSpec{args: []string{"workspace-trust", "--json", "--trust-only"}, dir: dir, timeout: trustTimeout})
	if err != nil {
		return Trust{}, err
	}
	if res.code != 0 {
		return Trust{}, fmt.Errorf("workspace-trust exited %d: %s", res.code, firstLine(res.stderr))
	}
	var a struct {
		Trusted   *bool  `json:"trusted"`
		Directory string `json:"directory"`
		Root      string `json:"root"`
	}
	if err := json.Unmarshal(res.stdout, &a); err != nil {
		return Trust{}, fmt.Errorf("workspace-trust: %w", err)
	}
	if a.Trusted == nil || a.Directory == "" {
		return Trust{}, fmt.Errorf("workspace-trust gave another form of answer")
	}
	t := Trust{Trusted: *a.Trusted, Root: a.Root}
	if t.Root == "" {
		t.Root = a.Directory
	}
	return t, nil
}
