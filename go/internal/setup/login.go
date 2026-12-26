package setup

import (
	"context"
	"errors"
	"fmt"

	"nestbox/internal/claudecli"
	"nestbox/internal/fsx"
	"nestbox/internal/logx"
)

// runLogin reads the login every time. A login that cannot be read with
// certainty stops install. When there is none (or it is not a claude.ai
// login, which Remote Control needs), it starts `claude auth login`, shows
// the login URL here, reads the pasted code from the input and checks the
// login again. The code is passed on and never kept or logged.
func runLogin(ctx context.Context, st *state) error {
	if st.claudeExe == "" {
		return errors.New("no verified Claude Code is recorded; run nestbox install again")
	}
	c, err := st.cfg.Claude(st.claudeExe, st.cfg.claudeEnv())
	if err != nil {
		return err
	}
	a, err := c.AuthStatus(ctx)
	if err != nil {
		return fmt.Errorf("the login status cannot be read (%v), so it is not known whether this host is logged in; run nestbox install again later", err)
	}
	if a.Valid() {
		if st.fresh {
		}
		return nil
	}
	if a.LoggedIn {
		fmt.Fprintf(st.out, "The login is by %q; Remote Control needs a claude.ai login, so log in again.\n", a.Method)
	}
	// A renewal started by a session or a terminal holds this lock; two
	// logins at once would overwrite each other's file.
	release, err := fsx.TryLock(st.cfg.Layout.RenewLock())
	switch {
	case errors.Is(err, fsx.ErrLocked):
		return errors.New("a login renewal is under way on this host; run nestbox install again once it has ended")
	case err != nil:
		return fmt.Errorf("the renewal lock cannot be taken: %w", err)
	}
	defer release()
	sess, url, err := c.StartLogin(ctx)
	if err != nil {
		return fmt.Errorf("starting the login: %w", err)
	}
	defer sess.Close()
	fmt.Fprintf(st.out, "Not logged in to Claude. Open this address, log in, and paste the code:\n  %s\nCode: ", url)
	code, err := st.lines.line(ctx)
	st.endLine()
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil || code == "":
		return errNoLogin
	}
	if _, err := sess.Code(ctx, logx.Secret(code)); err != nil {
		return fmt.Errorf("the login did not go through (%v); run nestbox install again to try another code", loginReason(err))
	}
	a, err = c.AuthStatus(ctx)
	if err != nil {
		return fmt.Errorf("after the login the status cannot be read: %w", err)
	}
	if !a.Valid() {
		return errors.New("after the login the status is still not a claude.ai login (Remote Control accepts only a claude.ai login, not an API key)")
	}
	fmt.Fprintln(st.out, "Logged in to Claude")
	return nil
}

// errNoLogin: the login that install needs was not made.
var errNoLogin = errors.New("no login code was entered; run nestbox install again")

// loginReason names what went wrong without anything the login printed.
func loginReason(err error) string {
	switch {
	case errors.Is(err, claudecli.ErrLoginFailed):
		return "the code was not accepted"
	case errors.Is(err, claudecli.ErrNoEnd):
		return "the login did not end in time"
	}
	return err.Error()
}
