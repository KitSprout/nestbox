package claudecli

import (
	"context"

	"nestbox/internal/claudetext"
)

// ServiceOptions are the remote-control options nestbox passes to every
// service; a version whose help lacks one is not used.
var ServiceOptions = []string{"--name", "--remote-control-session-name-prefix", "--settings",
	"--debug-file", "--permission-mode", "--capacity", "--spawn"}

// Help runs `claude remote-control --help` and reads its options and
// permission modes. The exit code is not judged, the content is; a help
// without a readable mode list has no modes and no error.
func (c *CLI) Help(ctx context.Context) (claudetext.Help, error) {
	res, err := c.run(ctx, runSpec{args: []string{"remote-control", "--help"}, timeout: commandTimeout})
	if err != nil {
		return claudetext.Help{}, err
	}
	return claudetext.ParseHelp(string(res.stdout) + "\n" + string(res.stderr)), nil
}
