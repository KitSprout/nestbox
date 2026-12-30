package setup

import (
	"context"
	"errors"

	"nestbox/internal/setup/firstlogin"
	"nestbox/internal/setup/reach"
)

// runLogin reads the login, and makes one where there is none.
func runLogin(ctx context.Context, st *state) error {
	if st.platformStarts {
		return errNotDone // nestbox says itself what it lacks, once it runs
	}
	if st.claudeExe == "" {
		return errors.New("no verified Claude Code is recorded; run nestbox install again")
	}
	c, err := st.cfg.Claude(st.claudeExe, st.cfg.claudeEnv())
	if err != nil {
		return err
	}
	left, err := firstlogin.Question{Claude: c, RenewLock: st.cfg.Layout.RenewLock(), Terminal: st.cfg.Terminal, Out: st.out, Lines: st.lines,
		Keys: st.keys, SetUpBefore: st.setUpBefore, Answers: st.answers}.Run(ctx)
	if left != "" {
		st.noLogin = left
		return errNotDone
	}
	return err
}

// setUpBefore says whether nestbox was set up on this host before.
func (st *state) setUpBefore(ctx context.Context) (bool, error) {
	_, ran, err := st.rec.Get(ctx, stepSystemService)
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
		_, err = reach.Status(ctx, st.cfg.Warden)
	}
	return err == nil, ctx.Err()
}
