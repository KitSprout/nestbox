// Package firstlogin reads the login of the host while nestbox is installed and,
// where there is none, makes one at the terminal.
package firstlogin

import (
	"context"
	"errors"
	"fmt"
	"io"

	"nestbox/internal/claudecli"
	"nestbox/internal/fsx"
	"nestbox/internal/logx"
	"nestbox/internal/setup/ctrlc"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/prompt"
)

// Question is the host whose login is read.
type Question struct {
	Claude    claudecli.Claude
	RenewLock string // held by a renewal of the login
	Terminal  bool   // input and output are a real terminal
	Out       io.Writer
	Lines     *prompt.Lines
	Keys      *ctrlc.Keys
	// SetUpBefore says whether nestbox was set up on this host before, and
	// Answers whether its running warden answers.
	SetUpBefore, Answers func(ctx context.Context) (bool, error)
}

// Run reads the login every time. A login that cannot be read with
// certainty stops install. When there is none (or it is not a claude.ai
// login, which Remote Control needs), it starts `claude auth login`, shows
// the login URL here, reads the pasted code from the input and checks the
// login again. The code is passed on and never kept or logged.
//
// left says what stays to be done about it where nestbox was in place: the
// other steps go on, since it can run and says itself what it lacks.
func (q Question) Run(ctx context.Context) (left string, err error) {
	c := q.Claude
	a, err := c.AuthStatus(ctx)
	if err != nil {
		return "", fmt.Errorf("the login status cannot be read (%v), so it is not known whether this host is logged in; run nestbox install again later", err)
	}
	if a.Valid() {
		return "", nil
	}
	inPlace, err := q.SetUpBefore(ctx)
	if err != nil {
		return "", err
	}
	// A renewal started by a session or a terminal holds this lock; two
	// logins at once would overwrite each other's file.
	release, err := fsx.TryLock(q.RenewLock)
	switch renewing := errors.Is(err, fsx.ErrLocked); {
	case inPlace && renewing:
		return "Its login to Claude has ended, and a renewal of it is under way.", nil
	case renewing:
		return q.without(inPlace, "a login renewal is under way on this host")
	case err != nil:
		return "", fmt.Errorf("the renewal lock cannot be taken: %w", err)
	}
	defer release()
	if inPlace {
		// Where nestbox runs, its own commands renew the login.
		answers, err := q.Answers(ctx)
		if err != nil {
			return "", err
		}
		if answers {
			left = "Its login to Claude has ended: run 'nestbox login renew'."
			if a.LoggedIn {
				left = fmt.Sprintf("Its login is by %q, and Remote Control needs a claude.ai login: run 'nestbox login renew'.", a.Method)
			}
			return left, nil
		}
	}
	if a.LoggedIn {
		fmt.Fprintf(q.Out, "The login is by %q; Remote Control needs a claude.ai login, so log in again.\n", a.Method)
	}
	// Ctrl+C ends the wait for the login alone.
	kctx, key := q.Keys.Context(ctx)
	defer key.End()
	sess, url, err := c.StartLogin(kctx)
	if ctx.Err() == nil && key.Pressed() {
		return q.without(inPlace, loginCancelled)
	}
	if err != nil {
		return "", fmt.Errorf("starting the login: %w", err)
	}
	defer sess.Close()
	fmt.Fprintf(q.Out, "Not logged in to Claude. Open this address, log in, and paste the code:\n  %s\nCode: ", url)
	code, err := q.Lines.Line(kctx)
	q.Lines.End(q.Out)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case key.Pressed():
		return q.without(inPlace, loginCancelled)
	case err != nil || code == "":
		return q.without(inPlace, "no code was entered")
	}
	if _, err := sess.Code(kctx, logx.Secret(code)); key.Pressed() {
		return q.without(inPlace, loginCancelled)
	} else if err != nil {
		return q.without(inPlace, "the login did not go through: "+loginReason(err))
	}
	a, err = c.AuthStatus(ctx)
	if err != nil {
		return "", fmt.Errorf("after the login the status cannot be read: %w", err)
	}
	if !a.Valid() {
		return q.without(inPlace, "after the login the status is still not a claude.ai login; Remote Control accepts only that, not an API key")
	}
	fmt.Fprintln(q.Out, "Logged in to Claude")
	return "", nil
}

const loginCancelled = "the login was cancelled"

// without ends the login step where none was made, why saying how that
// came. A first install ends there; where nestbox was in place the steps go on,
// since it can run and says itself what it lacks.
func (q Question) without(inPlace bool, why string) (left string, err error) {
	if !inPlace {
		return "", &outcome.NoLogin{Why: why, Terminal: q.Terminal}
	}
	return "It has no login to Claude (" + why + "): run 'nestbox login renew'.", nil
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
