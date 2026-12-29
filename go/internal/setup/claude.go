package setup

import (
	"context"
	"encoding/json"
	"fmt"

	"nestbox/internal/ccsettings"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/download"
	"nestbox/internal/logx"
	"nestbox/internal/sysservice"
)

// claudeRecord is the value of the claude step's row: the version install
// verified and the executable's SHA-256 the signed manifest lists. Until the
// version manager exists this is the one Claude Code version nestbox runs.
type claudeRecord struct {
	Version string `json:"version"`
	Exe     string `json:"exe"`
	SHA256  string `json:"sha256"`
	Channel string `json:"channel"`
}

// followedChannel reads the channel Claude Code follows from the user
// settings: autoUpdatesChannel, "latest" when absent. A file that cannot be
// read, or a value that is neither "latest" nor "stable", fails the step:
// install never guesses a channel.
func followedChannel(ctx context.Context, st *state) (string, error) {
	c, err := ccsettings.Read(ccsettings.File{Scope: ccsettings.User, Path: st.cfg.Layout.UserSettings()})
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", st.cfg.Layout.UserSettings(), err)
	}
	if c.ParseErr != nil {
		return "", fmt.Errorf("the update channel cannot be read: %w", c.ParseErr)
	}
	if !c.Exists {
		return download.ChannelLatest, nil
	}
	var doc struct {
		Channel *string `json:"autoUpdatesChannel"`
	}
	if err := json.Unmarshal(c.Data, &doc); err != nil {
		return "", fmt.Errorf("the update channel cannot be read from %s: %w", c.File.Path, err)
	}
	switch {
	case doc.Channel == nil:
		return download.ChannelLatest, nil
	case *doc.Channel == download.ChannelLatest, *doc.Channel == download.ChannelStable:
		return *doc.Channel, nil
	}
	return "", fmt.Errorf("autoUpdatesChannel in %s is %q, which is neither latest nor stable", c.File.Path, *doc.Channel)
}

// claudeInPlace skips the step when its record names a version whose
// executable is on disk, or where later ones took the place of that, when the
// one in use is there and works; the version is kept for the login step.
func claudeInPlace(ctx context.Context, st *state) (bool, error) {
	v, ok, err := st.rec.Get(ctx, sysservice.ClaudeRow)
	if err != nil || !ok {
		return false, err
	}
	var r claudeRecord
	if json.Unmarshal([]byte(v), &r) != nil || r.Exe == "" || !fileExists(r.Exe) {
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
	exe := st.cfg.Layout.ClaudeExe(version)
	if err != nil || !fileExists(exe) {
		return false, nil
	}
	c, err := st.cfg.Claude(exe, st.cfg.claudeEnv())
	if err == nil {
		err = claudecheck.Usable(ctx, c, exe, want, st.cfg.Needs)
	}
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		st.cfg.Log.WarnErr("install.claude", logx.Code(err, "claude_not_usable"), "the Claude Code in use cannot be used by install, which fetches one", "version", version)
		return false, nil
	}
	st.claudeVer, st.claudeExe = version, exe
	return true, nil
}

// runClaude follows the channel, downloads the version's signed manifest and
// executable, and verifies the executable in the background way, with what the
// services need of it. A channel that cannot be read, a manifest that does not
// verify or an executable that fails stops the step.
func runClaude(ctx context.Context, st *state) error {
	channel, err := followedChannel(ctx, st)
	if err != nil {
		return err
	}
	version, err := st.cfg.Dist.Channel(ctx, channel)
	if err != nil {
		return fmt.Errorf("reading the %s channel: %w", channel, err)
	}
	want, err := claudecli.ParseVersion(version)
	if err != nil {
		return fmt.Errorf("the %s channel names %q: %w", channel, version, err)
	}
	m, err := st.cfg.Dist.Manifest(ctx, version)
	if err != nil {
		return fmt.Errorf("the manifest of Claude Code %s: %w", version, err)
	}
	fmt.Fprintf(st.warn, "Downloading Claude Code %s...\n", version)
	// The version is verified and recorded before the install lock goes: a
	// running warden's sweep works under it and keeps the version install
	// recorded, so it never deletes this one in between.
	var r claudeRecord
	placed := false
	_, err = st.cfg.Dist.InstallThen(ctx, m, func(inst download.Installed) error {
		placed = true
		c, err := st.cfg.Claude(inst.Exe, st.cfg.claudeEnv())
		if err != nil {
			return err
		}
		if err := claudecheck.Usable(ctx, c, inst.Exe, want, st.cfg.Needs); err != nil {
			return err
		}
		r = claudeRecord{Version: want.String(), Exe: inst.Exe, SHA256: inst.SHA256, Channel: channel}
		b, _ := json.Marshal(r)
		return st.rec.Put(ctx, sysservice.ClaudeRow, string(b))
	})
	if err != nil && !placed {
		return fmt.Errorf("downloading Claude Code %s: %w", version, err)
	}
	if err != nil {
		return err
	}
	st.claudeVer, st.claudeExe = r.Version, r.Exe
	return nil
}
