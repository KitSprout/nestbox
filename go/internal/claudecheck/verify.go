package claudecheck

import (
	"context"
	"errors"
	"fmt"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/logx"
)

var (
	// ErrUnverified means an executable failed a step of the background
	// verification of a version: it reported another version or none, a
	// version below claudecli.MinVersion (ErrBelowMinimum as well), or gave no
	// help or no login status that can be read. A help or a status without what
	// nestbox needs is none: what a version lacks is found by Find.
	ErrUnverified = errors.New("Claude Code failed verification")
	// ErrOtherVersion means that the executable ran and named another version than
	// the one it was published as, which is a fault of the release. Any other
	// failed step may be this host's.
	ErrOtherVersion = errors.New("the executable names another version")
	// ErrBelowMinimum means the version is below claudecli.MinVersion.
	ErrBelowMinimum = errors.New("Claude Code version is below the minimum")
)

// Program is what a check asks of one executable; *claudecli.CLI is the real
// one.
type Program interface {
	Version(ctx context.Context) (claudecli.Version, error)
	Short(ctx context.Context, args ...string) (claudecli.Printed, error)
}

// ServiceOptions are the remote-control options nestbox passes to every
// service.
var ServiceOptions = []string{"--name", "--remote-control-session-name-prefix", "--settings",
	"--debug-file", "--permission-mode", "--capacity", "--spawn"}

// Verify runs the background verification of a version without opening a
// service or spending usage: `--version` reports want and want is at least
// claudecli.MinVersion; `remote-control --help` prints a help; `auth status
// --json` prints a status (a logged-out one passes: install verifies before its
// login step). A failed step is ErrUnverified, another version ErrOtherVersion as
// well; a run past its limit is
// claudecli.ErrNoAnswer only, which is no verdict on the executable. log may be
// nil.
func Verify(ctx context.Context, p Program, want claudecli.Version, log *logx.Logger) error {
	fail := func(err error) error {
		if errors.Is(err, claudecli.ErrNoAnswer) || ctx.Err() != nil {
			return err
		}
		return fmt.Errorf("%w: %w", ErrUnverified, err)
	}
	v, err := p.Version(ctx)
	if err != nil {
		return fail(err)
	}
	if v != want {
		return fail(fmt.Errorf("%w: %s, not %s", ErrOtherVersion, v, want))
	}
	if v.Less(claudecli.MinVersion) {
		return fail(fmt.Errorf("%w: %s is below %s", ErrBelowMinimum, v, claudecli.MinVersion))
	}
	res, err := p.Short(ctx, remoteControlHelp...)
	if err != nil {
		return fail(err)
	}
	if h := parseHelp(res); len(h.Missing(ServiceOptions)) > 0 && !isHelp(res, h) {
		return fail(fmt.Errorf("remote-control --help of %s prints no help", v))
	}
	if err := checkAuthFormat(ctx, p); err != nil {
		return fail(fmt.Errorf("%s: %w", v, err))
	}
	log.WithComp("claudecli").Info("claude.verify", "version verified", "version", v.String())
	return nil
}

// isHelp tells a help that lacks something from an error in the place of one.
func isHelp(res claudecli.Printed, h claudetext.Help) bool {
	return res.Code == 0 && len(h.Options()) > 0
}

// hasModes tells whether a help lists the permission modes; one word alone is no
// list of them.
func hasModes(h claudetext.Help) bool { return len(h.PermissionModes) > 1 }

// The commands that more than one check asks.
var (
	remoteControlHelp = []string{"remote-control", "--help"}
	loginStatus       = []string{"auth", "status", "--json"}
)

// checkAuthFormat confirms that auth status --json prints a status.
func checkAuthFormat(ctx context.Context, p Program) error {
	res, err := p.Short(ctx, loginStatus...)
	if err != nil {
		return err
	}
	if res.Code != 0 && res.Code != 1 {
		return fmt.Errorf("auth status --json exited %d: %s", res.Code, claudetext.FirstLine(res.Stderr))
	}
	if _, err := claudetext.ParseLogin(res.Stdout); err != nil && !errors.Is(err, claudetext.ErrNoLoggedIn) {
		return fmt.Errorf("auth status --json: %w", err)
	}
	return nil
}

func parseHelp(res claudecli.Printed) claudetext.Help {
	return claudetext.ParseHelp(string(res.Stdout) + "\n" + string(res.Stderr))
}
