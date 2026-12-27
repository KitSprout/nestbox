package claudecheck

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/logx"
)

var (
	// ErrUnverified means an executable failed a step of the background
	// verification of a version: it reported another version or none, a
	// version below claudecli.MinVersion (ErrBelowMinimum as well), lacked a
	// service option or a permission mode list, or its auth status lacked a
	// field nestbox reads.
	ErrUnverified = errors.New("Claude Code failed verification")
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
// service; a version whose help lacks one is not used.
var ServiceOptions = []string{"--name", "--remote-control-session-name-prefix", "--settings",
	"--debug-file", "--permission-mode", "--capacity", "--spawn"}

// Verified is what the verification of an executable learned.
type Verified struct {
	Version claudecli.Version
	Help    claudetext.Help
}

// Verify runs the background verification of a version without opening a
// service or spending usage: `--version` reports want and want is at least
// claudecli.MinVersion; `remote-control --help` defines every option of
// ServiceOptions and lists the permission modes; `auth status --json` gives
// loggedIn and, for a logged-in account, authMethod (a logged-out status
// passes: install verifies before its login step). A failed step is
// ErrUnverified; a run past its limit is claudecli.ErrNoAnswer only, which is no
// verdict on the executable. log may be nil.
func Verify(ctx context.Context, p Program, want claudecli.Version, log *logx.Logger) (Verified, error) {
	fail := func(err error) (Verified, error) {
		if errors.Is(err, claudecli.ErrNoAnswer) || ctx.Err() != nil {
			return Verified{}, err
		}
		return Verified{}, fmt.Errorf("%w: %w", ErrUnverified, err)
	}
	v, err := p.Version(ctx)
	if err != nil {
		return fail(err)
	}
	if v != want {
		return fail(fmt.Errorf("the executable for %s reports version %s", want, v))
	}
	if v.Less(claudecli.MinVersion) {
		return fail(fmt.Errorf("%w: %s is below %s", ErrBelowMinimum, v, claudecli.MinVersion))
	}
	h, err := Help(ctx, p)
	if err != nil {
		return fail(err)
	}
	if m := h.Missing(ServiceOptions); len(m) > 0 {
		return fail(fmt.Errorf("remote-control --help of %s lacks %s", v, strings.Join(m, ", ")))
	}
	if len(h.PermissionModes) < 2 {
		return fail(fmt.Errorf("remote-control --help of %s lists no permission modes", v))
	}
	if err := checkAuthFormat(ctx, p); err != nil {
		return fail(fmt.Errorf("%s: %w", v, err))
	}
	log.WithComp("claudecli").Info("claude.verify", "version verified", "version", v.String())
	return Verified{Version: v, Help: h}, nil
}

// checkAuthFormat confirms that auth status --json carries the fields
// nestbox reads.
func checkAuthFormat(ctx context.Context, p Program) error {
	res, err := p.Short(ctx, "auth", "status", "--json")
	if err != nil {
		return err
	}
	if res.Code != 0 && res.Code != 1 {
		return fmt.Errorf("auth status --json exited %d: %s", res.Code, claudetext.FirstLine(res.Stderr))
	}
	l, err := claudetext.ParseLogin(res.Stdout)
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

// Help runs `claude remote-control --help` and reads its options and
// permission modes. The exit code is not judged, the content is; a help
// without a readable mode list has no modes and no error.
func Help(ctx context.Context, p Program) (claudetext.Help, error) {
	res, err := p.Short(ctx, "remote-control", "--help")
	if err != nil {
		return claudetext.Help{}, err
	}
	return claudetext.ParseHelp(string(res.Stdout) + "\n" + string(res.Stderr)), nil
}
