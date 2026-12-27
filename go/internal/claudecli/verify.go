package claudecli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"nestbox/internal/claudetext"
)

var (
	// ErrUnverified means an executable failed a step of the background
	// verification of a version: it reported another version or none, a
	// version below MinVersion (ErrBelowMinimum as well), lacked a service
	// option or a permission mode list, or its auth status lacked a field
	// nestbox reads.
	ErrUnverified = errors.New("Claude Code failed verification")
	// ErrBelowMinimum means the version is below MinVersion.
	ErrBelowMinimum = errors.New("Claude Code version is below the minimum")
)

// Verified is what the verification of an executable learned.
type Verified struct {
	Version Version
	Help    claudetext.Help
}

// Verify runs the background verification of a version without opening a
// service or spending usage: `--version` reports want and want is at least
// MinVersion; `remote-control --help` defines every option of ServiceOptions
// and lists the permission modes; `auth status --json` gives loggedIn and,
// for a logged-in account, authMethod (a logged-out status passes: install
// verifies before its login step). A failed step is ErrUnverified; a run
// past its limit is ErrNoAnswer only, which is no verdict on the executable.
func (c *CLI) Verify(ctx context.Context, want Version) (Verified, error) {
	fail := func(err error) (Verified, error) {
		if errors.Is(err, ErrNoAnswer) || ctx.Err() != nil {
			return Verified{}, err
		}
		return Verified{}, fmt.Errorf("%w: %w", ErrUnverified, err)
	}
	v, err := c.Version(ctx)
	if err != nil {
		return fail(err)
	}
	if v != want {
		return fail(fmt.Errorf("the executable for %s reports version %s", want, v))
	}
	if v.Less(MinVersion) {
		return fail(fmt.Errorf("%w: %s is below %s", ErrBelowMinimum, v, MinVersion))
	}
	h, err := c.Help(ctx)
	if err != nil {
		return fail(err)
	}
	if m := h.Missing(ServiceOptions); len(m) > 0 {
		return fail(fmt.Errorf("remote-control --help of %s lacks %s", v, strings.Join(m, ", ")))
	}
	if len(h.PermissionModes) < 2 {
		return fail(fmt.Errorf("remote-control --help of %s lists no permission modes", v))
	}
	if err := c.checkAuthFormat(ctx); err != nil {
		return fail(fmt.Errorf("%s: %w", v, err))
	}
	c.log.Info("claude.verify", "version verified", "version", v.String())
	return Verified{Version: v, Help: h}, nil
}

// checkAuthFormat confirms that auth status --json carries the fields
// nestbox reads.
func (c *CLI) checkAuthFormat(ctx context.Context) error {
	res, err := c.run(ctx, runSpec{args: []string{"auth", "status", "--json"}, timeout: commandTimeout})
	if err != nil {
		return err
	}
	if res.code != 0 && res.code != 1 {
		return fmt.Errorf("auth status --json exited %d: %s", res.code, claudetext.FirstLine(res.stderr))
	}
	l, err := claudetext.ParseLogin(res.stdout)
	switch {
	case errors.Is(err, claudetext.ErrNoLoggedIn):
		return errors.New("auth status --json has no boolean loggedIn")
	case err != nil:
		return fmt.Errorf("auth status --json: %w", err)
	case l.LoggedIn && !l.HasMethod:
		return errors.New("auth status --json of a logged-in account has no authMethod")
	}
	return nil
}
