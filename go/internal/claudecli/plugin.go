package claudecli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/claudetext"
)

// pluginTimeout bounds one `claude plugin` command: adding a marketplace from
// a local folder reads files only.
const pluginTimeout = 60 * time.Second

// Plugin runs `claude plugin <args>`, Claude Code's own command for its
// plugins and marketplaces, which writes the user's Claude Code files.
func (c *CLI) Plugin(ctx context.Context, args ...string) error {
	res, err := c.run(ctx, runSpec{args: append([]string{"plugin"}, args...), timeout: pluginTimeout})
	if err != nil {
		return err
	}
	if res.code != 0 {
		why := claudetext.FirstLine(res.stderr)
		if why == "" {
			why = claudetext.FirstLine(res.stdout)
		}
		return fmt.Errorf("claude plugin %s exited %d: %s", strings.Join(args, " "), res.code, why)
	}
	return nil
}
