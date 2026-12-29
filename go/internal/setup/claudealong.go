package setup

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/download"
	"nestbox/internal/logx"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

// A Claude Code that comes along with an install: where the one in use is too old for the
// version that is installed, no service would start on that. A newer one is fetched and
// verified before anything stops, and the journal names it; the warden of the new version
// takes it into use when it starts. Without one the install ends before anything has
// changed.

// codeClaudeMinimum: no Claude Code was found that is new enough.
const codeClaudeMinimum = "claude_minimum"

// belowClaude says whether a version of Claude Code is known to be below lowest.
func belowClaude(version, lowest string) bool {
	v, err := claudecli.ParseVersion(version)
	low, lowErr := claudecli.ParseVersion(lowest)
	return err == nil && lowErr == nil && v.Less(low)
}

// bringClaude has a newer Claude Code there where the one in use is too old for the
// version that is installed, and notes it for the journal. converts: the switch saves the
// stored data too, for which the disk needs room besides.
func (st *state) bringClaude(ctx context.Context, converts bool) error {
	st.along = nil
	low := st.goesTo().ClaudeMinimum
	if st.cfg.Back == nil || low == "" || releases.Compare(st.cfg.Version, afterSince) < 0 { // whose warden would not take it
		return nil
	}
	in, err := st.cfg.Back(ctx)
	used := in.InUse.ClaudeCode
	if used == "" && err != nil {
		st.cfg.Log.WarnErr("install.claude", logx.Code(err, "claude_unread"), "the Claude Code in use could not be read, so none is brought along")
	}
	if !belowClaude(used, low) {
		return nil
	}
	refused := func(code string, err error) error {
		return st.refusal(switchlog.StageCheck, code, fmt.Errorf("it needs Claude Code %s or newer, and %s is in use: %w", low, used, err))
	}
	none := func(err error) error { return refused(codeClaudeMinimum, err) }
	c, err := st.newestClaude(ctx)
	if err != nil {
		return none(err)
	}
	if belowClaude(c.version, low) {
		return none(fmt.Errorf("the newest on the channel %s is %s", c.channel, c.version))
	}
	m, err := st.cfg.Dist.Manifest(ctx, c.version)
	if err != nil {
		return none(fmt.Errorf("the manifest of Claude Code %s: %w", c.version, err))
	}
	if !fileExists(st.cfg.Layout.ClaudeExe(c.version)) {
		need := st.cfg.Dist.Size(m)
		if converts {
			err = st.checkSpace(ctx, need)
		} else {
			err = st.freeFor(need)
		}
		if err != nil {
			return err
		}
	}
	r, placed, err := st.placeClaude(ctx, c, m, nil)
	switch {
	case placed && err != nil:
		return none(err)
	case errors.Is(err, syscall.ENOSPC):
		return refused(switchlog.CodeNoSpace, err)
	case err != nil:
		return refused(codeFetchFailed, err)
	}
	st.along = &switchlog.Claude{From: used, To: r.Version}
	return nil
}

// holdClaude keeps every sweep of the Claude Code versions out while one comes along.
func (st *state) holdClaude(ctx context.Context) error {
	if st.along == nil || st.keepClaude != nil {
		return nil
	}
	release, err := st.lockClaude(ctx)
	if err == nil {
		st.keepClaude = release
	}
	return err
}

func (st *state) freeClaude() {
	if st.keepClaude != nil {
		st.keepClaude()
		st.keepClaude = nil
	}
}

// How long another download of Claude Code is waited for, and after which time that is said.
const (
	claudeBusyLimit = 30 * time.Second
	claudeBusyTold  = 5 * time.Second
)

// lockClaude takes the lock under which Claude Code versions are placed and swept. The
// running warden holds it while it fetches one.
func (st *state) lockClaude(ctx context.Context) (release func(), err error) {
	began, told := st.cfg.Clock.Now(), false
	for {
		release, err := download.Lock(st.cfg.Layout)
		waited := st.cfg.Clock.Now().Sub(began)
		switch {
		case !errors.Is(err, download.ErrBusy):
			return release, err
		case waited >= claudeBusyLimit:
			return nil, fmt.Errorf("%w; try again in a minute", err)
		case waited >= claudeBusyTold && !told:
			told = true
			fmt.Fprintln(st.warn, "Waiting for another download of Claude Code to end.")
		}
		if err := clock.Sleep(ctx, st.cfg.Clock, followPoll); err != nil {
			return nil, err
		}
	}
}
