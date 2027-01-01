package setup

import (
	"context"
	"encoding/json"
	"fmt"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/logx"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/sysservice"
)

// claudeInPlace skips the step when its record names a version whose
// executable is on disk and not too old for this program, or where later ones took the
// place of that, when the one in use is there and works; the version is kept for the login step.
func claudeInPlace(ctx context.Context, st *state) (bool, error) {
	v, ok, err := st.rec.Get(ctx, sysservice.ClaudeRow)
	if err != nil || !ok {
		return false, err
	}
	var r hostswitch.ClaudeRecord
	if json.Unmarshal([]byte(v), &r) != nil || r.Exe == "" || !hostswitch.FileExists(r.Exe) || hostswitch.BelowClaude(r.Version, st.GoesTo().ClaudeMinimum) {
		return st.claudeInUse(ctx)
	}
	st.claudeVer, st.claudeExe = r.Version, r.Exe
	return true, nil
}

// claudeInUse takes the Claude Code that the services run, as the warden recorded it,
// where it is there and has what the settings need of it.
func (st *state) claudeInUse(ctx context.Context) (bool, error) {
	version, err := st.rec.ClaudeInUse(ctx)
	if err != nil || version == "" {
		return false, err
	}
	want, err := claudecli.ParseVersion(version)
	exe := st.Cfg.Layout.ClaudeExe(version)
	if err != nil || !hostswitch.FileExists(exe) {
		return false, nil
	}
	c, err := st.Cfg.Claude(exe, st.Cfg.ClaudeEnv())
	if err == nil {
		err = claudecheck.Usable(ctx, c, exe, want, st.Cfg.Needs)
	}
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		st.Cfg.Log.WarnErr("install.claude", logx.Code(err, "claude_not_usable"), "the Claude Code in use cannot be used by install, which fetches one", "version", version)
		return false, nil
	}
	st.claudeVer, st.claudeExe = version, exe
	return true, nil
}

// runClaude takes the version that the channel names, with what the services need of it.
// A channel that cannot be read, a manifest that does not verify or an executable that
// fails stops the step.
func runClaude(ctx context.Context, st *state) error {
	c, err := st.NewestClaude(ctx)
	if err != nil {
		return err
	}
	m, err := st.Cfg.Dist.Manifest(ctx, c.Version)
	if err != nil {
		return fmt.Errorf("the manifest of Claude Code %s: %w", c.Version, err)
	}
	// The version is recorded before the install lock goes: a running warden's sweep
	// works under it and keeps the version install recorded, so it never deletes this
	// one in between.
	r, _, err := st.PlaceClaude(ctx, c, m, func(r hostswitch.ClaudeRecord) error {
		b, _ := json.Marshal(r)
		return st.rec.Put(ctx, sysservice.ClaudeRow, string(b))
	})
	if err != nil {
		return err
	}
	st.claudeVer, st.claudeExe = r.Version, r.Exe
	return nil
}
