package claudecli

import (
	"context"
	"fmt"

	"nestbox/internal/claudetext"
)

// Claude is what nestbox asks of one Claude Code executable. *CLI is the
// real one; tests of the code built on it give a fake.
type Claude interface {
	Exe() string
	Version(ctx context.Context) (Version, error)
	Short(ctx context.Context, args ...string) (Printed, error)
	AuthStatus(ctx context.Context) (Auth, error)
	Login(ctx context.Context) (Auth, error)
	LoginWindow(ctx context.Context, a Auth) (Auth, error)
	Usage(ctx context.Context, dir string) UsageResult
	StartLogin(ctx context.Context) (LoginSession, string, error)
	Plugin(ctx context.Context, args ...string) error
}

var _ Claude = (*CLI)(nil)

// Version runs `claude --version` and reads the version it reports.
func (c *CLI) Version(ctx context.Context) (Version, error) {
	res, err := c.run(ctx, runSpec{args: []string{"--version"}, timeout: commandTimeout})
	if err != nil {
		return Version{}, err
	}
	if res.code != 0 {
		return Version{}, fmt.Errorf("--version exited %d: %s", res.code, claudetext.FirstLine(res.stderr))
	}
	v, err := versionFromOutput(string(res.stdout))
	if err != nil {
		return Version{}, fmt.Errorf("--version printed %q: %w", claudetext.FirstLine(res.stdout), err)
	}
	return v, nil
}

// Printed is what a short command printed, and its exit code.
type Printed struct {
	Stdout, Stderr []byte
	Code           int
}

// Short runs a command that answers at once, within the limit of such a one. An
// exit code that is not 0 is no error; a run past the limit is ErrNoAnswer.
func (c *CLI) Short(ctx context.Context, args ...string) (Printed, error) {
	res, err := c.run(ctx, runSpec{args: args, timeout: commandTimeout})
	return Printed{Stdout: res.stdout, Stderr: res.stderr, Code: res.code}, err
}
