package claudecli

import (
	"context"
	"errors"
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

// ErrNoTrustQuery says that a version answered in a way that shows it no longer has
// the question; any other error says nothing of the version.
var ErrNoTrustQuery = errors.New("this Claude Code does not say where a folder's trust is recorded")

// WorkspaceTrust asks Claude Code for its trust in dir. The command is not
// documented and older versions do not have it: an error is no fault, the
// caller then goes by the documented rule.
func (c *CLI) WorkspaceTrust(ctx context.Context, dir string) (claudetext.Trust, error) {
	res, err := c.run(ctx, runSpec{args: TrustQuestion, dir: dir, timeout: trustTimeout})
	if err != nil {
		return claudetext.Trust{}, err
	}
	if res.code != 0 && claudetext.OptionRefused(res.stderr) {
		return claudetext.Trust{}, fmt.Errorf("%w: %s", ErrNoTrustQuery, claudetext.FirstLine(res.stderr))
	}
	if res.code != 0 {
		return claudetext.Trust{}, fmt.Errorf("workspace-trust exited %d: %s", res.code, claudetext.FirstLine(res.stderr))
	}
	t, err := claudetext.ParseTrust(res.stdout)
	if errors.Is(err, claudetext.ErrTrustForm) {
		err = fmt.Errorf("%w: %w", ErrNoTrustQuery, err)
	}
	return t, err
}
