package hostswitch

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"time"

	"nestbox/internal/claudecli"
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

// CodeClaudeMinimum: no Claude Code was found that is new enough.
const CodeClaudeMinimum = "claude_minimum"

// BelowClaude says whether a version of Claude Code is known to be below lowest.
func BelowClaude(version, lowest string) bool {
	v, err := claudecli.ParseVersion(version)
	low, lowErr := claudecli.ParseVersion(lowest)
	return err == nil && lowErr == nil && v.Less(low)
}

// BringClaude has a newer Claude Code there where the one in use is too old for the
// version that is installed, and notes it for the journal. converts: the switch saves the
// stored data too, for which the disk needs room besides.
func (st *Change) BringClaude(ctx context.Context, converts bool) error {
	st.Along = nil
	low := st.GoesTo().ClaudeMinimum
	if st.Cfg.Back == nil || low == "" || releases.Compare(st.Cfg.Version, AfterSince) < 0 { // whose warden would not take it
		return nil
	}
	in, err := st.Cfg.Back(ctx)
	used := in.InUse.ClaudeCode
	if used == "" && err != nil {
		st.Cfg.Log.WarnErr("install.claude", logx.Code(err, "claude_unread"), "the Claude Code in use could not be read, so none is brought along")
	}
	if !BelowClaude(used, low) {
		return nil
	}
	refused := func(code string, err error) error {
		return st.refusal(switchlog.StageCheck, code, fmt.Errorf("it needs Claude Code %s or newer, and %s is in use: %w", low, used, err))
	}
	none := func(err error) error { return refused(CodeClaudeMinimum, err) }
	c, err := st.NewestClaude(ctx)
	if err != nil {
		return none(err)
	}
	if BelowClaude(c.Version, low) {
		return none(fmt.Errorf("the newest on the channel %s is %s", c.channel, c.Version))
	}
	m, err := st.Cfg.Dist.Manifest(ctx, c.Version)
	if err != nil {
		return none(fmt.Errorf("the manifest of Claude Code %s: %w", c.Version, err))
	}
	if !FileExists(st.Cfg.Layout.ClaudeExe(c.Version)) {
		need := st.Cfg.Dist.Size(m)
		if converts {
			err = st.checkSpace(ctx, need)
		} else {
			err = st.freeFor(need)
		}
		if err != nil {
			return err
		}
	}
	r, placed, err := st.PlaceClaude(ctx, c, m, nil)
	switch {
	case placed && err != nil:
		return none(err)
	case errors.Is(err, syscall.ENOSPC):
		return refused(switchlog.CodeNoSpace, err)
	case err != nil:
		return refused(CodeFetchFailed, err)
	}
	st.Along = &switchlog.Claude{From: used, To: r.Version}
	return nil
}

// holdClaude keeps every sweep of the Claude Code versions out while one comes along.
func (st *Change) holdClaude(ctx context.Context) error {
	if st.Along == nil || st.keepClaude != nil {
		return nil
	}
	release, err := st.lockClaude(ctx)
	if err == nil {
		st.keepClaude = release
	}
	return err
}

func (st *Change) FreeClaude() {
	if st.keepClaude != nil {
		st.keepClaude()
		st.keepClaude = nil
	}
}

// How long another download of Claude Code is waited for, and after which time that is said.
const (
	ClaudeBusyLimit = 30 * time.Second
	ClaudeBusyTold  = 5 * time.Second
)

// lockClaude takes the lock under which Claude Code versions are placed and swept. The
// running warden holds it while it fetches one.
func (st *Change) lockClaude(ctx context.Context) (release func(), err error) {
	told := false
	release, err = download.LockWithin(ctx, st.Cfg.Clock, st.Cfg.Layout, ClaudeBusyLimit, followPoll, func(waited time.Duration) {
		if waited >= ClaudeBusyTold && !told {
			told = true
			fmt.Fprintln(st.Warn, "Waiting for another download of Claude Code to end.")
		}
	})
	if errors.Is(err, download.ErrBusy) {
		err = fmt.Errorf("%w; try again in a minute", err)
	}
	return release, err
}
