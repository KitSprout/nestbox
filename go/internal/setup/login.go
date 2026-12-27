package setup

import (
	"context"
	"errors"
	"fmt"

	"nestbox/internal/claudecli"
	"nestbox/internal/fsx"
	"nestbox/internal/logx"
	"nestbox/internal/setup/outcome"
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
	inPlace, err := st.setUpBefore(ctx)
	if err != nil {
		return err
	}
	// A renewal started by a session or a terminal holds this lock; two
	// logins at once would overwrite each other's file.
	release, err := fsx.TryLock(st.cfg.Layout.RenewLock())
	switch renewing := errors.Is(err, fsx.ErrLocked); {
	case inPlace && renewing:
		st.noLogin = "Its login to Claude has ended, and a renewal of it is under way."
		return errNotDone
	case renewing:
		return st.withoutALogin(inPlace, "a login renewal is under way on this host")
	case err != nil:
		return fmt.Errorf("the renewal lock cannot be taken: %w", err)
	}
	defer release()
	if inPlace {
		// Where nestbox runs, its own commands renew the login.
		answers, err := st.answers(ctx)
		if err != nil {
			return err
		}
		if answers {
			st.noLogin = "Its login to Claude has ended: run 'nestbox login renew'."
			if a.LoggedIn {
				st.noLogin = fmt.Sprintf("Its login is by %q, and Remote Control needs a claude.ai login: run 'nestbox login renew'.", a.Method)
			}
			return errNotDone
		}
	}
	if a.LoggedIn {
		fmt.Fprintf(st.out, "The login is by %q; Remote Control needs a claude.ai login, so log in again.\n", a.Method)
	}
	// Ctrl+C ends the wait for the login alone.
	kctx, key := st.keys.Context(ctx)
	defer key.End()
	sess, url, err := c.StartLogin(kctx)
	if ctx.Err() == nil && key.Pressed() {
		return st.withoutALogin(inPlace, loginCancelled)
	}
	if err != nil {
		return fmt.Errorf("starting the login: %w", err)
	}
	defer sess.Close()
	fmt.Fprintf(st.out, "Not logged in to Claude. Open this address, log in, and paste the code:\n  %s\nCode: ", url)
	code, err := st.lines.line(kctx)
	st.endLine()
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case key.Pressed():
		return st.withoutALogin(inPlace, loginCancelled)
	case err != nil || code == "":
		return st.withoutALogin(inPlace, "no code was entered")
	}
	if _, err := sess.Code(kctx, logx.Secret(code)); key.Pressed() {
		return st.withoutALogin(inPlace, loginCancelled)
	} else if err != nil {
		return st.withoutALogin(inPlace, "the login did not go through: "+loginReason(err))
	}
	a, err = c.AuthStatus(ctx)
	if err != nil {
		return fmt.Errorf("after the login the status cannot be read: %w", err)
	}
	if !a.Valid() {
		return st.withoutALogin(inPlace, "after the login the status is still not a claude.ai login; Remote Control accepts only that, not an API key")
	}
	fmt.Fprintln(st.out, "Logged in to Claude")
	return nil
}

const loginCancelled = "the login was cancelled"

// withoutALogin ends the login step where none was made, why saying how that
// came. A first install ends there; where nestbox was in place the steps go on,
// since it can run and says itself what it lacks.
func (st *state) withoutALogin(inPlace bool, why string) error {
	if !inPlace {
		return &outcome.NoLogin{Why: why, Terminal: st.cfg.Terminal}
	}
	st.noLogin = "It has no login to Claude (" + why + "): run 'nestbox login renew'."
	return errNotDone
}

// setUpBefore says whether nestbox was set up on this host before.
func (st *state) setUpBefore(ctx context.Context) (bool, error) {
	_, ran, err := st.rec.get(ctx, stepSystemService)
	return ran || st.registered(), err
}

// answers says whether the running warden answers, after a switch once it does.
// The error is that of an install that was ended meanwhile.
func (st *state) answers(ctx context.Context) (bool, error) {
	if on, err := st.up(ctx); err != nil || !on || st.cfg.Warden == nil {
		return false, ctx.Err()
	}
	var err error
	if st.switched {
		_, err = st.waitOnline(ctx, nil)
	} else {
		_, err = st.status(ctx)
	}
	return err == nil, ctx.Err()
}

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
