package claudecli

import (
	"context"
	"fmt"
	"time"

	"nestbox/internal/claudetext"
)

// trustTimeout bounds the question where a folder's trust is recorded: the
// caller has a way of its own to work it out.
//
//nestbox:fixed trust_query_timeout
const trustTimeout = 5 * time.Second

// TrustQuestion are the arguments that ask Claude Code for its trust in the
// working folder.
var TrustQuestion = []string{"workspace-trust", "--json", "--trust-only"}

// WorkspaceTrust asks Claude Code for its trust in dir. The command is not
// documented and older versions do not have it: an error is no fault, the
// caller then goes by the documented rule.
func (c *CLI) WorkspaceTrust(ctx context.Context, dir string) (claudetext.Trust, error) {
	res, err := c.run(ctx, runSpec{args: TrustQuestion, dir: dir, timeout: trustTimeout})
	if err != nil {
		return claudetext.Trust{}, err
	}
	if res.code != 0 {
		return claudetext.Trust{}, fmt.Errorf("workspace-trust exited %d: %s", res.code, claudetext.FirstLine(res.stderr))
	}
	return claudetext.ParseTrust(res.stdout)
}
